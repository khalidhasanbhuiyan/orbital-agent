package aiconnect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"regexp"
	"strings"
)

// ProviderError is the structured, user-safe failure for a selected
// provider (v7.21, Safin design): simple Bangla/English reason plus a
// short error ID; stage/HTTP status/code are available on tap.
// It never carries a key, token, clipboard text, private command text,
// or a username-bearing path.
type ProviderError struct {
	ID     string // e.g. OR-429-9F3A
	Code   string // auth|forbidden|credit|model|rate_limit|server|timeout|dns|network|empty|http
	Stage  string // test|chat
	Status int    // HTTP status, 0 = network
	EN     string
	BN     string
	Detail string // sanitized stage/status/code line for details-on-tap
}

var (
	secretLikeRe = regexp.MustCompile(`(?i)(sk-[a-z0-9_-]{8,}|hf_[a-z0-9]{8,}|ya29\.\S+|AIza[0-9a-z_-]{8,}|gh[pousr]_[a-z0-9]{8,}|xox[baprs]-\S+|bearer\s+\S+|api[_ -]?key\s*[:=]\s*\S+|token\s*[:=]\s*\S+)`)
	homePathRe   = regexp.MustCompile(`(?i)([a-z]:\\users\\)[^\\/\s]+|(/home/|/users/)[^/\s]+`)
	urlRe        = regexp.MustCompile(`https?://\S+`)
)

// SanitizeDetail strips anything that must never reach the UI,
// diagnostics copy, or logs: keys/tokens, URLs, username paths.
func SanitizeDetail(s string) string {
	s = secretLikeRe.ReplaceAllString(s, "[hidden]")
	s = urlRe.ReplaceAllString(s, "[link hidden]")
	s = homePathRe.ReplaceAllString(s, "$1[hidden]")
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 180 {
		s = string(r[:180]) + "…"
	}
	return s
}

func newErrorID(prefix string, status int) string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	if status > 0 {
		return fmt.Sprintf("%s-%d-%s", prefix, status, strings.ToUpper(hex.EncodeToString(b[:])))
	}
	return fmt.Sprintf("%s-%s", prefix, strings.ToUpper(hex.EncodeToString(b[:])))
}

func providerPrefix(provider string) string {
	switch provider {
	case "openrouter":
		return "OR"
	case "gemini":
		return "GEM"
	case "huggingface":
		return "HF"
	case "openai":
		return "OAI"
	case "anthropic":
		return "ANT"
	case "ollama":
		return "OLL"
	default:
		return "AI"
	}
}

