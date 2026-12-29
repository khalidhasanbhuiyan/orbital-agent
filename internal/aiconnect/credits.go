package aiconnect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// CreditInfo is UI-safe quota/credit state. Never contains a key.
type CreditInfo struct {
	Provider  string   `json:"provider"`
	Supported bool     `json:"supported"`
	Remaining *float64 `json:"remaining,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
	Currency  string   `json:"currency,omitempty"`
	NoteEN    string   `json:"noteEn,omitempty"`
	NoteBN    string   `json:"noteBn,omitempty"`
	// FetchedAt is when this snapshot was fetched (unix seconds);
	// a cached reply keeps the original fetch time so the UI can
	// show how stale the number is.
	FetchedAt int64 `json:"fetchedAt,omitempty"`
	// Low warns the balance is nearly gone: remaining <= 1 unit,
	// or <= 10% of the limit when a limit is known.
	Low bool `json:"low"`
}

// creditsCacheTTL bounds how long a provider balance snapshot is
// reused before refetching (per provider + key fingerprint).
const creditsCacheTTL = 60 * time.Second

type creditCacheEntry struct {
	info CreditInfo
	at   time.Time
}

// creditLow is the low-balance rule, pure for tests.
func creditLow(remaining, limit *float64) bool {
	if remaining == nil {
		return false
	}
	if *remaining <= 1 {
		return true
	}
	return limit != nil && *limit > 0 && *remaining <= 0.10**limit
}

// finalizeCredits stamps FetchedAt/Low on a fresh snapshot.
func finalizeCredits(info CreditInfo, now time.Time) CreditInfo {
	info.FetchedAt = now.Unix()
	info.Low = creditLow(info.Remaining, info.Limit)
	return info
}

func fptr(v float64) *float64 { return &v }

// Credits returns the provider balance snapshot, reusing a
// per-provider cached snapshot for creditsCacheTTL so opening
// Settings repeatedly does not hammer the provider. The cache key
// includes a fingerprint of the current key, so reconnecting with a
// different key never serves the old key's balance. Only snapshots
// fetched with a connected key are cached.
func (m *Manager) Credits(ctx context.Context, provider string) CreditInfo {
	provider = strings.ToLower(strings.TrimSpace(provider))
	secret, ok := m.secret(provider)
	if !ok || secret == "" {
		return finalizeCredits(m.creditsUncached(ctx, provider), time.Now())
	}
	sum := sha256.Sum256([]byte(secret))
	key := provider + "\x00" + m.cfg(provider).BaseURL + "\x00" + hex.EncodeToString(sum[:8])
	m.creditsMu.Lock()
	if e, hit := m.creditsCache[key]; hit && time.Since(e.at) < creditsCacheTTL {
		info := e.info
		m.creditsMu.Unlock()
		return info
	}
	m.creditsMu.Unlock()
	info := finalizeCredits(m.creditsUncached(ctx, provider), time.Now())
	if !info.Supported {
		return info // transient failure: never cache for 60s
	}
	m.creditsMu.Lock()
	if m.creditsCache == nil {
		m.creditsCache = map[string]creditCacheEntry{}
	}
	m.creditsCache[key] = creditCacheEntry{info: info, at: time.Now()}
	m.creditsMu.Unlock()
	return info
}

// creditsUncached queries the provider's own balance/usage endpoint
// where one exists for a normal API key. Providers without one say
// so honestly.
func (m *Manager) creditsUncached(ctx context.Context, provider string) CreditInfo {
	info := CreditInfo{Provider: provider}
	secret, ok := m.secret(provider)
	pc := m.cfg(provider)
	base := strings.TrimRight(pc.BaseURL, "/")
	if base == "" {
		if p, found := providerByID(provider); found {
			base = strings.TrimRight(p.DefaultBase, "/")
		}
	}
	unsupported := func(en, bn string) CreditInfo {
		info.NoteEN, info.NoteBN = en, bn
		return info
	}
	if !ok || secret == "" {
		return unsupported("Connect first to see credit.", "ক্রেডিট দেখতে আগে কানেক্ট করুন।")
	}
	if err := ValidateBaseURL(base); err != nil {
		return unsupported("Base URL is not safe; credit not checked.", "Base URL নিরাপদ নয়; ক্রেডিট দেখা হয়নি।")
	}
	get := func(url string, headers map[string]string) (int, map[string]any) {
		cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
		defer ccancel()
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
		if err != nil {
			return 0, nil
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		client := m.Client
		if client == nil {
			client = &http.Client{Timeout: 10 * time.Second}
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil
		}
		defer resp.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
		return resp.StatusCode, body
	}
	bearer := map[string]string{"Authorization": "Bearer " + secret}
	num := func(v any) (float64, bool) { f, ok := v.(float64); return f, ok }

	switch {
	case provider == "openrouter":
		// Account balance (management/admin keys); fallback per-key.
		if code, body := get(base+"/credits", bearer); code == 200 {
			if d, ok := body["data"].(map[string]any); ok {
				total, ok1 := num(d["total_credits"])
				used, ok2 := num(d["total_usage"])
				if ok1 && ok2 {
					info.Supported, info.Currency = true, "USD"
					info.Remaining, info.Used, info.Limit = fptr(total-used), fptr(used), fptr(total)
					return info
				}
			}
		}
		if code, body := get(base+"/key", bearer); code == 200 {
			if d, ok := body["data"].(map[string]any); ok {
				info.Supported, info.Currency = true, "USD"
				if used, ok := num(d["usage"]); ok {
					info.Used = fptr(used)
				}
				if rem, ok := num(d["limit_remaining"]); ok {
					info.Remaining = fptr(rem)
				}
				if lim, ok := num(d["limit"]); ok {
					info.Limit = fptr(lim)
				}
				if info.Remaining == nil {
					info.NoteEN = "No key limit set; used amount shown."
					info.NoteBN = "কী-তে লিমিট নেই; ব্যবহৃত পরিমাণ দেখানো হলো।"
				}
				return info
			}
		}
		return unsupported("OpenRouter did not return credit info.", "OpenRouter ক্রেডিট তথ্য দেয়নি।")
	case strings.HasPrefix(base, "https://api.deepseek.com/") || base == "https://api.deepseek.com":
		root := strings.TrimSuffix(base, "/v1")
		if code, body := get(root+"/user/balance", bearer); code == 200 {
			if infos, ok := body["balance_infos"].([]any); ok && len(infos) > 0 {
				if first, ok := infos[0].(map[string]any); ok {
					var total float64
					if _, err := fmt.Sscan(fmt.Sprint(first["total_balance"]), &total); err == nil {
						info.Supported = true
						info.Remaining = fptr(total)
						info.Currency, _ = first["currency"].(string)
						return info
					}
				}
			}
		}
		return unsupported("DeepSeek did not return balance.", "DeepSeek ব্যালান্স দেয়নি।")
	case provider == "openai":
		return unsupported("OpenAI shows spend only with an admin key; balance is not exposed.", "OpenAI শুধু অ্যাডমিন কী দিয়ে খরচ দেখায়; ব্যালান্স দেখায় না।")
	case provider == "anthropic":
		return unsupported("Anthropic shows cost only with an admin key; balance is not exposed.", "Anthropic শুধু অ্যাডমিন কী দিয়ে খরচ দেখায়; ব্যালান্স দেখায় না।")
	case provider == "gemini" || provider == "huggingface":
		return unsupported("This provider does not expose remaining credit by API.", "এই প্রোভাইডার API দিয়ে বাকি ক্রেডিট দেখায় না।")
	default:
		return unsupported("This provider does not expose remaining credit by API.", "এই প্রোভাইডার API দিয়ে বাকি ক্রেডিট দেখায় না।")
	}
}
