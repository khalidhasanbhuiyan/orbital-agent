package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type LocalLLMStatus struct {
	Available bool   `json:"available"`
	Endpoint  string `json:"endpoint"`
	Model     string `json:"model"`
	Provider  string `json:"provider"`
}

type ollamaTagsResp struct {
	Models []struct {
		Name string `json:"name"`
	} `json:"models"`
}

// DetectLocalLLM checks whether a zero-API-key local Ollama server is running.
func DetectLocalLLM(endpoint, preferredModel string) LocalLLMStatus {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if ep == "" {
		ep = "http://127.0.0.1:11434"
	}
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Get(ep + "/api/tags")
	if err != nil {
		return LocalLLMStatus{Available: false, Endpoint: ep, Provider: "built-in"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return LocalLLMStatus{Available: false, Endpoint: ep, Provider: "built-in"}
	}
	var tags ollamaTagsResp
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil || len(tags.Models) == 0 {
		return LocalLLMStatus{Available: false, Endpoint: ep, Provider: "built-in"}
	}
	model := preferredModel
	if model == "" {
		model = tags.Models[0].Name
	}
	return LocalLLMStatus{
		Available: true,
		Endpoint:  ep,
		Model:     model,
		Provider:  "ollama",
	}
}

func AskLocalLLM(endpoint, model, userText, lang string, screenInfo string, customInstructions ...string) (string, bool) {
	st := DetectLocalLLM(endpoint, model)
	if !st.Available {
		return "", false
	}
	langInstr := "Respond concisely in clear English."
	if lang == "bn" {
		langInstr = "Respond concisely in natural Bangla (বাংলা)."
	}
	sysPrompt := "You are Orbital Agent, a calm, concise laptop-control assistant. Manual tasks: visually move cursor, scroll, click and search in the GUI the easy way, verify with a fresh screenshot; no shell, no shortcut/listing bypass running locally with no API key. " +
		langInstr + " Keep replies under 3 sentences unless asked for detail. Laptop state: " + screenInfo
	if len(customInstructions) > 0 && customInstructions[0] != "" {
		sysPrompt += " User's custom instructions: " + customInstructions[0]
	}

	payload := map[string]any{
		"model":  st.Model,
		"stream": false,
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userText},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, st.Endpoint+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", false
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", false
	}
	txt := strings.TrimSpace(out.Message.Content)
	if txt == "" {
		return "", false
	}
	return txt, true
}
