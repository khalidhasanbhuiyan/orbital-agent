package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// engineProc is one llama-server sidecar: loopback only, random
// port + random API key, hidden window, killed on unload/quit.
// Orbital owns its lifecycle; the user never sees a console.
type engineProc struct {
	cmd       *exec.Cmd
	port      int
	apiKey    string
	modelFile string
	gpu       bool
	done      chan struct{}
	logTail   *tailBuffer
}

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 8192 {
		t.buf = t.buf[len(t.buf)-8192:]
	}
	return len(p), nil
}
func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func serverExeName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

func (m *Manager) engineReady() bool {
	if p := os.Getenv("ORBITAL_LLAMA_SERVER"); p != "" {
		_, err := os.Stat(p)
		return err == nil
	}
	_, err := os.Stat(filepath.Join(m.engineDir(), serverExeName()))
	return err == nil
}

func (m *Manager) gpuEngineInstalled() bool {
	_, err := os.Stat(filepath.Join(m.engineDir(), "ggml-vulkan.dll"))
	return err == nil
}

// ensureEngine extracts the embedded CPU engine (Windows) on first
// use; verified by size+SHA before extraction. On other platforms
// the engine comes from ORBITAL_LLAMA_SERVER / PATH (dev + tests).
func (m *Manager) ensureEngine() (string, error) {
	if p := os.Getenv("ORBITAL_LLAMA_SERVER"); p != "" {
		return p, nil
	}
	exe := filepath.Join(m.engineDir(), serverExeName())
	if fi, err := os.Stat(exe); err == nil && fi.Size() > 1<<20 {
		return exe, nil // extracted once; survives update/reinstall
	}
	if len(embeddedEngineZip) == 0 {
		if p, err := exec.LookPath("llama-server"); err == nil {
			return p, nil
		}
		return "", errors.New("local LLM engine is not bundled in this build")
	}
	if int64(len(embeddedEngineZip)) != engineZipSize {
		return "", errors.New("bundled LLM engine failed verification")
	}
	sum := sha256Hex(embeddedEngineZip)
	if !strings.EqualFold(sum, engineZipSHA) {
		return "", errors.New("bundled LLM engine failed verification")
	}
	if err := m.ensureDirs(); err != nil {
		return "", err
	}
	zipPath := filepath.Join(m.RootDir(), "llama-engine.zip")
	if err := os.WriteFile(zipPath, embeddedEngineZip, 0o644); err != nil {
		return "", err
	}
	defer os.Remove(zipPath)
	if err := extractZipSafe(zipPath, m.engineDir()); err != nil {
		return "", err
	}
	if _, err := os.Stat(exe); err != nil {
		return "", errors.New("LLM engine install failed")
	}
	return exe, nil
}

// DownloadGPUEngine fetches the Vulkan build (consent + size shown
// in UI first), verifies SHA, extracts over the CPU engine. The
// Vulkan build also runs CPU-only with -ngl 0 as fallback.
func (m *Manager) DownloadGPUEngine(ctx context.Context, consent bool) error {
	if !consent {
		return errors.New("download needs your confirmation / ডাউনলোডে আপনার অনুমতি লাগবে")
	}
	if runtime.GOOS != "windows" {
		return errors.New("GPU engine is Windows-only in this build")
	}
	m.mu.Lock()
	if m.download != nil && (m.download.State == "downloading" || m.download.State == "verifying") {
		m.mu.Unlock()
		return errors.New("a download is already running / একটি ডাউনলোড চলছে")
	}
	dctx, cancel := context.WithCancel(ctx)
	m.downloadCtx = cancel
	m.download = &DownloadState{ID: "gpu-engine", BytesTotal: gpuEngineSize, State: "downloading"}
	m.mu.Unlock()
	go func() {
		err := m.runGPUEngineDownload(dctx)
		if err != nil {
			state := "error"
			if errors.Is(err, context.Canceled) {
				state = "cancelled"
			}
			m.setDownload(func(d *DownloadState) { d.State = state; d.Error = err.Error() })
			return
		}
		m.setDownload(func(d *DownloadState) { d.State = "done"; d.Percent = 100 })
	}()
	return nil
}

