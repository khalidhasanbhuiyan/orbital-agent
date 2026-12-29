// Package brainpkg implements Orbital Brain Package spec v1 (see
// BRAIN_SPEC.md): a brain is a .gguf/.onnx file, a folder, or a
// .zip/.orbitalbrain archive containing manifest.json + model file.
// The registry only references the user's file (no copy by default);
// Orbital Core (built-in) is always available as fallback. External
// brains need a runtime (llama.cpp llama-server / Ollama, both MIT);
// without one the honest status is "runtime connect korte hobe".
package brainpkg

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const SpecVersion = 1

// MaxSpecVersion: spec 2 = Brain v4 orbital-neural-v1 packages
// (pure-Go inference in internal/brain, v7.3). Spec 1 stays
// gguf/onnx/orbital (NB). Newer specs still ask for an app update.
const MaxSpecVersion = 2

const (
	maxManifestBytes = 64 << 10
	maxZipEntries    = 2000
	maxZipTotalBytes = 32 << 30 // declared uncompressed cap (zip-bomb guard)
	minModelBytes    = 1024
)

type Capabilities struct {
	Vision    bool     `json:"vision"`
	Voice     bool     `json:"voice"`
	Tools     bool     `json:"tools"`
	Languages []string `json:"languages"`
}

type Manifest struct {
	SpecVersion   int          `json:"specVersion"`
	Name          string       `json:"name"`
	Version       string       `json:"version"`
	Author        string       `json:"author"`
	License       string       `json:"license,omitempty"`
	Format        string       `json:"format"` // gguf|onnx|orbital|orbital-neural-v1
	Capabilities  Capabilities `json:"capabilities"`
	ContextTokens int          `json:"contextTokens"`
	MinRamMB      int          `json:"minRamMB"`
	GPU           bool         `json:"gpu"`
	Entrypoint    string       `json:"entrypoint,omitempty"`
	ModelFile     string       `json:"modelFile,omitempty"`
	WeightsFile   string       `json:"weightsFile,omitempty"` // spec 2 neural weights
	Params        int64        `json:"params,omitempty"`      // spec 2 trainable params
}

// Adapter is the contract a brain runtime plugs into (BRAIN_SPEC.md).
// A future first-party Orbital brain implements this with no app change.
type Adapter interface {
	Load(entry Entry) error
	ChatPlan(req ChatRequest) (ChatResponse, error)
	VisionFrame(req VisionRequest) (ChatResponse, error)
	ToolCall(req ToolRequest) (ChatResponse, error)
	Unload() error
	Health() Health
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type ToolDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}
type PlanStep struct {
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Text   string `json:"text,omitempty"`
	Label  string `json:"label,omitempty"`
}
type ChatRequest struct {
	Messages           []Message `json:"messages"`
	CustomInstructions string    `json:"customInstructions,omitempty"`
	Language           string    `json:"language,omitempty"`
}
type VisionRequest struct {
	FrameJPEG []byte    `json:"-"`
	Messages  []Message `json:"messages"`
}
type ToolRequest struct {
	Messages []Message `json:"messages"`
	Tools    []ToolDef `json:"tools"`
}
type ChatResponse struct {
	Reply string     `json:"reply"`
	Steps []PlanStep `json:"steps,omitempty"`
}
type Health struct {
	OK      bool   `json:"ok"`
	Status  string `json:"status"` // ready|runtime_missing|error
	Message string `json:"message"`
}

// Entry is one registered brain (reference only, file not copied).
type Entry struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Path     string   `json:"path"`
	Format   string   `json:"format"`
	SizeMB   float64  `json:"sizeMb"`
	SHA256   string   `json:"sha256,omitempty"` // file/package digest recorded at registration
	Active   bool     `json:"active"`
	Compat   string   `json:"compat"` // ok|incompatible
	Status   string   `json:"status"`
	StatusBN string   `json:"statusBn"`
	Manifest Manifest `json:"manifest"`
}

type registry struct {
	Entries  []Entry `json:"entries"`
	ActiveID string  `json:"activeId"` // "" = Orbital Core default
}

