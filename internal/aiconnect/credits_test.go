package aiconnect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
)

func TestCreditsOpenRouter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer testkey" {
			t.Errorf("missing bearer")
		}
		if r.URL.Path == "/credits" {
			_, _ = w.Write([]byte(`{"data":{"total_credits":25,"total_usage":12.94}}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) {
		c.AIProviders["openrouter"] = config.AIProviderConfig{BaseURL: srv.URL, Model: "openrouter/free"}
	})
	m := &Manager{Store: store, Creds: credstore.NewMemory()}
	m.Creds.Set(credRef("openrouter"), `{"apiKey":"testkey"}`)
	info := m.Credits(context.Background(), "openrouter")
	if !info.Supported || info.Remaining == nil || *info.Remaining < 12.05 || *info.Remaining > 12.07 {
		t.Fatalf("bad credit info %+v", info)
	}
	// Unsupported provider honest note, no fake number.
	m.Creds.Set(credRef("openai"), `{"apiKey":"k"}`)
	info = m.Credits(context.Background(), "openai")
	if info.Supported || info.NoteEN == "" {
		t.Fatalf("openai should be unsupported with note %+v", info)
	}
}

func TestCreditLowRule(t *testing.T) {
	cases := []struct {
		rem, lim *float64
		want     bool
	}{
		{nil, nil, false},
		{fptr(0.5), nil, true}, // <= 1 unit
		{fptr(1), fptr(100), true},
		{fptr(5), fptr(100), true},  // <= 10% of limit
		{fptr(10), fptr(100), true}, // exactly 10%
		{fptr(11), fptr(100), false},
		{fptr(50), nil, false},
		{fptr(50), fptr(0), false}, // no usable limit
	}
	for i, c := range cases {
		if got := creditLow(c.rem, c.lim); got != c.want {
			t.Errorf("case %d: creditLow = %v, want %v", i, got, c.want)
		}
	}
}

func TestCreditsCacheAndFetchedAt(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"data":{"total_credits":10,"total_usage":9.5}}`))
	}))
	defer srv.Close()
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) {
		c.AIProviders["openrouter"] = config.AIProviderConfig{BaseURL: srv.URL, Model: "openrouter/free"}
	})
	m := &Manager{Store: store, Creds: credstore.NewMemory()}
	m.Creds.Set(credRef("openrouter"), `{"apiKey":"testkey"}`)
	first := m.Credits(context.Background(), "openrouter")
	if first.FetchedAt == 0 {
		t.Fatal("FetchedAt must be stamped")
	}
	if !first.Low {
		t.Fatalf("remaining 0.5 of 10 must be Low: %+v", first)
	}
	second := m.Credits(context.Background(), "openrouter")
	if hits != 1 {
		t.Fatalf("second call within TTL hit provider %d times, want cache", hits)
	}
	if second.FetchedAt != first.FetchedAt {
		t.Fatal("cached reply must keep original FetchedAt")
	}
	// Expire the cache entry: next call refetches.
	m.creditsMu.Lock()
	for k, e := range m.creditsCache {
		e.at = e.at.Add(-creditsCacheTTL - time.Second)
		m.creditsCache[k] = e
	}
	m.creditsMu.Unlock()
	_ = m.Credits(context.Background(), "openrouter")
	if hits != 2 {
		t.Fatalf("expired cache must refetch, hits=%d", hits)
	}
	// A different key must not serve the old key's snapshot.
	m.Creds.Set(credRef("openrouter"), `{"apiKey":"otherkey"}`)
	_ = m.Credits(context.Background(), "openrouter")
	if hits != 3 {
		t.Fatalf("key change must bypass cache, hits=%d", hits)
	}
}