func (m *Manager) runGPUEngineDownload(ctx context.Context) error {
	if _, err := m.ensureEngine(); err != nil {
		return err
	}
	m.Unload()
	zipPath := filepath.Join(m.RootDir(), "llama-gpu-engine.zip.part")
	// Resume a partial GPU-engine download like model downloads.
	var have int64
	if fi, err := os.Stat(zipPath); err == nil {
		have = fi.Size()
	}
	if have > gpuEngineSize {
		_ = os.Remove(zipPath)
		have = 0
	}
	done := have
	if have < gpuEngineSize {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, gpuEngineURL, nil)
		if err != nil {
			return err
		}
		if have > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}
		resp, err := m.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if have > 0 && resp.StatusCode == http.StatusOK {
			have, done = 0, 0 // server ignored Range
		}
		if have > 0 && resp.StatusCode == http.StatusPartialContent &&
			!contentRangeStartsAt(resp.Header.Get("Content-Range"), have) {
			return errors.New("GPU engine download resume refused by server; retry")
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			return fmt.Errorf("download failed (%d)", resp.StatusCode)
		}
		flag := os.O_CREATE | os.O_WRONLY
		if have > 0 {
			flag |= os.O_APPEND
		} else {
			flag |= os.O_TRUNC
		}
		f, err := os.OpenFile(zipPath, flag, 0o644)
		if err != nil {
			return err
		}
		buf := make([]byte, 256<<10)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := f.Write(buf[:n]); werr != nil {
					f.Close()
					return werr
				}
				done += int64(n)
				if done > gpuEngineSize {
					f.Close()
					return errors.New("download larger than expected; stopped")
				}
				d := done
				m.setDownload(func(s *DownloadState) {
					s.BytesDone = d
					s.Percent = int(d * 100 / gpuEngineSize)
				})
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				f.Close()
				return rerr
			}
		}
		if err := f.Close(); err != nil {
			return err
		}
	} // have < gpuEngineSize (complete .part skips the network)
	m.setDownload(func(s *DownloadState) { s.State = "verifying" })
	sum, err := hashFile(zipPath)
	if err != nil {
		return err
	}
	if done != gpuEngineSize || !strings.EqualFold(sum, gpuEngineSHA) {
		_ = os.Remove(zipPath)
		return errors.New("GPU engine failed verification; deleted, please retry")
	}
	// Extract only the server + backend DLLs (flat, traversal-safe).
	if err := extractZipSafe(zipPath, m.engineDir()); err != nil {
		return err
	}
	_ = os.Remove(zipPath)
	return nil
}

func (m *Manager) LoadedFile() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.engine == nil {
		return ""
	}
	return m.engine.modelFile
}

// ctxSize caps context by RAM (plan: 4k-8k default).
func (m *Manager) ctxSizeFor(file string) int {
	if strings.HasPrefix(file, "brain:") {
		return 4096 // Brain v6: fixed cap, KV RAM stays bounded
	}
	return m.ctxSize()
}