// Manager persists the registry atomically (brains.json in config dir).
type Manager struct {
	mu       sync.Mutex
	path     string
	reg      registry
	detectFn func() RuntimeInfo
}

type RuntimeInfo struct {
	Available bool   `json:"available"`
	Kind      string `json:"kind,omitempty"` // llama-server|ollama
	Endpoint  string `json:"endpoint,omitempty"`
	Message   string `json:"message"`
	MessageBN string `json:"messageBn"`
}

func New(dir string) *Manager {
	m := &Manager{path: filepath.Join(dir, "brains.json"), detectFn: DetectRuntime}
	_ = m.load()
	return m
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.path)
	if err != nil {
		return err
	}
	var r registry
	if err := json.Unmarshal(data, &r); err != nil {
		_ = os.Rename(m.path, m.path+".corrupt-"+time.Now().Format("20060102-150405"))
		return err
	}
	m.reg = r
	return nil
}

func (m *Manager) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m.reg, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(m.path), ".brains-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, m.path) // atomic replace, no missing-file window
}

// ValidateManifest checks spec compat. Errors are plain Bangla+English.
func ValidateManifest(mf Manifest) error {
	if mf.SpecVersion > MaxSpecVersion {
		return fmt.Errorf("এই ব্রেন নতুন সংস্করণের (spec %d); Orbital আপডেট করুন / brain spec %d is newer than supported %d", mf.SpecVersion, mf.SpecVersion, MaxSpecVersion)
	}
	if mf.SpecVersion < 1 {
		return errors.New("manifest-এ specVersion নেই / manifest missing specVersion")
	}
	switch strings.ToLower(mf.Format) {
	case "gguf", "onnx", "orbital":
		if mf.SpecVersion != 1 {
			return fmt.Errorf("ব্রেন ফরম্যাট %q spec 1 হতে হবে / format %q needs spec 1", mf.Format, mf.Format)
		}
	case "orbital-neural-v1":
		if mf.SpecVersion != 2 {
			return errors.New("orbital-neural-v1 ব্রেন spec 2 হতে হবে / orbital-neural-v1 needs spec 2")
		}
	default:
		return fmt.Errorf("অজানা ব্রেন ফরম্যাট %q (gguf/onnx/orbital/orbital-neural-v1 হতে হবে) / unknown format", mf.Format)
	}
	if strings.TrimSpace(mf.Name) == "" {
		return errors.New("manifest-এ name নেই / manifest missing name")
	}
	for _, p := range []string{mf.Entrypoint, mf.ModelFile, mf.WeightsFile} {
		if p != "" && !insidePackage(p) {
			return fmt.Errorf("entrypoint/modelFile প্যাকেজের বাইরে যেতে পারবে না: %q / path escapes package", p)
		}
	}
	return nil
}

