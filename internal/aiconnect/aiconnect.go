// Package aiconnect is Orbital's AI Connect: legitimate provider logins
// only. No cookie/password scraping, no ToS bypass.
//
//   - OpenRouter: account login via OAuth PKCE (no client registration).
//   - Hugging Face: direct access-token paste (recommended, no
//     client_id) or OAuth PKCE with a registered app client_id;
//     router.huggingface.co/v1.
//   - Google Gemini: OAuth PKCE with the user's own GCP Desktop OAuth
//     client + project id (quota from that project, NOT a consumer
//     Gemini subscription login).
//   - OpenAI / Anthropic: API key only — no general third-party account
//     login exists for API use (Claude subscription OAuth for third
//     parties is prohibited; ChatGPT/Codex OAuth is not for this).
//   - Ollama: local needs no login; cloud uses an API key.
//   - Muse / generic MCP: existing bridge pairing (token in Orbital).
//
// Secrets go to credstore (Windows DPAPI) and are never echoed to the UI.
// Remote AI can never approve risky actions: local Confirm stays local.
package aiconnect

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
)

type Provider struct {
	ID                string      `json:"id"`
	Name              string      `json:"name"`
	Auth              string      `json:"auth"` // oauth|api_key|none_or_key|bridge|api_key_optional
	LoginLabel        string      `json:"loginLabel,omitempty"`
	HelpEN            string      `json:"helpEn"`
	HelpBN            string      `json:"helpBn"`
	DefaultBase       string      `json:"-"`
	DefaultModel      string      `json:"defaultModel,omitempty"`
	ModelOptions      []string    `json:"modelOptions,omitempty"` // pickable specific models (v7.2)
	ModelCatalog      []ModelInfo `json:"modelCatalog,omitempty"` // friendly names/free/context (v7.9)
	NeedsClientID     bool        `json:"needsClientId,omitempty"`
	NeedsClientSecret bool        `json:"needsClientSecret,omitempty"`
	NeedsProject      bool        `json:"needsProject,omitempty"`
	ChatCapable       bool        `json:"chatCapable"`
}

var Providers = []Provider{
	{ID: "orbital", Name: "Orbital Core (built-in)", Auth: "none", ChatCapable: true,
		HelpEN: "Built-in offline brain. No login, no key, always available.",
		HelpBN: "ভেতরে থাকা অফলাইন ব্রেন। লগইন বা কী লাগে না, সবসময় আছে।"},
	{ID: "muse", Name: "Muse (bridge)", Auth: "bridge", ChatCapable: false,
		HelpEN: "Pair through Connect Muse: copy the connect details and paste them to Muse. Risky actions still need your local Allow.",
		HelpBN: "Connect Muse দিয়ে জোড়া লাগান: তথ্য কপি করে Muse-এ পেস্ট করুন। ঝুঁকিপূর্ণ কাজে আপনার নিজের অনুমতি লাগবেই।"},
	{ID: "openrouter", Name: "OpenRouter", Auth: "oauth", LoginLabel: "Login with OpenRouter", ChatCapable: true,
		DefaultBase: "https://openrouter.ai/api/v1", DefaultModel: "openrouter/free",
		ModelOptions: openRouterModelIDs(), ModelCatalog: OpenRouterCatalog,
		HelpEN: "Real account login in your browser (OAuth). Orbital stores the issued key safely; it is never shown.",
		HelpBN: "ব্রাউজারে আসল অ্যাকাউন্ট লগইন (OAuth)। পাওয়া কী নিরাপদে রাখা হয়, কখনো দেখানো হয় না।"},
	{ID: "huggingface", Name: "Hugging Face", Auth: "oauth_or_key", LoginLabel: "Get Hugging Face token", ChatCapable: true,
		DefaultBase: "https://router.huggingface.co/v1", DefaultModel: "meta-llama/Llama-3.1-8B-Instruct", NeedsClientID: true,
		HelpEN: "1) Press Get Hugging Face token — the token page opens. 2) Create token (Read / Inference) and copy it. 3) Paste it below. 4) Press Test. No client_id needed.",
		HelpBN: "১) Get Hugging Face token চাপুন — টোকেনের পেজ খুলবে। ২) Read / Inference টোকেন বানিয়ে কপি করুন। ৩) নিচে পেস্ট করুন। ৪) Test চাপুন। client_id লাগবে না।"},
	{ID: "gemini", Name: "Google Gemini (your GCP project)", Auth: "oauth", LoginLabel: "Login with Google", ChatCapable: true,
		DefaultBase: "https://generativelanguage.googleapis.com", DefaultModel: "gemini-helium",
		ModelOptions: geminiModelIDs(), ModelCatalog: GeminiCatalog,
		NeedsClientID: true, NeedsClientSecret: true, NeedsProject: true,
		HelpEN: "Needs your own Google Cloud project + Desktop OAuth client. This is not a consumer Gemini subscription login; quota comes from your GCP/AI Studio project.",
		HelpBN: "নিজের Google Cloud প্রজেক্ট + Desktop OAuth ক্লায়েন্ট লাগবে। এটা সাধারণ Gemini সাবস্ক্রিপশন লগইন নয়; কোটা আসবে আপনার GCP/AI Studio প্রজেক্ট থেকে।"},
	{ID: "openai", Name: "OpenAI", Auth: "api_key", ChatCapable: true,
		DefaultBase: "https://api.openai.com/v1", DefaultModel: "gpt-4o-mini",
		HelpEN: "API key only for now. Sign in with ChatGPT for third-party apps is a conditional preview, not generally available, so Orbital does not fake it; API key is the fallback.",
		HelpBN: "এখন শুধু API কী। অন্য অ্যাপের জন্য Sign in with ChatGPT এখনো শর্তসাপেক্ষ প্রিভিউ, সবার জন্য নয় — তাই Orbital ভুয়া লগইন দেখায় না; API কী-ই উপায়।"},
	{ID: "anthropic", Name: "Anthropic (Claude API)", Auth: "api_key", ChatCapable: true,
		DefaultBase: "https://api.anthropic.com", DefaultModel: "claude-sonnet-4-5",
		HelpEN: "API key only. Using a Claude subscription login in third-party apps is prohibited, so Orbital does not offer it.",
		HelpBN: "শুধু API কী। Claude সাবস্ক্রিপশন লগইন অন্য অ্যাপে ব্যবহার নিষেধ, তাই Orbital সেটা দেয় না।"},
	{ID: "ollama", Name: "Ollama (local / cloud)", Auth: "none_or_key", ChatCapable: true,
		DefaultBase: "http://127.0.0.1:11434", DefaultModel: "",
		HelpEN: "Local Ollama needs no login and no key. For Ollama cloud, paste its API key.",
		HelpBN: "লোকাল Ollama-তে লগইন বা কী লাগে না। Ollama ক্লাউডের জন্য API কী বসান।"},
	{ID: "openai-compatible", Name: "OpenAI-compatible API", Auth: "api_key", ChatCapable: true,
		DefaultBase: "", DefaultModel: "",
		HelpEN: "Any OpenAI-compatible endpoint: base URL + model + API key.",
		HelpBN: "যেকোনো OpenAI-ধাঁচের সার্ভিস: base URL + মডেল + API কী।"},
	{ID: "mcp", Name: "MCP server (generic)", Auth: "bridge", ChatCapable: false,
		HelpEN: "Orbital itself is the MCP server (same bridge/token as Muse). Point any MCP client at the connect details; GUI actions always need your local Allow.",
		HelpBN: "Orbital নিজেই MCP সার্ভার (Muse-এর একই ব্রিজ/টোকেন)। যেকোনো MCP ক্লায়েন্টে কানেক্ট তথ্য দিন; কাজের আগে আপনার অনুমতি লাগবেই।"},
}

