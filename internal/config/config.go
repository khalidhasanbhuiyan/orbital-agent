package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const AppName = "OrbitalAgent"
const Version = "7.28.18"

// DefaultRelayURL is the permanent relay endpoint baked in at build
// time, e.g.:
//
//	go build -ldflags "-X orbital-agent/internal/config.DefaultRelayURL=https://relay.example"
//
// Empty in source builds: no relay is assumed. Precedence in main's
// relayURL(): ORBITAL_RELAY_URL env > user RelayURL setting > this
// default. It is a public endpoint, never a secret; the pairing
// token still authenticates every forwarded MCP request.
var DefaultRelayURL string

// Config holds persistent user settings stored in %APPDATA%\OrbitalAgent\config.json
// (or ~/.config/OrbitalAgent/config.json on non-Windows).
// AIProviderConfig is the NON-SECRET part of an AI Connect provider.
// API keys / OAuth tokens / client secrets live only in credstore
// (Windows DPAPI); config holds provider/model/baseURL/credential-ref.
type AIProviderConfig struct {
	BaseURL    string `json:"baseUrl,omitempty"`
	Model      string `json:"model,omitempty"`
	CredRef    string `json:"credRef,omitempty"`
	ClientID   string `json:"clientId,omitempty"`   // public OAuth client id (not secret)
	ProjectID  string `json:"projectId,omitempty"`  // Google Cloud project (not secret)
	AuthMethod string `json:"authMethod,omitempty"` // oauth|api_key|none|bridge
	Connected  bool   `json:"connected,omitempty"`
}

type Config struct {
	Language              string                      `json:"language"`           // "en" or "bn"
	Theme                 string                      `json:"theme"`              // "normal" or "glass"
	GlassOpacity          int                         `json:"glassOpacity"`       // 50-98
	VoiceEnabled          bool                        `json:"voiceEnabled"`       // speak replies aloud
	VoiceEngine           string                      `json:"voiceEngine"`        // "auto", "native", "browser"
	SafeMode              bool                        `json:"safeMode"`           // require confirmation for shell/close/lock/destructive ops
	ScreenFPS             int                         `json:"screenFps"`          // 1-12 FPS for live feed
	ScreenQuality         int                         `json:"screenQuality"`      // JPEG quality 35-90
	ScreenMaxWidth        int                         `json:"screenMaxWidth"`     // max capture width (640-1920)
	MuseEnabled           bool                        `json:"museEnabled"`        // enables /mcp HTTP bridge
	MusePaired            bool                        `json:"musePaired"`         // permanent pairing intent: auto-reconnect until explicit Disconnect
	MuseToken             string                      `json:"museToken"`          // pairing bearer token for Muse MCP connector
	UseLocalLLM           bool                        `json:"useLocalLlm"`        // optional Ollama/LM Studio auto-detect (still zero API key)
	LocalLLMEndpoint      string                      `json:"localLlmEndpoint"`   // e.g. http://127.0.0.1:11434
	LocalLLMModel         string                      `json:"localLlmModel"`      // empty = auto-pick first installed model
	AutoCheckUpdates      bool                        `json:"autoCheckUpdates"`   // silent background update check via hidden repo link
	ActionSpeed           string                      `json:"actionSpeed"`        // "deliberate", "balanced" (default) or "fast"
	CustomInstructions    string                      `json:"customInstructions"` // user's standing instructions for the agent (max 2000 chars)
	GuideMode             bool                        `json:"guideMode"`          // show-only: overlay the target, never click/type
	ControlMode           string                      `json:"controlMode"`        // do|guide|readonly|background
	SafetyLevel           string                      `json:"safetyLevel"`        // smart|ask (ask = approve every mutating step)
	DualCheck             bool                        `json:"dualCheck"`          // second verifier before mutating steps
	ShareScope            string                      `json:"shareScope"`         // full|window|area capture scope
	ShareWindow           string                      `json:"shareWindow,omitempty"`
	ShareArea             [4]int                      `json:"shareArea,omitempty"` // normalized 0-1000 x,y,w,h
	FirstRunCompleted     bool                        `json:"firstRunCompleted"`
	VoiceLang             string                      `json:"voiceLang"`        // auto|en|bn transcription language
	VoiceLangUserSet      bool                        `json:"voiceLangUserSet"` // user explicitly chose; else default auto
	ScreenUserSet         bool                        `json:"screenUserSet"`    // user chose feed settings; RAM profile must not overwrite
	AIActiveProvider      string                      `json:"aiActiveProvider"` // provider id used for chat fallback
	BrainSelection        string                      `json:"brainSelection"`   // manual brain: orbital|muse|<provider id>
	AIProviders           map[string]AIProviderConfig `json:"aiProviders,omitempty"`
	WakeWord              bool                        `json:"wakeWord"`               // "Orbital" wake, default off
	VoiceMode             string                      `json:"voiceMode"`              // wake|manual (manual = mic fully off idle)
	RelayURL              string                      `json:"relayUrl,omitempty"`     // stable WSS relay
	WakeConsent           bool                        `json:"wakeConsent"`            // first-run mic-always consent
	LearningEnabled       bool                        `json:"learningEnabled"`        // local lessons on/off
	LearningShareConsent  bool                        `json:"learningShareConsent"`   // anonymized learning share; agreement toggle default ON
	LearningAgreementDone bool                        `json:"learningAgreementDone"`  // first-run agreement agreed; no collect/send before
	LLMModelFile          string                      `json:"llmModelFile,omitempty"` // selected GGUF file name in LocalAppData\Orbital\models
	WakeAsked             bool                        `json:"wakeAsked"`              // wake consent card already shown
}

