package price

import (
	"context"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFetch(t *testing.T) {
	updated, ratesOK := time.Now(), true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ban" {
			io.WriteString(w, `{"ban_usdt_price_weighted_avg":0.0004,"last_update":"`+updated.UTC().Format(http.TimeFormat)+`"}`)
			return
		}
		if !ratesOK {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"bitcoin":{"usd":50000,"eur":40000,"try":2000000,"gbp":35000}}`)
	}))
	defer srv.Close()
	newFeed := func() *Feed {
		return &Feed{URL: srv.URL + "/ban", RatesURL: srv.URL + "/rates", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	}
	near := func(f *Feed, cur string, want float64) {
		t.Helper()
		if got := f.Get(cur); math.Abs(got-want) > want*1e-9 {
			t.Errorf("%s = %v, want %v", cur, got, want)
		}
	}

	f := newFeed()
	if err := f.fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	near(f, "usd", 0.0004)
	near(f, "eur", 0.00032)
	near(f, "try", 0.016)
	near(f, "btc", 8e-9)

	// Rates down: the last ones are reused; a fresh feed still has USD.
	ratesOK = false
	if f.fetch(context.Background()) == nil {
		t.Error("rates failure not reported")
	}
	near(f, "eur", 0.00032)
	f = newFeed()
	f.fetch(context.Background())
	near(f, "usd", 0.0004)
	if f.Get("eur") != 0 {
		t.Error("eur without a rate")
	}

	// A source that stopped updating is not trusted.
	updated = time.Now().Add(-2 * time.Hour)
	f = newFeed()
	if f.fetch(context.Background()) == nil || f.Get("usd") != 0 {
		t.Error("stale price used")
	}
}