func providerByID(id string) (Provider, bool) {
	for _, p := range Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// Status is UI-safe: saved-indicator only, never a secret value.
type Status struct {
	Provider
	BaseURL     string `json:"baseUrl"`
	Model       string `json:"model"`
	ClientID    string `json:"clientId,omitempty"`
	ProjectID   string `json:"projectId,omitempty"`
	Connected   bool   `json:"connected"`
	KeySaved    bool   `json:"keySaved"`
	Active      bool   `json:"active"`
	OAuthState  string `json:"oauthState,omitempty"` // idle|waiting|done|failed|cancelled
	OAuthError  string `json:"oauthError,omitempty"`
	RedirectURI string `json:"redirectUri,omitempty"`
}

type Manager struct {
	Store *config.Store
	Creds credstore.Store
	// OpenBrowser opens the system browser for OAuth. Injected by main.
	OpenBrowser func(url string)
	Client      *http.Client

	mu            sync.Mutex
	creditsMu     sync.Mutex
	creditsCache  map[string]creditCacheEntry
	chatCancels   map[int64]context.CancelFunc
	chatSeq       int64
	cancelEpoch   int64
	retryAfterSec int
	oauth         map[string]*oauthFlow
	oauthGen      int64
	refreshMu     sync.Mutex // singleflight refresh
	// Endpoint overrides for tests (fake exchange servers).
	OpenRouterAuthURL  string
	OpenRouterKeysURL  string
	HFAuthorizeURL     string
	HFTokenURL         string
	GoogleAuthorizeURL string
	GoogleTokenURL     string
}

type oauthFlow struct {
	gen      int64
	ctx      context.Context
	state    string
	verifier string
	cancel   context.CancelFunc
	status   string
	err      string
	redirect string
}

func New(store *config.Store, creds credstore.Store) *Manager {
	return &Manager{
		Store: store, Creds: creds,
		// No client-wide timeout: chat ctx is 45s (slow models need
		// it); exchange/refresh set their own request deadlines.
		Client: &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && !isLoopback(req.URL.Hostname()) {
				return errors.New("provider redirect refused: non-HTTPS")
			}
			if len(via) > 0 && req.URL.Host != via[0].URL.Host {
				// Go strips Authorization cross-host, but not custom
				// key headers (x-api-key / x-goog-api-key).
				req.Header.Del("x-api-key")
				req.Header.Del("x-goog-api-key")
				req.Header.Del("x-goog-user-project")
			}
			return nil
		}},
		oauth:              map[string]*oauthFlow{},
		OpenRouterAuthURL:  "https://openrouter.ai/auth",
		OpenRouterKeysURL:  "https://openrouter.ai/api/v1/auth/keys",
		HFAuthorizeURL:     "https://huggingface.co/oauth/authorize",
		HFTokenURL:         "https://huggingface.co/oauth/token",
		GoogleAuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth",
		GoogleTokenURL:     "https://oauth2.googleapis.com/token",
	}
}

func credRef(provider string) string         { return "ai:" + provider }
func clientSecretRef(provider string) string { return "ai:" + provider + ":client-secret" }