func Default() Config {
	return Config{
		Language:             "en",
		Theme:                "glass",
		GlassOpacity:         82,
		VoiceEnabled:         true,
		VoiceEngine:          "whisper",
		SafeMode:             true,
		ScreenFPS:            5,
		ScreenQuality:        68,
		ScreenMaxWidth:       1280,
		MuseEnabled:          false,
		MuseToken:            "",    // stored in DPAPI credstore, never config
		UseLocalLLM:          false, // Ollama opt-in only
		LocalLLMEndpoint:     "http://127.0.0.1:11434",
		LocalLLMModel:        "",
		AutoCheckUpdates:     true,
		ActionSpeed:          "balanced",
		GuideMode:            false,
		ControlMode:          "do",
		SafetyLevel:          "smart",
		DualCheck:            true,
		ShareScope:           "full",
		VoiceLang:            "auto", // Auto default (EN forced caused heard-sound failures)
		AIActiveProvider:     "orbital",
		BrainSelection:       "orbital",
		VoiceMode:            "manual",
		LearningEnabled:      true,
		LearningShareConsent: true, // agreement toggle default ON; no collect before agreement
		AIProviders:          map[string]AIProviderConfig{},
	}
}

func generateToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		// Fail closed: never fall back to a guessable pairing token.
		panic("crypto/rand unavailable")
	}
	return "orb_" + hex.EncodeToString(b)
}

// GenerateToken mints a fresh pairing token (rotation on connect/disconnect).
func GenerateToken() string { return generateToken(24) }

type Store struct {
	mu      sync.RWMutex
	path    string
	cfg     Config
	loadErr error // unreadable config: Update must not overwrite it
}

func ConfigDir() string {
	if runtime.GOOS == "windows" {
		if appdata := os.Getenv("APPDATA"); appdata != "" {
			return filepath.Join(appdata, AppName)
		}
	}
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			dir := filepath.Join(home, "Library", "Application Support", AppName)
			// Migrate: keep using pre-v7.20 ~/.config location if it
			// already holds config and the new dir does not.
			old := filepath.Join(home, ".config", AppName)
			if _, err := os.Stat(filepath.Join(old, "config.json")); err == nil {
				if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
					return old
				}
			}
			return dir
		}
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, AppName)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".orbital-agent")
	}
	return filepath.Join(home, ".config", AppName)
}

// HealthyMarkerPath is where the post-update health marker
// lives: Application Support (ConfigDir), NEVER beside the
// executable. On Mac the executable is inside the signed
// Orbital.app bundle; writing Orbital.healthy there breaks the
// bundle signature seal.
func HealthyMarkerPath() string {
	return filepath.Join(ConfigDir(), "Orbital.healthy")
}

func NewStore() *Store { return NewStoreAt(ConfigDir()) }

// Dir is the directory holding config.json.
func (s *Store) Dir() string { return filepath.Dir(s.path) }

// NewStoreAt: store in a specific dir (tests must never touch the
// real user config — v7.7 test pollution root cause).
func NewStoreAt(dir string) *Store {
	_ = os.MkdirAll(dir, 0o700)
	s := &Store{
		path: filepath.Join(dir, "config.json"),
		cfg:  Default(),
	}
	if err := s.Load(); err != nil {
		s.loadErr = err
	}
	return s
}

// MaxCustomInstructions caps standing instructions so config stays small and
// prompts stay bounded.
const MaxCustomInstructions = 2000