// insidePackage rejects absolute paths and .. traversal.
func insidePackage(p string) bool {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" || strings.HasPrefix(p, "/") || (len(p) > 1 && p[1] == ':') {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// InferManifest builds a manifest for a raw .gguf/.onnx file.
func InferManifest(path string) Manifest {
	format := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	return Manifest{
		SpecVersion: SpecVersion, Name: name, Version: "1.0", Author: "local file",
		Format: format, ModelFile: filepath.Base(path),
		Capabilities: Capabilities{Languages: []string{"en", "bn"}},
	}
}

// Inspect validates a path (file/folder/zip) and returns its Entry
// (without registering). Zip entries are traversal/size checked and
// manifest.json parsed; nothing is extracted.
func Inspect(path string) (Entry, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return Entry{}, errors.New("ফাইলের পথ দিন / give a file path")
	}
	st, err := os.Stat(path)
	if err != nil {
		return Entry{}, errors.New("ফাইলটি পাওয়া যায়নি / file not found: " + filepath.Base(path))
	}
	ext := strings.ToLower(filepath.Ext(path))
	var mf Manifest
	var size int64
	switch {
	case st.IsDir():
		mfFile, err := os.Open(filepath.Join(path, "manifest.json"))
		if err != nil {
			return Entry{}, errors.New("ফোল্ডারে manifest.json নেই / folder has no manifest.json")
		}
		data, err := io.ReadAll(io.LimitReader(mfFile, maxManifestBytes+1))
		_ = mfFile.Close()
		if err != nil {
			return Entry{}, errors.New("manifest.json পড়া যায়নি / manifest is not valid JSON")
		}
		if len(data) > maxManifestBytes {
			return Entry{}, errors.New("manifest.json অনেক বড় / manifest too large")
		}
		if err := json.Unmarshal(data, &mf); err != nil {
			return Entry{}, errors.New("manifest.json পড়া যায়নি / manifest is not valid JSON")
		}
		size = dirSize(path)
		if mf.WeightsFile != "" {
			wp := filepath.Join(path, filepath.FromSlash(mf.WeightsFile))
			if _, err := os.Stat(wp); err != nil {
				return Entry{}, errors.New("weightsFile ফোল্ডারে নেই / weightsFile missing in folder")
			}
			if err := checkContained(path, wp); err != nil {
				return Entry{}, err
			}
		}
		if mf.ModelFile != "" {
			mp := filepath.Join(path, filepath.FromSlash(mf.ModelFile))
			if _, err := os.Stat(mp); err != nil {
				return Entry{}, errors.New("modelFile ফোল্ডারে নেই / modelFile missing in folder")
			}
			if err := checkContained(path, mp); err != nil {
				return Entry{}, err
			}
			if err := validateMagic(mp, strings.TrimPrefix(strings.ToLower(filepath.Ext(mp)), ".")); err != nil {
				return Entry{}, err
			}
		}
	case ext == ".gguf" || ext == ".onnx":
		if st.Size() < minModelBytes {
			return Entry{}, errors.New("ফাইলটি অনেক ছোট, মডেল মনে হচ্ছে না / file too small to be a model")
		}
		if err := validateMagic(path, strings.TrimPrefix(ext, ".")); err != nil {
			return Entry{}, err
		}
		mf = InferManifest(path)
		size = st.Size()
	case ext == ".zip" || ext == ".orbitalbrain":
		mf, size, err = inspectZip(path)
		if err != nil {
			return Entry{}, err
		}
	default:
		return Entry{}, errors.New("শুধু .gguf, .onnx, ফোল্ডার বা .orbitalbrain/.zip চলবে / unsupported brain file type")
	}
	if err := ValidateManifest(mf); err != nil {
		return Entry{}, err
	}
	sha := ""
	if !st.IsDir() {
		if f, err := os.Open(path); err == nil {
			h := sha256.New()
			if _, err := io.Copy(h, f); err == nil {
				sha = hex.EncodeToString(h.Sum(nil))
			}
			_ = f.Close()
		}
	} else {
		sha = folderDigest(path)
	}
	status, statusBN := "Registered. Runtime needed to run it.", "যোগ হয়েছে। চালাতে রানটাইম লাগবে।"
	if f := strings.ToLower(mf.Format); f == "orbital" || f == "orbital-neural-v1" {
		status = "Ready. Runs inside Orbital (built-in brain runtime)."
		statusBN = "প্রস্তুত। Orbital-এর ভিতরেই চলবে।"
	}
	if f := strings.ToLower(mf.Format); f == "gguf" || f == "onnx" {
		// Honest minimum: not connected until a runtime adapter runs it.
		status = "Not connected: " + strings.ToUpper(f) + " runtime needed (llama-server/Ollama). Orbital Core remains the active brain."
		statusBN = "যুক্ত নয়: " + strings.ToUpper(f) + " রানটাইম লাগবে। এখন Orbital Core-ই চলছে।"
	}
	return Entry{
		Name: mf.Name, Path: path, Format: strings.ToLower(mf.Format), SHA256: sha,
		SizeMB: float64(size) / 1e6, Compat: "ok", Manifest: mf,
		Status: status, StatusBN: statusBN,
	}, nil
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// folderDigest hashes manifest + model/weights/knowledge so a
// swapped model in a folder brain is detected (v7.5).
func folderDigest(root string) string {
	h := sha256.New()
	for _, name := range []string{"manifest.json", "model.json", "model_nb.json", "model_neural.json", "weights.bin", "knowledge.json"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		h.Write([]byte(name))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// VerifyEntry recomputes the registered digest; fail closed.
func VerifyEntry(e Entry) bool {
	if e.SHA256 == "" {
		return false
	}
	st, err := os.Stat(e.Path)
	if err != nil {
		return false
	}
	if st.IsDir() {
		return folderDigest(e.Path) == e.SHA256
	}
	f, err := os.Open(e.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == e.SHA256
}

func inspectZip(path string) (Manifest, int64, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return Manifest{}, 0, errors.New("zip/.orbitalbrain ফাইলটি খোলা যায়নি / cannot open package")
	}
	defer r.Close()
	if len(r.File) > maxZipEntries {
		return Manifest{}, 0, errors.New("প্যাকেজে অনেক বেশি ফাইল / too many entries in package")
	}
	var total uint64
	var manifestData []byte
	names := map[string]bool{}
	for _, f := range r.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if !insidePackage(strings.TrimSuffix(name, "/")) {
			return Manifest{}, 0, fmt.Errorf("প্যাকেজে অনিরাপদ পথ আছে: %q / unsafe path in package", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return Manifest{}, 0, errors.New("প্যাকেজে symlink চলবে না / symlinks not allowed in package")
		}
		if f.UncompressedSize64 > maxZipTotalBytes-total {
			return Manifest{}, 0, errors.New("প্যাকেজ অনেক বড় / package too large")
		}
		total += f.UncompressedSize64
		if names[name] {
			return Manifest{}, 0, errors.New("প্যাকেজে একই ফাইল দুবার আছে / duplicate entry in package")
		}
		names[name] = true
		if name == "manifest.json" {
			if f.UncompressedSize64 > maxManifestBytes {
				return Manifest{}, 0, errors.New("manifest.json অনেক বড় / manifest too large")
			}
			rc, err := f.Open()
			if err != nil {
				return Manifest{}, 0, errors.New("manifest.json পড়া যায়নি / cannot read manifest")
			}
			manifestData, err = io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
			_ = rc.Close()
			if err != nil || len(manifestData) > maxManifestBytes {
				return Manifest{}, 0, errors.New("manifest.json পড়া যায়নি / cannot read manifest")
			}
		}
	}
	if manifestData == nil {
		return Manifest{}, 0, errors.New("প্যাকেজে manifest.json নেই / package has no manifest.json")
	}
	var mf Manifest
	if err := json.Unmarshal(manifestData, &mf); err != nil {
		return Manifest{}, 0, errors.New("manifest.json পড়া যায়নি / manifest is not valid JSON")
	}
	if mf.ModelFile != "" && !names[strings.ReplaceAll(mf.ModelFile, "\\", "/")] {
		return Manifest{}, 0, errors.New("modelFile প্যাকেজে নেই / modelFile missing in package")
	}
	if mf.WeightsFile != "" && !names[strings.ReplaceAll(mf.WeightsFile, "\\", "/")] {
		return Manifest{}, 0, errors.New("weightsFile প্যাকেজে নেই / weightsFile missing in package")
	}
	switch strings.ToLower(mf.Format) {
	case "orbital":
		if !names["model.json"] && !names["model_nb.json"] {
			return Manifest{}, 0, errors.New("model.json প্যাকেজে নেই / model missing in package")
		}
	case "orbital-neural-v1":
		for _, req := range []string{"model_nb.json", "model_neural.json", "weights.bin"} {
			if !names[req] {
				return Manifest{}, 0, fmt.Errorf("%s প্যাকেজে নেই / %s missing in package", req, req)
			}
		}
	}
	st, _ := os.Stat(path)
	var size int64
	if st != nil {
		size = st.Size()
	}
	return mf, size, nil
}

// Add registers a brain by reference (no copy). Re-adding same path updates.
func (m *Manager) Add(path string) (Entry, error) {
	entry, err := Inspect(path)
	if err != nil {
		return Entry{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.reg
	before.Entries = append([]Entry(nil), m.reg.Entries...)
	for i, e := range m.reg.Entries {
		if e.Path == entry.Path {
			entry.ID = e.ID
			entry.Active = m.reg.ActiveID == e.ID
			m.reg.Entries[i] = entry
			if err := m.saveLocked(); err != nil {
				m.reg = before
				return Entry{}, err
			}
			return entry, nil
		}
	}
	entry.ID = fmt.Sprintf("brain-%d", time.Now().UnixNano())
	m.reg.Entries = append(m.reg.Entries, entry)
	if err := m.saveLocked(); err != nil {
		m.reg = before
		return Entry{}, err
	}
	return entry, nil
}

// List returns entries (active flagged) — Orbital Core is implicit default.
func (m *Manager) List() []Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Entry, len(m.reg.Entries))
	copy(out, m.reg.Entries)
	for i := range out {
		out[i].Active = out[i].ID == m.reg.ActiveID && m.reg.ActiveID != ""
		// Re-check the referenced file still exists.
		if _, err := os.Stat(out[i].Path); err != nil {
			out[i].Compat = "incompatible"
			out[i].Status = "File missing."
			out[i].StatusBN = "ফাইলটি এখন পাওয়া যাচ্ছে না।"
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) ActiveID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reg.ActiveID
}

// Select sets the active brain; "" selects Orbital Core (always available).
func (m *Manager) Select(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == "" {
		before := m.reg.ActiveID
		m.reg.ActiveID = ""
		if err := m.saveLocked(); err != nil {
			m.reg.ActiveID = before
			return err
		}
		return nil
	}
	for _, e := range m.reg.Entries {
		if e.ID == id {
			if !VerifyEntry(e) {
				return errors.New("ব্রেন ফাইল বদলে গেছে বা পাওয়া যায়নি (SHA মেলেনি) — আবার যোগ করুন / brain file changed or missing, re-add it")
			}
			before := m.reg.ActiveID
			m.reg.ActiveID = id
			if err := m.saveLocked(); err != nil {
				m.reg.ActiveID = before
				return err
			}
			return nil
		}
	}
	return errors.New("ব্রেনটি পাওয়া যায়নি / brain not found")
}

// Remove unregisters a brain (the user's file itself is never deleted).
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, e := range m.reg.Entries {
		if e.ID == id {
			before := m.reg
			before.Entries = append([]Entry(nil), m.reg.Entries...)
			m.reg.Entries = append(m.reg.Entries[:i], m.reg.Entries[i+1:]...)
			if m.reg.ActiveID == id {
				m.reg.ActiveID = ""
			}
			if err := m.saveLocked(); err != nil {
				m.reg = before
				return err
			}
			return nil
		}
	}
	return errors.New("ব্রেনটি পাওয়া যায়নি / brain not found")
}

// ActiveEntry returns the selected brain entry, if any.
func (m *Manager) ActiveEntry() (Entry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.reg.Entries {
		if e.ID == m.reg.ActiveID && m.reg.ActiveID != "" {
			return e, true
		}
	}
	return Entry{}, false
}

// Runtime reports whether a local runtime can actually run external brains.
func (m *Manager) Runtime() RuntimeInfo { return m.detectFn() }

// DetectRuntime probes llama-server (llama.cpp, MIT) and Ollama (MIT) on
// loopback with a short timeout. No download, no third-party setup forced.
func DetectRuntime() RuntimeInfo {
	client := &http.Client{Timeout: 400 * time.Millisecond}
	if resp, err := client.Get("http://127.0.0.1:8080/health"); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			return RuntimeInfo{Available: true, Kind: "llama-server", Endpoint: "http://127.0.0.1:8080",
				Message: "llama-server runtime found.", MessageBN: "llama-server রানটাইম পাওয়া গেছে।"}
		}
	}
	if resp, err := client.Get("http://127.0.0.1:11434/api/tags"); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			return RuntimeInfo{Available: true, Kind: "ollama", Endpoint: "http://127.0.0.1:11434",
				Message: "Ollama runtime found.", MessageBN: "Ollama রানটাইম পাওয়া গেছে।"}
		}
	}
	return RuntimeInfo{Available: false,
		Message:   "No local runtime yet. Orbital Core is active; connect llama-server/Ollama to run this brain.",
		MessageBN: "এখনো লোকাল রানটাইম নেই — runtime connect korte hobe। ততক্ষণ Orbital Core চলবে।"}
}