// ValidateBaseURL: https anywhere, http only on loopback.
func ValidateBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("base URL ঠিক নয় / invalid base URL")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && isLoopback(u.Hostname()) {
		return nil
	}
	return errors.New("শুধু https (বা লোকাল http://127.0.0.1) চলবে / only https, or loopback http")
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Save stores non-secret config + (optionally) a new secret in credstore.
// An empty apiKey keeps the previously saved one.
func (m *Manager) Save(provider, baseURL, model, apiKey, clientID, clientSecret, projectID string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	p, ok := providerByID(provider)
	if !ok {
		return errors.New("অজানা প্রোভাইডার / unknown provider")
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = p.DefaultBase
	}
	if baseURL != "" {
		if err := ValidateBaseURL(baseURL); err != nil {
			return err
		}
	}
	model = strings.TrimSpace(model)
	if provider == "gemini" && model != "" {
		model = MigrateGeminiModel(model)
	}
	if p.ChatCapable && provider != "orbital" && provider != "ollama" && model == "" {
		model = p.DefaultModel
	}
	if p.ChatCapable && provider != "orbital" && model == "" && provider != "ollama" {
		return errors.New("মডেলের নাম দিন / model is required")
	}
	apiKey = cleanPastedKey(apiKey)
	if apiKey != "" {
		if err := m.Creds.Set(credRef(provider), apiKey); err != nil {
			return errors.New("কী নিরাপদে রাখা যায়নি / could not store key safely")
		}
	}
	if strings.TrimSpace(clientSecret) != "" {
		if err := m.Creds.Set(clientSecretRef(provider), strings.TrimSpace(clientSecret)); err != nil {
			return errors.New("client secret নিরাপদে রাখা যায়নি / could not store client secret")
		}
	}
	_, err := m.Store.Update(func(c *config.Config) {
		if c.AIProviders == nil {
			c.AIProviders = map[string]config.AIProviderConfig{}
		}
		pc := c.AIProviders[provider]
		// Changing the base URL voids a previous Connected claim
		// (different endpoint, untested). A model-only change does
		// NOT disconnect: the login/key connection is unchanged,
		// only which model runs shifts (permanent-connect rule);
		// the picker tests the new model right after saving, and
		// a definitive test failure still clears Connected below.
		oldBase := pc.BaseURL
		if oldBase == "" {
			oldBase = p.DefaultBase
		}
		if oldBase != "" && oldBase != baseURL {
			pc.Connected = false
		}
		pc.BaseURL, pc.Model = baseURL, model
		pc.CredRef = credRef(provider)
		if clientID != "" {
			pc.ClientID = strings.TrimSpace(clientID)
		}
		if projectID != "" {
			pc.ProjectID = strings.TrimSpace(projectID)
		}
		if pc.AuthMethod == "" {
			pc.AuthMethod = p.Auth
		}
		if apiKey != "" || strings.TrimSpace(clientSecret) != "" {
			pc.Connected = false // new key: must Test before claiming connected
			if provider == "huggingface" && apiKey != "" {
				pc.AuthMethod = "token"
			}
		}
		c.AIProviders[provider] = pc
	})
	return err
}

func (m *Manager) cfg(provider string) config.AIProviderConfig {
	c := m.Store.Get()
	if pc, ok := c.AIProviders[provider]; ok {
		if provider == "gemini" {
			pc.Model = MigrateGeminiModel(pc.Model)
		}
		return pc
	}
	p, _ := providerByID(provider)
	return config.AIProviderConfig{BaseURL: p.DefaultBase, Model: p.DefaultModel, CredRef: credRef(provider)}
}

// brainSelection is the v5.8 manual brain choice (orbital default,
// muse bridge, or a connected provider id), migrating old configs.
func brainSelection(c config.Config) string {
	// BrainSelection is the manual choice and wins; AIActiveProvider
	// is only its mirror / old-config migration source.
	// v6.5: normalize so "Muse"/" muse " can never bypass the
	// Muse queue and silently fall back to the local brain.
	if v := strings.ToLower(strings.TrimSpace(c.BrainSelection)); v != "" {
		return v
	}
	if v := strings.ToLower(strings.TrimSpace(c.AIActiveProvider)); v != "" {
		return v
	}
	return "orbital"
}

// Selection returns the manually selected brain id.
func (m *Manager) Selection() string { return brainSelection(m.Store.Get()) }

// Statuses returns every provider's UI-safe status.
func (m *Manager) Statuses() []Status {
	c := m.Store.Get()
	out := make([]Status, 0, len(Providers))
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range Providers {
		pc := c.AIProviders[p.ID]
		base, model := pc.BaseURL, pc.Model
		if base == "" && p.ID != "ollama" {
			// Ollama loopback default stays out of bootstrap/UI payloads;
			// empty means local default when saving/testing.
			base = p.DefaultBase
		}
		if model == "" {
			model = p.DefaultModel
		}
		if p.ID == "gemini" {
			model = MigrateGeminiModel(model)
		}
		st := Status{
			Provider: p, BaseURL: base, Model: model,
			ClientID: pc.ClientID, ProjectID: pc.ProjectID,
			Connected: pc.Connected, KeySaved: m.Creds.Has(credRef(p.ID)),
			Active: brainSelection(c) == p.ID,
		}
		if p.ID == "orbital" {
			st.Connected = true
		}
		if p.ID == "muse" || p.ID == "mcp" {
			st.Connected = c.MuseEnabled
			st.KeySaved = true
		}
		if f := m.oauth[p.ID]; f != nil {
			st.OAuthState, st.OAuthError, st.RedirectURI = f.status, f.err, f.redirect
		}
		// Pre-login redirect is shown by the UI from the stable port
		// constant, keeping localhost out of bootstrap payloads.
		out = append(out, st)
	}
	return out
}

// SetActive is the single brain-selection validation rule, shared
// by /api/ai/active and /api/brain/select (v7.0 B4): orbital/muse
// always selectable; any other brain must be chat-capable AND
// connected (ollama included). IDs are normalized.
// CancelInFlight aborts a running provider request (brain switch
// must never leave the old brain executing in parallel).
func (m *Manager) CancelInFlight() {
	m.mu.Lock()
	m.cancelEpoch++
	cancels := make([]context.CancelFunc, 0, len(m.chatCancels))
	for _, c := range m.chatCancels {
		cancels = append(cancels, c)
	}
	m.mu.Unlock()
	for _, c := range cancels {
		c()
	}
}

