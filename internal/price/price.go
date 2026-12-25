// Package price fetches the BAN price in a few currencies. It's optional: when
// it's off or the source is down, the site simply hides fiat amounts.
package price

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Currencies the settings offer.
var Currencies = []string{"usd", "eur", "try", "gbp", "btc"}

const (
	interval = 15 * time.Minute
	maxAge   = time.Hour      // older BAN prices are hidden
	maxRates = 24 * time.Hour // older exchange rates are dropped, leaving USD only
)

type Feed struct {
	URL      string // prices.banano.trade: BAN in USD, averaged over the wBAN pools and swaps by liquidity
	RatesURL string // CoinGecko: bitcoin in each currency, only used to convert USD
	Log      *slog.Logger

	mu     sync.RWMutex
	prices map[string]float64
	at     time.Time // when the source last updated the BAN price

	// Only touched by the fetching goroutine.
	btc   map[string]float64
	btcAt time.Time
}

func New(log *slog.Logger) *Feed {
	return &Feed{
		URL:      "https://prices.banano.trade/api/data",
		RatesURL: "https://api.coingecko.com/api/v3/simple/price?ids=bitcoin&vs_currencies=usd,eur,try,gbp",
		Log:      log,
	}
}

// Get returns BAN's price in cur, or 0 when unknown or older than an hour.
func (f *Feed) Get(cur string) float64 {
	if f == nil {
		return 0
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if time.Since(f.at) > maxAge {
		return 0
	}
	return f.prices[cur]
}

// All returns every known price (empty when stale).
func (f *Feed) All() map[string]float64 {
	out := map[string]float64{}
	if f == nil {
		return out
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if time.Since(f.at) > maxAge {
		return out
	}
	for k, v := range f.prices {
		out[k] = v
	}
	return out
}

func (f *Feed) Run(ctx context.Context) {
	for {
		if err := f.fetch(ctx); err != nil && ctx.Err() == nil {
			f.Log.Warn("price", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (f *Feed) fetch(ctx context.Context) error {
	var ban struct {
		USD        float64 `json:"ban_usdt_price_weighted_avg"`
		LastUpdate string  `json:"last_update"`
	}
	if err := getJSON(ctx, f.URL, &ban); err != nil {
		return fmt.Errorf("ban price: %w", err)
	}
	at, err := http.ParseTime(ban.LastUpdate)
	if err != nil {
		return fmt.Errorf("ban price: %w", err)
	}
	if now := time.Now(); at.After(now) {
		at = now
	}
	if ban.USD <= 0 || time.Since(at) > maxAge {
		return fmt.Errorf("ban price: unusable (usd %v, updated %s)", ban.USD, ban.LastUpdate)
	}

	var r struct {
		Bitcoin map[string]float64 `json:"bitcoin"`
	}
	ratesErr := getJSON(ctx, f.RatesURL, &r)
	if ratesErr == nil && r.Bitcoin["usd"] <= 0 {
		ratesErr = errors.New("no bitcoin price")
	}
	if ratesErr == nil {
		f.btc, f.btcAt = r.Bitcoin, time.Now()
	}

	prices := map[string]float64{"usd": ban.USD}
	if usd := f.btc["usd"]; usd > 0 && time.Since(f.btcAt) <= maxRates {
		for _, cur := range Currencies {
			if v := f.btc[cur]; v > 0 && cur != "usd" {
				prices[cur] = ban.USD * v / usd
			}
		}
		prices["btc"] = ban.USD / usd
	}
	f.mu.Lock()
	f.prices, f.at = prices, at
	f.mu.Unlock()
	if ratesErr != nil {
		return fmt.Errorf("exchange rates: %w", ratesErr)
	}
	return nil
}

func getJSON(ctx context.Context, url string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(v)
}