func validBrainSelection(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// validateLocked normalises the v3 fields in place. Unknown action speeds
// fall back to "balanced" (never "fast": a typo must not speed the agent up).
func validateV3(c *Config) {
	switch strings.ToLower(c.VoiceLang) {
	case "en", "bn":
		c.VoiceLang = strings.ToLower(c.VoiceLang)
	default:
		c.VoiceLang = "auto"
	}
	if c.AIProviders == nil {
		c.AIProviders = map[string]AIProviderConfig{}
	}
	// v5.8/v6.3: BrainSelection is authoritative. Old configs may
	// carry only aiActiveProvider (migrate it), or only brainSelection
	// with aiActiveProvider empty/default — the manual choice must
	// never be overwritten by the mirror field (selection bug).
	c.BrainSelection = strings.ToLower(strings.TrimSpace(c.BrainSelection))
	c.AIActiveProvider = strings.ToLower(strings.TrimSpace(c.AIActiveProvider))
	if c.BrainSelection == "" {
		c.BrainSelection = c.AIActiveProvider
	}
	if !validBrainSelection(c.BrainSelection) {
		c.BrainSelection = "orbital"
	}
	c.AIActiveProvider = c.BrainSelection // mirror always in sync
	// Voice mode: wake|manual, migrate from wakeWord bool.
	switch strings.ToLower(strings.TrimSpace(c.VoiceMode)) {
	case "wake":
		c.VoiceMode = "wake"
		c.WakeWord = c.WakeConsent
	case "manual":
		c.VoiceMode = "manual"
		c.WakeWord = false
	default:
		if c.WakeWord && c.WakeConsent {
			c.VoiceMode = "wake"
		} else {
			c.VoiceMode = "manual"
			c.WakeWord = false
		}
	}
	// Screen caps for battery: feed never needs >960px / >5fps in the pill.
	if c.ScreenMaxWidth > 960 {
		c.ScreenMaxWidth = 960
	}
	if c.ScreenFPS > 5 {
		c.ScreenFPS = 5
	}
	switch c.ActionSpeed {
	case "deliberate", "balanced", "fast":
	default:
		c.ActionSpeed = "balanced"
	}
	// control/safety/share modes; guideMode mirrors controlMode.
	switch strings.ToLower(strings.TrimSpace(c.ControlMode)) {
	case "guide", "readonly", "background":
		c.ControlMode = strings.ToLower(strings.TrimSpace(c.ControlMode))
	case "do":
		if c.GuideMode {
			c.ControlMode = "guide" // legacy guideMode wins over default do
		} else {
			c.ControlMode = "do"
		}
	default:
		if c.GuideMode {
			c.ControlMode = "guide"
		} else {
			c.ControlMode = "do"
		}
	}
	c.GuideMode = c.ControlMode == "guide"
	if strings.ToLower(strings.TrimSpace(c.SafetyLevel)) == "ask" {
		c.SafetyLevel = "ask"
	} else {
		c.SafetyLevel = "smart"
	}
	switch strings.ToLower(strings.TrimSpace(c.ShareScope)) {
	case "window", "area":
		c.ShareScope = strings.ToLower(strings.TrimSpace(c.ShareScope))
	default:
		c.ShareScope = "full"
	}
	for i := range c.ShareArea {
		if c.ShareArea[i] < 0 {
			c.ShareArea[i] = 0
		}
		if c.ShareArea[i] > 1000 {
			c.ShareArea[i] = 1000
		}
	}
	if r := []rune(c.CustomInstructions); len(r) > MaxCustomInstructions {
		c.CustomInstructions = string(r[:MaxCustomInstructions])
	}
}

func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s.saveLocked()
		}
		return err // permission/IO error: never overwrite settings with defaults
	}
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		// Corrupt config: quarantine it (never silently destroy) and
		// start from safe defaults.
		quarantine := s.path + ".corrupt-" + time.Now().Format("20060102-150405")
		_ = os.Rename(s.path, quarantine)
		s.cfg = cfg
		_ = s.saveLocked()
		return fmt.Errorf("config was corrupt; quarantined to %s", filepath.Base(quarantine))
	}
	if cfg.Language != "bn" {
		cfg.Language = "en"
	}
	if cfg.Theme != "normal" {
		cfg.Theme = "glass"
	}
	if cfg.ScreenFPS < 1 || cfg.ScreenFPS > 15 {
		cfg.ScreenFPS = 5
	}
	if cfg.ScreenQuality < 30 || cfg.ScreenQuality > 95 {
		cfg.ScreenQuality = 68
	}
	if cfg.ScreenMaxWidth < 480 || cfg.ScreenMaxWidth > 2560 {
		cfg.ScreenMaxWidth = 1280
	}
	if cfg.GlassOpacity < 45 || cfg.GlassOpacity > 100 {
		cfg.GlassOpacity = 82
	}
	// MuseToken migrates to DPAPI credstore in main; empty here is fine.
	// migration: forced EN default broke Bangla/Banglish voice;
	// unless the user explicitly chose a language, use Auto.
	if !cfg.VoiceLangUserSet {
		cfg.VoiceLang = "auto"
	}
	// Default() pre-fills BrainSelection=orbital; an old config
	// without the key must migrate from aiActiveProvider instead of
	// silently resetting the user's brain to Orbital.
	var rawKeys map[string]json.RawMessage
	if json.Unmarshal(data, &rawKeys) == nil {
		if _, ok := rawKeys["brainSelection"]; !ok {
			cfg.BrainSelection = ""
		}
		// Pre-pairing configs: a saved token / Muse brain / enabled
		// bridge means the user already connected once. Infer paired
		// so update+reboot reconnects instead of disconnecting.
		if _, ok := rawKeys["musePaired"]; !ok &&
			(cfg.MuseToken != "" || cfg.MuseEnabled ||
				cfg.BrainSelection == "muse" || cfg.AIActiveProvider == "muse") {
			cfg.MusePaired = true
		}
	}
	validateV3(&cfg)
	s.cfg = cfg
	return nil
}