func (m *Manager) SetActive(provider string) error {
	// Cancel in-flight provider work only after a successful,
	// actual selection change: re-selecting the same brain and
	// failed switches must not kill a running request (the old
	// unconditional cancel at entry did both).
	old := m.Selection()
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "llm" {
		// v7.6 Local LLM (GGUF): selectable always; chat path gives
		// an honest "download/select a model" error if none chosen.
		_, err := m.Store.Update(func(c *config.Config) {
			c.BrainSelection = "llm"
			c.AIActiveProvider = "llm"
		})
		if err == nil && old != provider {
			m.CancelInFlight()
		}
		return err
	}
	p, ok := providerByID(provider)
	if !ok {
		return errors.New("অজানা প্রোভাইডার / unknown provider")
	}
	if provider != "orbital" && provider != "muse" && !p.ChatCapable {
		return errors.New("এই প্রোভাইডার চ্যাট ব্রেন নয় / not a chat provider")
	}
	// Validate Connected INSIDE the update (v7.5 TOCTOU): a
	// concurrent Disconnect cannot leave a disconnected brain selected.
	var selErr error
	_, err := m.Store.Update(func(c *config.Config) {
		if provider != "orbital" && provider != "muse" {
			if pc, ok := c.AIProviders[provider]; !ok || !pc.Connected {
				selErr = errors.New("আগে সংযোগ পরীক্ষা (Test) করে Connected করুন / test the connection first")
				return
			}
		}
		c.BrainSelection = provider
		c.AIActiveProvider = provider
	})
	if selErr != nil {
		return selErr
	}
	if err == nil && old != provider {
		m.CancelInFlight()
	}
	return err
}

// Disconnect removes the stored secret and marks the provider disconnected.
func (m *Manager) Disconnect(provider string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if _, ok := providerByID(provider); !ok {
		return errors.New("অজানা প্রোভাইডার / unknown provider")
	}
	m.CancelInFlight()
	_ = m.Creds.Delete(credRef(provider))
	_ = m.Creds.Delete(clientSecretRef(provider))
	m.CancelOAuth(provider)
	_, err := m.Store.Update(func(c *config.Config) {
		if pc, ok := c.AIProviders[provider]; ok {
			pc.Connected = false
			c.AIProviders[provider] = pc
		}
		if c.AIActiveProvider == provider {
			c.AIActiveProvider = "orbital"
		}
		if c.BrainSelection == provider {
			c.BrainSelection = "orbital"
		}
	})
	return err
}

func (m *Manager) markConnected(provider, method string) {
	_, _ = m.Store.Update(func(c *config.Config) {
		if c.AIProviders == nil {
			c.AIProviders = map[string]config.AIProviderConfig{}
		}
		pc := c.AIProviders[provider]
		p, _ := providerByID(provider)
		if pc.BaseURL == "" {
			pc.BaseURL = p.DefaultBase
		}
		if pc.Model == "" {
			pc.Model = p.DefaultModel
		}
		pc.CredRef = credRef(provider)
		pc.AuthMethod = method
		pc.Connected = true
		c.AIProviders[provider] = pc
		// v7.0 B4: connecting/testing NEVER changes the selected
		// brain. Selection is manual (v5.8 selector); an explicit
		// Orbital choice is indistinguishable from the default in
		// stored config, so auto-select on connect overrode it.
		// The provider becomes selectable; the user picks it.
	})
}

// markDisconnected clears only the Connected claim (secret kept):
// a failed test must never leave a stale Connected badge.
func (m *Manager) markDisconnected(provider string) {
	_, _ = m.Store.Update(func(c *config.Config) {
		if pc, ok := c.AIProviders[provider]; ok && pc.Connected {
			pc.Connected = false
			c.AIProviders[provider] = pc
		}
	})
}

// tokenBundle is what OAuth providers store (JSON) in credstore.
type tokenBundle struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"` // unix
	APIKey       string `json:"apiKey,omitempty"`    // OpenRouter issued key
}

// secret returns the bearer/key for a provider, refreshing OAuth if needed.
func (m *Manager) secret(provider string) (string, bool) {
	raw, ok := m.Creds.Get(credRef(provider))
	if !ok {
		return "", false
	}
	var tb tokenBundle
	if json.Unmarshal([]byte(raw), &tb) == nil && (tb.AccessToken != "" || tb.APIKey != "") {
		if tb.APIKey != "" {
			return tb.APIKey, true
		}
		if tb.ExpiresAt > 0 && time.Now().Unix() > tb.ExpiresAt-60 && tb.RefreshToken != "" {
			if fresh, err := m.refresh(provider, tb); err == nil {
				return fresh, true
			}
		}
		return tb.AccessToken, tb.AccessToken != ""
	}
	return raw, raw != "" // plain API key
}

func (m *Manager) refresh(provider string, tb tokenBundle) (string, error) {
	m.refreshMu.Lock() // singleflight: parallel chats share one refresh
	defer m.refreshMu.Unlock()
	// Re-read: another goroutine may have just refreshed+rotated.
	if raw, ok := m.Creds.Get(credRef(provider)); ok {
		var cur tokenBundle
		if json.Unmarshal([]byte(raw), &cur) == nil && cur.AccessToken != "" {
			if cur.ExpiresAt > time.Now().Unix()+60 {
				return cur.AccessToken, nil
			}
			if cur.RefreshToken != "" {
				tb = cur // rotated bundle wins over caller's stale copy
			}
		}
	}
	pc := m.cfg(provider)
	form := url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tb.RefreshToken},
		"client_id": {pc.ClientID},
	}
	endpoint := ""
	switch provider {
	case "huggingface":
		endpoint = m.HFTokenURL
	case "gemini":
		endpoint = m.GoogleTokenURL
		if sec, ok := m.Creds.Get(clientSecretRef(provider)); ok {
			form.Set("client_secret", sec)
		}
	default:
		return "", errors.New("no refresh for provider")
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer rcancel()
	req, rerr := http.NewRequestWithContext(rctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if rerr != nil {
		return "", rerr
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Only an auth rejection (400 invalid_grant / 401) means the
		// login is dead; 429/5xx are transient and must not clear
		// the Connected claim.
		if resp.StatusCode != 400 && resp.StatusCode != 401 {
			return "", errors.New("refresh failed: provider busy")
		}
		_, _ = m.Store.Update(func(c *config.Config) {
			if pc, ok := c.AIProviders[provider]; ok {
				pc.Connected = false
				c.AIProviders[provider] = pc
			}
		})
		return "", errors.New("refresh failed: login expired")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.AccessToken == "" {
		return "", errors.New("refresh failed")
	}
	tb.AccessToken = out.AccessToken
	if out.RefreshToken != "" {
		tb.RefreshToken = out.RefreshToken // rotation
	}
	if out.ExpiresIn > 0 {
		tb.ExpiresAt = time.Now().Unix() + out.ExpiresIn
	} else {
		tb.ExpiresAt = 0 // unknown: do not re-refresh on every call
	}
	data, _ := json.Marshal(tb)
	_ = m.Creds.Set(credRef(provider), string(data))
	return tb.AccessToken, nil
}

// ---- PKCE ----

func NewPKCE() (verifier, challenge string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable")
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge
}

func randomState() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable")
	}
	return hex.EncodeToString(b)
}

