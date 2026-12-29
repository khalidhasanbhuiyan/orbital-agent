package llm

// Brain v6 runtime: the Orbital Brain GGUF runs on the same
// embedded llama.cpp engine as Local LLM models, but it is NOT a
// Local LLM picker entry and must not use the Local LLM JSON-schema
// grammar — Brain v6 was trained to answer chat in plain text and
// commands as mode JSON. Idle unload (5 min) and the RAM-based
// context cap are shared with the Local LLM path; only one model
// is loaded at a time, so switching brains frees the other's RAM.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ensureLoadedPath loads the GGUF at an explicit path (the Brain
// Update install location, outside the Local LLM models dir).
func (m *Manager) ensureLoadedPath(ctx context.Context, modelPath string) (*engineProc, error) {
	m.loadMu.Lock()
	defer m.loadMu.Unlock()
	file := "brain:" + filepath.Base(modelPath)
	if fi, err := os.Stat(modelPath); err == nil {
		file += fmt.Sprintf(":%d:%d", fi.Size(), fi.ModTime().UnixNano())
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
	if fi, err := os.Stat(modelPath); err != nil || fi.Size() == 0 {
		return nil, errors.New("orbital brain file is missing or incomplete — run Brain Update again")
	}
	m.Unload()
	exe, err := m.ensureEngine()
	if err != nil {
		return nil, err
	}
	gpu := m.gpuEngineInstalled() && gpuAvailable()
	eng, err := m.startEngine(ctx, exe, modelPath, file, gpu)
	if err != nil && gpu {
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

// ChatBrainFile runs one turn on the GGUF brain at modelPath with
// the caller's system prompt and history. No grammar constraint:
// plain chat stays plain, command plans come back as trained JSON.
func (m *Manager) ChatBrainFile(ctx context.Context, modelPath, system string,
	history []ChatMessage, user string) (string, error) {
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
	eng, err := m.ensureLoadedPath(ctx, modelPath)
	if err != nil {
		return "", err
	}
	msgs := []ChatMessage{{Role: "system", Content: system}}
	msgs = append(msgs, history...)
	msgs = append(msgs, ChatMessage{Role: "user", Content: user})
	body, _ := json.Marshal(map[string]any{
		"model": "orbital-brain", "messages": msgs, "stream": false,
		"temperature": 0.1, "max_tokens": 420,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", eng.port),
		bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+eng.apiKey)
	client := &http.Client{Timeout: 300 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("orbital brain engine not responding: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("orbital brain error (%d): %s",
			resp.StatusCode, lastLine(string(data)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &out) != nil || len(out.Choices) == 0 {
		return "", errors.New("orbital brain returned an unreadable reply")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}