func (m *Manager) ctxSize() int {
	switch {
	case m.totalRAMGB >= 16:
		return 8192
	case m.totalRAMGB >= 8:
		return 6144
	default:
		return 4096
	}
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

// ensureLoaded starts the sidecar for the selected model (or reuses
// the running one). GPU offload when the Vulkan engine is installed;
// CPU fallback if GPU start fails. Idle unload frees RAM.
func (m *Manager) ensureLoaded(ctx context.Context) (*engineProc, error) {
	m.loadMu.Lock()
	defer m.loadMu.Unlock()
	// First use after install/reinstall: auto-detect the model
	// already on this PC and load it — no re-download, no manual
	// re-select. Weights load only here (or Preload when the
	// Local LLM brain is selected), never at plain startup.
	m.EnsureDiscovered()
	file := m.UsableSelectedFile()
	if file == "" {
		if restoring := m.RestoringFile(); restoring != "" {
			return nil, errors.New("local model is being restored from this PC — try again in a moment, no download needed")
		}
		if sel := m.SelectedFile(); sel != "" {
			return nil, errors.New("selected local model file is damaged or incomplete — download it again in Settings → Local LLM")
		}
		return nil, errors.New("no local model selected — Settings → Local LLM, download or add a model first")
	}
	m.mu.Lock()
	if m.engine != nil && m.engine.modelFile == file {
		eng := m.engine
		m.lastUsed = time.Now()
		m.mu.Unlock()
		select {
		case <-eng.done:
			m.mu.Lock()
			if m.engine == eng {
				m.engine = nil
			}
			m.mu.Unlock()
		default:
			return eng, nil
		}
	} else {
		m.mu.Unlock()
	}
	m.Unload()
	exe, err := m.ensureEngine()
	if err != nil {
		return nil, err
	}
	modelPath := filepath.Join(m.ModelsDir(), file)
	if !m.validModelFile(modelPath, file) {
		return nil, errors.New("selected local model file is damaged or incomplete — download it again in Settings → Local LLM")
	}
	gpu := m.gpuEngineInstalled() && gpuAvailable()
	eng, err := m.startEngine(ctx, exe, modelPath, file, gpu)
	if err != nil && gpu {
		// GPU start failed (driver/VRAM): honest CPU fallback.
		eng, err = m.startEngine(ctx, exe, modelPath, file, false)
	}
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.engine = eng
	m.lastUsed = time.Now()
	m.mu.Unlock()
	go m.idleWatcher(eng)
	return eng, nil
}

func (m *Manager) startEngine(ctx context.Context, exe, modelPath, file string, gpu bool) (*engineProc, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	threads := runtime.NumCPU() / 2
	if threads < 2 {
		threads = 2
	}
	if threads > 16 {
		threads = 16
	}
	ngl := "0"
	if gpu {
		ngl = "999"
	}
	apiKey := randomHex(24)
	args := []string{
		"-m", modelPath,
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--api-key", apiKey,
		"-c", strconv.Itoa(m.ctxSizeFor(file)),
		"-t", strconv.Itoa(threads),
		"-ngl", ngl,
		"-fa", "auto",
		"-ctk", "q8_0", "-ctv", "q8_0",
		"--parallel", "1", // one slot: KV cache RAM stays small
		"--no-webui",
	}
	// Vision projector (phase 3 groundwork): if a matching mmproj
	// sits beside the model, pass it so vision works when asked.
	if mm := m.findMMProj(file); mm != "" {
		args = append(args, "--mmproj", mm)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	hideWindow(cmd)
	tail := &tailBuffer{}
	cmd.Stdout = tail
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("could not start local LLM engine: %w", err)
	}
	assignJob(cmd) // Windows Job Object: sidecar dies with Orbital
	eng := &engineProc{cmd: cmd, port: port, apiKey: apiKey,
		modelFile: file, gpu: gpu, done: make(chan struct{}), logTail: tail}
	go func() { _ = cmd.Wait(); close(eng.done) }()
	// Wait for /health (model load can take a while for 14B).
	deadline := time.Now().Add(180 * time.Second)
	hc := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		select {
		case <-eng.done:
			return nil, fmt.Errorf("local LLM engine stopped while loading the model: %s", lastLine(tail.String()))
		case <-ctx.Done():
			killProc(cmd)
			return nil, ctx.Err()
		default:
		}
		req, _ := http.NewRequest(http.MethodGet,
			fmt.Sprintf("http://127.0.0.1:%d/health", port), nil)
		req.Header.Set("Authorization", "Bearer "+apiKey)
		if resp, err := hc.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return eng, nil
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	killProc(cmd)
	return nil, errors.New("local LLM model took too long to load")
}

func (m *Manager) findMMProj(modelFile string) string {
	entries, _ := os.ReadDir(m.ModelsDir())
	for _, e := range entries {
		if strings.HasPrefix(strings.ToLower(e.Name()), "mmproj") &&
			strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
			return filepath.Join(m.ModelsDir(), e.Name())
		}
	}
	return ""
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			if len(t) > 200 {
				t = t[:200]
			}
			return t
		}
	}
	return "no details"
}