// OpenAICompatAdapter talks to a detected llama-server/Ollama
// OpenAI-compatible endpoint. Without a runtime it reports honestly.
type OpenAICompatAdapter struct {
	Endpoint string
	Model    string
	Client   *http.Client
}

func (a *OpenAICompatAdapter) Load(Entry) error {
	if a.Endpoint == "" {
		return errors.New("runtime connect korte hobe / no runtime connected")
	}
	return nil
}
func (a *OpenAICompatAdapter) Unload() error { return nil }
func (a *OpenAICompatAdapter) Health() Health {
	if a.Endpoint == "" {
		return Health{OK: false, Status: "runtime_missing", Message: "runtime connect korte hobe"}
	}
	return Health{OK: true, Status: "ready", Message: "runtime connected"}
}
func (a *OpenAICompatAdapter) VisionFrame(req VisionRequest) (ChatResponse, error) {
	return ChatResponse{}, errors.New("vision not supported by this runtime adapter yet")
}
func (a *OpenAICompatAdapter) ToolCall(req ToolRequest) (ChatResponse, error) {
	return a.ChatPlan(ChatRequest{Messages: req.Messages})
}
func (a *OpenAICompatAdapter) ChatPlan(req ChatRequest) (ChatResponse, error) {
	if a.Endpoint == "" {
		return ChatResponse{}, errors.New("runtime connect korte hobe / no runtime connected")
	}
	model := a.Model
	if model == "" {
		model = "local"
	}
	payload, _ := json.Marshal(map[string]any{
		"model": model, "stream": false, "messages": req.Messages,
	})
	client := a.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(a.Endpoint, "/")+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return ChatResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || len(out.Choices) == 0 {
		return ChatResponse{}, errors.New("runtime returned no reply")
	}
	return ChatResponse{Reply: out.Choices[0].Message.Content}, nil
}