// OpenHFTokenPage opens the fixed Hugging Face token page in the
// system browser (v7.14 easy connect: no client_id dead end).
func (m *Manager) OpenHFTokenPage() {
	if m.OpenBrowser != nil {
		m.OpenBrowser("https://huggingface.co/settings/tokens")
	}
}

// StartOAuth begins a loopback-callback OAuth flow and opens the system
// browser. Returns immediately; poll Statuses for oauthState.
func (m *Manager) StartOAuth(provider string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	p, ok := providerByID(provider)
	if !ok || (p.Auth != "oauth" && p.Auth != "oauth_or_key") {
		return errors.New("এই প্রোভাইডারে লগইন নেই / this provider has no account login")
	}
	pc := m.cfg(provider)
	if p.NeedsClientID && strings.TrimSpace(pc.ClientID) == "" {
		return errors.New("OAuth-এর জন্য client_id লাগবে — অথবা সহজ পথে টোকেন পেস্ট করে Test করুন / OAuth needs a client_id, or paste a token and press Test")
	}
	if p.NeedsProject && strings.TrimSpace(pc.ProjectID) == "" {
		return errors.New("আগে Google Cloud project id বসান / add your GCP project id first")
	}
	// Loopback listener: prefer a stable port so HF/Google redirect URIs
	// can be registered once; fall back to any free port.
	var ln net.Listener
	var err error
	for _, port := range []int{47892, 47893, 47894, 0} {
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			break
		}
	}
	if err != nil {
		return errors.New("লগইনের জন্য লোকাল পোর্ট খোলা যায়নি / could not open loopback callback")
	}
	verifier, challenge := NewPKCE()
	state := randomState()
	// OpenRouter has no state echo: secret callback path carries it.
	cbPath := "/callback"
	if provider == "openrouter" {
		cbPath = "/callback/" + state
	}
	redirect := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, cbPath)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	m.mu.Lock()
	m.oauthGen++
	flow := &oauthFlow{gen: m.oauthGen, ctx: ctx, state: state, verifier: verifier, cancel: cancel, status: "waiting", redirect: redirect}
	if old := m.oauth[provider]; old != nil && old.cancel != nil {
		old.cancel()
	}
	m.oauth[provider] = flow
	m.mu.Unlock()

	authURL := m.authorizeURL(provider, pc, redirect, state, challenge)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != cbPath {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		// OpenRouter returns ?code= without state; HF/Google echo state.
		if provider != "openrouter" && q.Get("state") != state {
			// Ignore, do not finish: a stray/forged request to the
			// loopback port must not cancel a real login in progress.
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<h2>Login check failed. Return to Orbital and try again.</h2>"))
			return
		}
		code := q.Get("code")
		if code == "" {
			m.finishOAuth(provider, flow, "failed", "লগইন বাতিল বা কোড আসেনি। আবার চেষ্টা করুন।")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<h2>Login cancelled. Return to Orbital.</h2>"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<h2>Orbital connected. You can close this tab.</h2>"))
		go func() {
			if err := m.exchangeCtx(ctx, provider, pc, code, verifier, redirect); err != nil {
				m.finishOAuth(provider, flow, "failed", "লগইন শেষ করা যায়নি। আবার চেষ্টা করুন।")
				return
			}
			// Generation guard: stale/cancelled flow never marks connected.
			m.mu.Lock()
			current := m.oauth[provider] == flow && flow.status == "waiting"
			m.mu.Unlock()
			if !current {
				return
			}
			m.markConnected(provider, "oauth")
			m.finishOAuth(provider, flow, "done", "")
		}()
	})}
	go func() {
		_ = srv.Serve(ln)
	}()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
		m.mu.Lock()
		if m.oauth[provider] == flow && flow.status == "waiting" {
			flow.status = "cancelled"
			flow.err = "লগইনের সময় শেষ/বাতিল হয়েছে। আবার চেষ্টা করুন।"
		}
		m.mu.Unlock()
	}()
	if m.OpenBrowser != nil {
		m.OpenBrowser(authURL)
	}
	return nil
}

func (m *Manager) finishOAuth(provider string, flow *oauthFlow, status, errMsg string) {
	m.mu.Lock()
	if m.oauth[provider] == flow {
		flow.status, flow.err = status, errMsg
	}
	m.mu.Unlock()
	if flow.cancel != nil {
		// Small delay so the browser tab can render, then close listener.
		go func() { time.Sleep(300 * time.Millisecond); flow.cancel() }()
	}
}

func (m *Manager) CancelOAuth(provider string) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	m.mu.Lock()
	f := m.oauth[provider]
	if f != nil && f.status == "waiting" {
		f.status = "cancelled"
	}
	m.mu.Unlock()
	if f != nil && f.cancel != nil {
		f.cancel()
	}
}