// ClassifyProviderError maps an HTTP status / transport error to a
// distinct, truthful reason. 401 (bad key) and 403 (forbidden) are
// different problems and are no longer merged.
func ClassifyProviderError(provider, providerName, stage string, status int, err error) ProviderError {
	pe := ProviderError{Stage: stage, Status: status}
	switch {
	case status == 401:
		pe.Code = "auth"
		pe.EN = providerName + " did not accept the login/key (401) — log in again or paste a new key."
		pe.BN = providerName + " লগইন/কী গ্রহণ করেনি (401) — আবার লগইন করুন বা নতুন কী বসান।"
	case status == 403:
		pe.Code = "forbidden"
		pe.EN = providerName + " refused access (403) — this key/account does not have permission for that model."
		pe.BN = providerName + " অনুমতি দেয়নি (403) — এই কী/অ্যাকাউন্টে ওই মডেলের অনুমতি নেই।"
	case status == 402:
		pe.Code = "credit"
		pe.EN = providerName + " is out of credits (402) — add credits or pick a free model."
		pe.BN = providerName + "-এ ক্রেডিট শেষ (402) — ক্রেডিট যোগ করুন বা ফ্রি মডেল বেছে নিন।"
	case status == 400:
		pe.Code = "bad_request"
		pe.EN = providerName + " rejected the request (400) — the selected model may be retired or not support this request. Pick another model in Settings → AI Connect, then Test again. Orbital will not switch brains silently."
		pe.BN = providerName + " অনুরোধ গ্রহণ করেনি (400) — বেছে নেওয়া মডেলটি বন্ধ হয়ে যেতে পারে। Settings → AI Connect থেকে অন্য মডেল বেছে আবার Test করুন। Orbital নিজে ব্রেন বদলাবে না।"
	case status == 404:
		pe.Code = "model"
		pe.EN = providerName + " could not find that model (404) — pick another model in Settings → AI Connect."
		pe.BN = providerName + " মডেলটি পায়নি (404) — Settings → AI Connect থেকে অন্য মডেল বেছে নিন।"
	case status == 429:
		pe.Code = "rate_limit"
		pe.EN = providerName + " is rate-limiting (429) — free models are rate-limited; wait a little or pick another free model."
		pe.BN = providerName + " এখন সীমা দিচ্ছে (429) — ফ্রি মডেলে rate limit সাধারণ; কিছুক্ষণ পরে আবার চেষ্টা করুন বা অন্য ফ্রি মডেল বেছে নিন।"
	case status == 503 && provider == "huggingface":
		pe.Code = "model_loading"
		pe.EN = providerName + " model is still loading (503) — wait a minute and Test again."
		pe.BN = providerName + " মডেল এখনো লোড হচ্ছে (503) — এক মিনিট পরে আবার Test করুন।"
	case status >= 500:
		pe.Code = "server"
		pe.EN = fmt.Sprintf("%s has a server problem (%d) — try again in a little while.", providerName, status)
		pe.BN = fmt.Sprintf("%s সার্ভারে সমস্যা (%d) — কিছুক্ষণ পরে আবার চেষ্টা করুন।", providerName, status)
	case status != 0:
		pe.Code = "http"
		pe.EN = fmt.Sprintf("%s did not answer (%d) — check the model/credits and try again.", providerName, status)
		pe.BN = fmt.Sprintf("%s উত্তর দেয়নি (%d) — মডেল/ক্রেডিট দেখে আবার চেষ্টা করুন।", providerName, status)
	case err != nil && (errors.Is(err, context.DeadlineExceeded) || isTimeoutErr(err)):
		pe.Code = "timeout"
		pe.EN = providerName + " took too long to answer (timeout) — check the internet and try again."
		pe.BN = providerName + " উত্তর দিতে বেশি সময় নিচ্ছে (timeout) — ইন্টারনেট দেখে আবার চেষ্টা করুন।"
	case err != nil && isDNSErr(err):
		pe.Code = "dns"
		pe.EN = "Could not find " + providerName + " on the internet (DNS) — check the internet connection and try again."
		pe.BN = "ইন্টারনেটে " + providerName + " খুঁজে পাওয়া যায়নি (DNS) — ইন্টারনেট সংযোগ দেখে আবার চেষ্টা করুন।"
	case err != nil && err.Error() == "empty reply":
		pe.Code = "empty"
		pe.EN = providerName + " answered with nothing — try again or pick another model."
		pe.BN = providerName + " খালি উত্তর দিয়েছে — আবার চেষ্টা করুন বা অন্য মডেল বেছে নিন।"
	case err != nil && (strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), "x509")):
		pe.Code = "tls"
		pe.EN = "Secure connection failed (TLS) — check the device date/time is correct, then try again."
		pe.BN = "নিরাপদ সংযোগ হয়নি (TLS) — ডিভাইসের তারিখ/সময় ঠিক আছে কিনা দেখে আবার চেষ্টা করুন।"
	default:
		pe.Code = "network"
		pe.EN = "Could not reach " + providerName + " — check the internet and try again."
		pe.BN = providerName + "-এ পৌঁছানো যায়নি — ইন্টারনেট দেখে আবার চেষ্টা করুন।"
	}
	pe.ID = newErrorID(providerPrefix(provider), status)
	pe.Detail = SanitizeDetail(fmt.Sprintf("stage=%s code=%s http=%d", stage, pe.Code, status))
	if err != nil && status != 0 {
		// Safe part of the provider error body (already sanitized
		// at capture; sanitize again before it reaches diagnostics).
		if msg := strings.TrimSpace(strings.TrimPrefix(err.Error(),
			fmt.Sprintf("status %d:", status))); msg != "" && msg != err.Error() {
			pe.Detail += " provider: " + SanitizeDetail(msg)
			if status == 400 || status == 404 {
				pe.EN += " Provider said: " + SanitizeDetail(msg)
				pe.BN += " প্রোভাইডার বলেছে: " + SanitizeDetail(msg)
			}
		}
	}
	// Log the classified failure (never the secret or request text).
	log.Printf("aiconnect: %s provider=%s stage=%s code=%s http=%d", pe.ID, provider, stage, pe.Code, status)
	return pe
}

func isTimeoutErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func isDNSErr(err error) bool {
	var de *net.DNSError
	return errors.As(err, &de)
}

// RetryableProviderError: limited retry only for timeout / 429 /
// transient network. Never auto-retry 401/402/403/404 — retrying a
// bad key or empty credit only repeats the same failure.
func RetryableProviderError(status int, err error) bool {
	if status == 429 {
		return true
	}
	if status != 0 {
		return false
	}
	if err == nil {
		return false
	}
	if err.Error() == "empty reply" || errors.Is(err, context.Canceled) {
		return false // user switched brain / stopped: never resurrect
	}
	return true // timeout / DNS / connection reset: one limited retry
}