func (m *Manager) idleWatcher(eng *engineProc) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		m.mu.Lock()
		current := m.engine == eng
		idle := time.Since(m.lastUsed)
		m.mu.Unlock()
		if !current {
			return
		}
		select {
		case <-eng.done:
			m.mu.Lock()
			if m.engine == eng {
				m.engine = nil
			}
			m.mu.Unlock()
			return
		default:
		}
		if idle > idleUnload {
			m.Unload() // free RAM when not in use
			return
		}
	}
}

// Unload stops the sidecar and frees model RAM immediately.
func (m *Manager) Unload() {
	m.mu.Lock()
	eng := m.engine
	m.engine = nil
	m.mu.Unlock()
	if eng != nil && eng.cmd != nil && eng.cmd.Process != nil {
		killProc(eng.cmd)
	}
}

// StopGeneration cancels an in-flight generation (Stop button).
func (m *Manager) StopGeneration() {
	m.mu.Lock()
	cancel := m.genCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatStream streams tokens from the local model. onToken may be
// nil. Returns the full reply text. Context cancel = Stop.
func (m *Manager) ChatStream(ctx context.Context, system string, history []ChatMessage, user string, onToken func(string)) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.genCancel = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		m.genCancel = nil
		m.lastUsed = time.Now()
		m.mu.Unlock()
	}()
	eng, err := m.ensureLoaded(ctx)
	if err != nil {
		return "", err
	}
	msgs := []ChatMessage{{Role: "system", Content: system}}
	msgs = append(msgs, history...)
	msgs = append(msgs, ChatMessage{Role: "user", Content: user})
	// Arena consensus: grammar-constrained JSON plan, low temp,
	// Go-side validation + risk tiers remain the authority.
	body, _ := json.Marshal(map[string]any{
		"model": "local", "messages": msgs, "stream": true,
		"temperature": 0.2, "max_tokens": 1024,
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name": "orbital_plan", "strict": true,
				"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"reply": map[string]any{"type": "string", "maxLength": 1200},
						"steps": map[string]any{
							"type": "array", "maxItems": 5,
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"action": map[string]any{"type": "string", "enum": []string{"open", "close_app", "type", "hotkey", "scroll", "media", "screenshot", "stats", "windows"}},
									"target": map[string]any{"type": "string", "maxLength": 300},
									"text":   map[string]any{"type": "string", "maxLength": 2000},
									"label":  map[string]any{"type": "string", "maxLength": 120},
								},
								"required":             []string{"action", "target", "label"},
								"additionalProperties": false,
							},
						},
					},
					"required":             []string{"reply", "steps"},
					"additionalProperties": false,
				},
			},
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", eng.port),
		bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+eng.apiKey)
	resp, err := m.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("local LLM engine not responding: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("local LLM error (%d): %s", resp.StatusCode, lastLine(string(b)))
	}
	var full strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(line[5:])
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil || len(chunk.Choices) == 0 {
			continue
		}
		tok := chunk.Choices[0].Delta.Content
		if tok == "" {
			continue // reasoning tokens are not shown as the answer
		}
		full.WriteString(tok)
		if onToken != nil {
			onToken(tok)
		}
		if ctx.Err() != nil {
			return full.String(), ctx.Err()
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return full.String(), err
	}
	if ctx.Err() != nil {
		return full.String(), ctx.Err()
	}
	return full.String(), nil
}