func (m *Manager) authorizeURL(provider string, pc config.AIProviderConfig, redirect, state, challenge string) string {
	switch provider {
	case "openrouter":
		q := url.Values{
			"callback_url":          {redirect},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
		}
		return m.OpenRouterAuthURL + "?" + q.Encode()
	case "huggingface":
		q := url.Values{
			"response_type": {"code"}, "client_id": {pc.ClientID},
			"redirect_uri": {redirect}, "scope": {"openid profile inference-api"},
			"state": {state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		}
		return m.HFAuthorizeURL + "?" + q.Encode()
	case "gemini":
		q := url.Values{
			"response_type": {"code"}, "client_id": {pc.ClientID},
			"redirect_uri": {redirect},
			"scope":        {"https://www.googleapis.com/auth/generative-language"},
			"state":        {state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
			"access_type": {"offline"}, "prompt": {"consent"},
		}
		return m.GoogleAuthorizeURL + "?" + q.Encode()
	}
	return ""
}

// exchange trades the authorization code for a key/token and stores it.
func (m *Manager) exchange(provider string, pc config.AIProviderConfig, code, verifier, redirect string) error {
	return m.exchangeCtx(context.Background(), provider, pc, code, verifier, redirect)
}
func (m *Manager) exchangeCtx(ctx context.Context, provider string, pc config.AIProviderConfig, code, verifier, redirect string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch provider {
	case "openrouter":
		body, _ := json.Marshal(map[string]string{
			"code": code, "code_verifier": verifier, "code_challenge_method": "S256",
		})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, m.OpenRouterKeysURL, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := m.Client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var out struct {
			Key string `json:"key"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.Key == "" {
			return errors.New("openrouter exchange failed")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		data, _ := json.Marshal(tokenBundle{APIKey: out.Key})
		return m.Creds.Set(credRef(provider), string(data))
	case "huggingface", "gemini":
		endpoint := m.HFTokenURL
		form := url.Values{
			"grant_type": {"authorization_code"}, "code": {code},
			"redirect_uri": {redirect}, "client_id": {pc.ClientID},
			"code_verifier": {verifier},
		}
		if provider == "gemini" {
			endpoint = m.GoogleTokenURL
			if sec, ok := m.Creds.Get(clientSecretRef(provider)); ok {
				form.Set("client_secret", sec)
			}
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := m.Client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return errors.New("token exchange failed")
		}
		var out struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresIn    int64  `json:"expires_in"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.AccessToken == "" {
			return errors.New("token exchange failed")
		}
		tb := tokenBundle{AccessToken: out.AccessToken, RefreshToken: out.RefreshToken}
		if out.ExpiresIn > 0 {
			tb.ExpiresAt = time.Now().Unix() + out.ExpiresIn
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		data, _ := json.Marshal(tb)
		return m.Creds.Set(credRef(provider), string(data))
	}
	return errors.New("unknown oauth provider")
}

// TestConnection sends a REAL chat ping and shows the reply, so
// "connected" means the model actually answers (credits/model too).
func (m *Manager) TestConnection(provider string) (bool, string) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	bn := m.Store.Get().Language == "bn"
	pick := func(en, bnText string) string {
		if bn {
			return bnText
		}
		return en
	}
	p, ok := providerByID(provider)
	if !ok {
		return false, pick("Unknown provider.", "অজানা প্রোভাইডার।")
	}
	if provider == "orbital" {
		return true, pick("Orbital Core is fine — running offline.", "Orbital Core ঠিক আছে — অফলাইনে চলছে।")
	}
	if provider == "muse" || provider == "mcp" {
		if m.Store.Get().MuseEnabled {
			return true, pick("The bridge is on.", "ব্রিজ চালু আছে।")
		}
		return false, pick("The bridge is not on yet — press Connect Muse.", "ব্রিজ এখনো চালু হয়নি — Connect Muse চাপুন।")
	}
	pc := m.cfg(provider)
	if _, hasSecret := m.secret(provider); !hasSecret && provider != "ollama" {
		m.markDisconnected(provider) // v7.23.3: failed test clears Connected
		if provider == "huggingface" {
			return false, pick("Paste a Hugging Face token first (huggingface.co/settings/tokens), then press Test. No client_id needed.", "আগে Hugging Face টোকেন পেস্ট করুন (huggingface.co/settings/tokens), তারপর Test চাপুন। client_id লাগবে না।")
		}
		return false, pick("No key/login yet — log in or paste a key first.", "কী/লগইন নেই — আগে লগইন করুন বা কী বসান।")
	}
	testStart := time.Now()
	reply, model, status, err := m.doChatTest(provider)
	latencyMS := time.Since(testStart).Milliseconds()
	if err != nil || strings.TrimSpace(reply) == "" {
		// Only a definitive rejection (bad key/forbidden/bad
		// request/unknown model) clears Connected. Transient
		// failures (429/5xx/timeout/network/empty/credit) must
		// not disconnect a working login — e.g. picking a new
		// model during a rate-limit window.
		switch status {
		case 400, 401, 403, 404:
			m.markDisconnected(provider)
		}
		pe := ClassifyProviderError(provider, p.Name, "test", status, err)
		if bn {
			return false, pe.BN + " [" + pe.ID + "]"
		}
		return false, pe.EN + " [" + pe.ID + "]"
	}
	m.markConnected(provider, pc.AuthMethod)
	snippet := strings.TrimSpace(reply)
	if r := []rune(snippet); len(r) > 80 {
		snippet = string(r[:80]) + "…"
	}
	if bn {
		return true, fmt.Sprintf("সংযোগ ঠিক আছে — %s (%s) উত্তর দিয়েছে (%dms): %q", p.Name, model, latencyMS, snippet)
	}
	return true, fmt.Sprintf("Connection OK — %s (%s) replied in %dms: %q", p.Name, model, latencyMS, snippet)
}

func probeTarget(provider, base string, pc config.AIProviderConfig, secret string) (string, map[string]string) {
	h := map[string]string{}
	switch provider {
	case "ollama":
		if secret != "" {
			h["Authorization"] = "Bearer " + secret
		}
		return base + "/api/tags", h
	case "anthropic":
		h["x-api-key"] = secret
		h["anthropic-version"] = "2023-06-01"
		return base + "/v1/models", h
	case "gemini":
		h["Authorization"] = "Bearer " + secret
		if pc.ProjectID != "" {
			h["x-goog-user-project"] = pc.ProjectID
		}
		return base + "/v1beta/models", h
	default: // OpenAI-compatible family incl. OpenRouter/HF/OpenAI
		if secret != "" {
			h["Authorization"] = "Bearer " + secret
		}
		return base + "/models", h
	}
}

// ChatResult is one provider attempt for the brain router.
type ChatResult struct {
	Reply      string
	Provider   string // display name
	Model      string // model that ACTUALLY answered (auto routing revealed)
	ErrEN      string
	ErrBN      string
	Attempted  bool
	ErrorID    string // short ID shown with the simple reason
	ErrorCode  string
	HTTPStatus int
	Stage      string
	Detail     string // sanitized details-on-tap line
}

// ActiveInfo reports the selected chat provider for UI status/thinking.
func (m *Manager) ActiveInfo() (name, model string, attempted bool) {
	provider := brainSelection(m.Store.Get())
	p, ok := providerByID(provider)
	if !ok || !p.ChatCapable || provider == "orbital" || provider == "muse" || provider == "mcp" {
		return "", "", false
	}
	pc := m.cfg(provider)
	if !pc.Connected && provider != "ollama" {
		return p.Name, pc.Model, false
	}
	model = pc.Model
	if model == "" {
		model = p.DefaultModel
	}
	return p.Name, model, true
}

func providerErrBN(providerName string, status int, err error) string {
	return ClassifyProviderError("", providerName, "chat", status, err).BN
}

func providerErrEN(providerName string, status int, err error) string {
	return ClassifyProviderError("", providerName, "chat", status, err).EN
}

// Chat asks the active provider. Attempted=false only when no chat
// provider is selected/connected; a selected provider that fails
// returns Attempted=true with EN+BN errors (never silent fallback;
// caller picks by reply language, v7.0 B3).
func (m *Manager) Chat(systemPrompt, userText string) ChatResult {
	return m.ChatFor(brainSelection(m.Store.Get()), systemPrompt, userText)
}

// ChatFor chats with the captured selection; never re-reads it, so
// switching brain mid-request cannot reroute the text (v7.5).
func (m *Manager) ChatFor(provider, systemPrompt, userText string) ChatResult {
	provider = strings.ToLower(strings.TrimSpace(provider))
	p, ok := providerByID(provider)
	if !ok || !p.ChatCapable || provider == "orbital" || provider == "muse" || provider == "mcp" {
		return ChatResult{}
	}
	pc := m.cfg(provider)
	if !pc.Connected && provider != "ollama" {
		return ChatResult{Provider: p.Name, Model: pc.Model, Attempted: true,
			ErrEN: p.Name + " is selected but not connected — log in/Test in Settings → AI Connect.",
			ErrBN: p.Name + " সিলেক্ট করা কিন্তু সংযুক্ত নয় — Settings → AI Connect-এ লগইন/Test করুন।"}
	}
	reply, model, status, err := m.doChat(provider, systemPrompt, userText)
	if err != nil || strings.TrimSpace(reply) == "" {
		pe := ClassifyProviderError(provider, p.Name, "chat", status, err)
		return ChatResult{Provider: p.Name, Model: model, Attempted: true,
			ErrEN: pe.EN + " [" + pe.ID + "]", ErrBN: pe.BN + " [" + pe.ID + "]",
			ErrorID: pe.ID, ErrorCode: pe.Code, HTTPStatus: status, Stage: "chat", Detail: pe.Detail}
	}
	return ChatResult{Reply: reply, Provider: p.Name, Model: model, Attempted: true}
}

// chatRetryBackoff is the single limited-retry delay (429/timeout/
// network only; never 401/402). Tests shrink it.
var chatRetryBackoff = 1200 * time.Millisecond

// doChat sends the chat request with at most ONE limited retry for
// retryable failures. A selected provider that fails returns its
// error — never a silent fallback to another brain.
func (m *Manager) doChat(provider, systemPrompt, userText string) (string, string, int, error) {
	m.mu.Lock()
	epoch := m.cancelEpoch
	m.mu.Unlock()
	reply, model, status, err := m.doChatOnce(provider, systemPrompt, userText, false)
	if err == nil || !RetryableProviderError(status, err) {
		return reply, model, status, err
	}
	wait := chatRetryBackoff
	m.mu.Lock()
	if m.retryAfterSec > 0 {
		wait = time.Duration(m.retryAfterSec) * time.Second
		m.retryAfterSec = 0
	}
	m.mu.Unlock()
	// Interruptible backoff: a brain switch/stop during the wait
	// must not let the retry fire for the old brain.
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		cancelled := m.cancelEpoch != epoch
		m.mu.Unlock()
		if cancelled {
			return "", model, 0, context.Canceled
		}
		time.Sleep(50 * time.Millisecond)
	}
	return m.doChatOnce(provider, systemPrompt, userText, false)
}

// doChatTest sends the SMALLEST text ping for the selected model:
// one short user message, small max_tokens, no image, no tools, no
// fallback model array — so a 400 means the selected model/params,
// never extra payload the model does not support (Safin Mac bug).
func (m *Manager) doChatTest(provider string) (string, string, int, error) {
	return m.doChatOnce(provider, "", "Reply with exactly: OK", true)
}

// doChatOnce builds + sends one chat request to a specific provider.
// Returns reply, model that actually answered, HTTP status, error.
func (m *Manager) doChatOnce(provider, systemPrompt, userText string, testPing bool) (string, string, int, error) {
	p, ok := providerByID(provider)
	if !ok {
		return "", "", 0, errors.New("unknown provider")
	}
	pc := m.cfg(provider)
	base := strings.TrimRight(pc.BaseURL, "/")
	if base == "" {
		base = p.DefaultBase
	}
	if err := ValidateBaseURL(base); err != nil {
		return "", pc.Model, 0, err
	}
	secret, _ := m.secret(provider)
	model := pc.Model
	if model == "" {
		model = p.DefaultModel
	}
	var req *http.Request
	var err error
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	m.mu.Lock()
	if m.chatCancels == nil {
		m.chatCancels = map[int64]context.CancelFunc{}
	}
	m.chatSeq++
	chatID := m.chatSeq
	m.chatCancels[chatID] = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.chatCancels, chatID)
		m.mu.Unlock()
	}()
	switch provider {
	case "anthropic":
		maxTok := 512
		if testPing {
			maxTok = 64
		}
		body, _ := json.Marshal(map[string]any{
			"model": model, "max_tokens": maxTok, "system": systemPrompt,
			"messages": []map[string]string{{"role": "user", "content": userText}},
		})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/messages", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("x-api-key", secret)
			req.Header.Set("anthropic-version", "2023-06-01")
		}
	case "gemini":
		body, _ := json.Marshal(map[string]any{
			"systemInstruction": map[string]any{"parts": []map[string]string{{"text": systemPrompt}}},
			"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": userText}}}},
		})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost,
			base+"/v1beta/models/"+url.PathEscape(model)+":generateContent", bytes.NewReader(body))
		if err == nil {
			if strings.HasPrefix(secret, "ya29.") {
				req.Header.Set("Authorization", "Bearer "+secret) // OAuth token
			} else if secret != "" {
				req.Header.Set("x-goog-api-key", secret) // API key in header, never URL
			}
			if pc.ProjectID != "" {
				req.Header.Set("x-goog-user-project", pc.ProjectID)
			}
		}
	case "ollama":
		body, _ := json.Marshal(map[string]any{
			"model": model, "stream": false,
			"messages": []map[string]string{
				{"role": "system", "content": systemPrompt},
				{"role": "user", "content": userText},
			},
		})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/chat", bytes.NewReader(body))
		if err == nil && secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
	default: // OpenAI-compatible incl. OpenRouter
		msgs := []map[string]string{{"role": "user", "content": userText}}
		if !testPing && systemPrompt != "" {
			msgs = append([]map[string]string{{"role": "system", "content": systemPrompt}}, msgs...)
		}
		payload := map[string]any{
			"model": model, "stream": false, "messages": msgs,
		}
		if testPing {
			payload["max_tokens"] = 64 // smallest valid ping, no tools/image
		}
		if provider == "openrouter" && !testPing {
			if fb := openRouterFallbacks(model); len(fb) > 1 {
				payload["models"] = fb // free->free fallback on rate limit
			}
		}
		body, _ := json.Marshal(payload)
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
		if err == nil && secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		if err == nil && provider == "openrouter" {
			req.Header.Set("X-Title", "Orbital Agent")
		}
	}
	if err != nil || req == nil {
		return "", model, 0, errors.New("request build failed")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.Client.Do(req)
	if err != nil {
		return "", model, 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, aerr := strconv.Atoi(strings.TrimSpace(ra)); aerr == nil && secs > 0 {
				if secs > 10 {
					secs = 10 // capped
				}
				m.mu.Lock()
				m.retryAfterSec = secs
				m.mu.Unlock()
			}
		}
		return "", model, resp.StatusCode, fmt.Errorf("status %d: %s",
			resp.StatusCode, safeProviderErrorBody(data))
	}
	if msg := errorFrameOn200(data); msg != "" {
		return "", model, 200, fmt.Errorf("status 200: %s", msg)
	}
	reply, actualModel, ok := extractReply(provider, data)
	if !ok || strings.TrimSpace(reply) == "" {
		return "", model, resp.StatusCode, errors.New("empty reply")
	}
	if actualModel != "" {
		model = actualModel // auto routing must reveal who answered
	}
	return reply, model, resp.StatusCode, nil
}