func cloneConfig(c Config) Config {
	out := c
	if c.AIProviders != nil {
		out.AIProviders = make(map[string]AIProviderConfig, len(c.AIProviders))
		for k, v := range c.AIProviders {
			out.AIProviders[k] = v
		}
	}
	return out
}

func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneConfig(s.cfg) // caller can never mutate the live map
}

func (s *Store) Update(fn func(*Config)) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != nil {
		// Corrupt config was quarantined and defaults saved by Load;
		// only a still-unreadable file blocks writes.
		if _, err := os.Stat(s.path); err != nil {
			return cloneConfig(s.cfg), s.loadErr
		}
		s.loadErr = nil
	}
	before := cloneConfig(s.cfg)
	fn(&s.cfg)
	if s.cfg.Language != "bn" {
		s.cfg.Language = "en"
	}
	if s.cfg.Theme != "normal" {
		s.cfg.Theme = "glass"
	}
	if s.cfg.ScreenFPS < 1 {
		s.cfg.ScreenFPS = 1
	} else if s.cfg.ScreenFPS > 15 {
		s.cfg.ScreenFPS = 15
	}
	if s.cfg.ScreenQuality < 30 {
		s.cfg.ScreenQuality = 30
	} else if s.cfg.ScreenQuality > 95 {
		s.cfg.ScreenQuality = 95
	}
	if s.cfg.GlassOpacity < 45 {
		s.cfg.GlassOpacity = 45
	} else if s.cfg.GlassOpacity > 100 {
		s.cfg.GlassOpacity = 100
	}
	validateV3(&s.cfg)
	if err := s.saveLocked(); err != nil {
		s.cfg = before // rollback: memory must match disk on save failure
		return cloneConfig(s.cfg), err
	}
	return cloneConfig(s.cfg), nil
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp") // unique: concurrent saves never collide
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil { // fsync before replace: crash-safe
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := replaceFile(tmp, s.path); err != nil { // MoveFileEx replace on Windows
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Safe returns config for the UI: never includes the Muse token.
func (c Config) Safe() map[string]any {
	return map[string]any{
		"language": c.Language, "theme": c.Theme, "glassOpacity": c.GlassOpacity,
		"voiceEnabled": c.VoiceEnabled, "voiceEngine": c.VoiceEngine,
		"safeMode": c.SafeMode, "screenFps": c.ScreenFPS,
		"screenQuality": c.ScreenQuality, "screenMaxWidth": c.ScreenMaxWidth,
		"museEnabled": c.MuseEnabled, "useLocalLlm": c.UseLocalLLM,
		"autoCheckUpdates": c.AutoCheckUpdates,
		"actionSpeed":      c.ActionSpeed, "customInstructions": c.CustomInstructions,
		"guideMode": c.GuideMode, "controlMode": c.ControlMode, "safetyLevel": c.SafetyLevel,
		"dualCheck": c.DualCheck, "shareScope": c.ShareScope, "shareWindow": c.ShareWindow, "shareArea": c.ShareArea, "voiceLang": c.VoiceLang, "llmModelFile": c.LLMModelFile,
		"aiActiveProvider": c.AIActiveProvider, "brainSelection": c.BrainSelection, "aiProviders": c.AIProviders,
		"wakeWord": c.WakeWord, "voiceMode": c.VoiceMode, "wakeConsent": c.WakeConsent, "wakeAsked": c.WakeAsked,
		"learningEnabled": c.LearningEnabled, "learningShareConsent": c.LearningShareConsent,
		"learningAgreementDone": c.LearningAgreementDone,
	}
}

// SavedLanguage reads only the saved UI language (default "en") for
// native dialogs/tray before the store exists. English by default;
// Bangla only when the user selected it.
func SavedLanguage() string {
	data, err := os.ReadFile(filepath.Join(ConfigDir(), "config.json"))
	if err != nil {
		return "en"
	}
	var raw struct {
		Language string `json:"language"`
	}
	if json.Unmarshal(data, &raw) == nil && raw.Language == "bn" {
		return "bn"
	}
	return "en"
}