// SidecarAdapter is the future llama.cpp sidecar slot: a pinned
// llama-server binary would be downloaded only with explicit consent +
// SHA-256 verification exactly like whisper/cloudflared, then spawned
// per selected GGUF brain. It is NOT bundled unverified in v3.2; until
// that pinned download exists, Health honestly reports runtime_missing
// unless a user-run llama-server/Ollama is detected (OpenAICompatAdapter).
type SidecarAdapter struct{ OpenAICompatAdapter }

func (a *SidecarAdapter) Load(entry Entry) error {
	if a.Endpoint == "" {
		return errors.New("llama.cpp sidecar not installed yet: runtime connect korte hobe (pinned consent download planned, see BRAIN_SPEC.md)")
	}
	return a.OpenAICompatAdapter.Load(entry)
}

// validateMagic: GGUF magic "GGUF", ONNX protobuf (no fixed magic: reject
// obvious text/zip/exe), orbital zip PK. Extension alone is not proof.
func validateMagic(path, format string) error {
	f, err := os.Open(path)
	if err != nil {
		return errors.New("ফাইলটি পড়া যায়নি / file not readable")
	}
	defer f.Close()
	head := make([]byte, 8)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	switch strings.ToLower(format) {
	case "gguf":
		if string(head[:min(4, n)]) != "GGUF" {
			return errors.New("এটা আসল GGUF ফাইল নয় / not a real GGUF file")
		}
	case "onnx":
		if n < 2 || head[0] == '<' || string(head[:min(2, n)]) == "PK" || string(head[:min(2, n)]) == "MZ" {
			return errors.New("এটা আসল ONNX ফাইল নয় / not a real ONNX file")
		}
	case "orbital":
		if string(head[:min(2, n)]) != "PK" {
			return errors.New("এটা আসল .orbitalbrain প্যাকেজ নয় / not a real package")
		}
	}
	return nil
}

// checkContained: resolved model path must stay inside package folder
// (symlink escape rejected).
func checkContained(root, p string) error {
	rRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		rRoot, _ = filepath.Abs(root)
	}
	rP, err := filepath.EvalSymlinks(p)
	if err != nil {
		return errors.New("modelFile পাওয়া যায়নি / modelFile missing")
	}
	rel, err := filepath.Rel(rRoot, rP)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("modelFile প্যাকেজের বাইরে (symlink) / modelFile escapes package")
	}
	return nil
}