func extractReply(provider string, data []byte) (string, string, bool) {
	switch provider {
	case "anthropic":
		var out struct {
			Model   string `json:"model"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(data, &out) == nil && len(out.Content) > 0 {
			var sb strings.Builder
			for _, c := range out.Content {
				sb.WriteString(c.Text)
			}
			if sb.Len() > 0 {
				return sb.String(), out.Model, true
			}
		}
	case "gemini":
		var out struct {
			ModelVersion string `json:"modelVersion"`
			Candidates   []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if json.Unmarshal(data, &out) == nil && len(out.Candidates) > 0 {
			var sb strings.Builder
			for _, part := range out.Candidates[0].Content.Parts {
				sb.WriteString(part.Text)
			}
			if sb.Len() > 0 {
				return sb.String(), out.ModelVersion, true
			}
		}
	case "ollama":
		var out struct {
			Model   string `json:"model"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(data, &out) == nil && out.Message.Content != "" {
			return out.Message.Content, out.Model, true
		}
	default:
		var out struct {
			Model   string `json:"model"`
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal(data, &out) == nil && len(out.Choices) > 0 && out.Choices[0].Message.Content != "" {
			return out.Choices[0].Message.Content, out.Model, true
		}
	}
	return "", "", false
}

// safeProviderErrorBody extracts only the provider's error message
// (never the request, key, or private text), sanitized + truncated,
// so a 400 is diagnosable instead of "did not answer (400)".
func safeProviderErrorBody(data []byte) string {
	var out struct {
		Error struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
	}
	msg := ""
	if json.Unmarshal(data, &out) == nil {
		msg = out.Error.Message
		if msg == "" {
			msg = out.Message
		}
	}
	if strings.TrimSpace(msg) == "" {
		return "no error detail from provider"
	}
	return SanitizeDetail(msg)
}

// cleanPastedKey trims whitespace and smart quotes a paste can add.
func cleanPastedKey(k string) string {
	k = strings.TrimSpace(k)
	k = strings.Trim(k, "\"'`\u201c\u201d\u2018\u2019")
	return strings.TrimSpace(k)
}

// errorFrameOn200 detects an error object / captive-portal HTML
// returned with HTTP 200 (SSE error frame, proxy login page).
func errorFrameOn200(data []byte) string {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "<") {
		return "unexpected web page instead of API reply (captive portal/proxy?)"
	}
	var out struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &out) == nil && out.Error != nil && out.Error.Message != "" {
		return SanitizeDetail(out.Error.Message)
	}
	return ""
}
