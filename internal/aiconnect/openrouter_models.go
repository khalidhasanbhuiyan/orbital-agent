package aiconnect

// v7.9 OpenRouter model catalog. Verified against the public
// OpenRouter models API on 2026-12-25: every Free entry below was
// listed with zero prompt/completion pricing. Venice Uncensored and
// Cydonia were NOT free at verification time (low-cost paid), so they
// are labelled uncensored without a free badge — never claim free
// when the provider charges. Music-only (Lyria) and tool-call-only
// free listings are excluded: they cannot chat/plan in Orbital.

type ModelInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"` // friendly name; raw ID is never the label
	Context     int    `json:"context,omitempty"`
	Free        bool   `json:"free,omitempty"`
	Note        string `json:"note,omitempty"`  // uncensored|router|paid
	Speed       string `json:"speed,omitempty"` // fastest|fast|balanced|deep (tier, not a promise)
	Cost        string `json:"cost,omitempty"`  // truthful free/paid cost note where known
	Vision      bool   `json:"vision,omitempty"`
	Bangla      bool   `json:"bangla,omitempty"` // understands Bangla/Banglish well
	Recommended bool   `json:"recommended,omitempty"`
	Unavailable string `json:"unavailable,omitempty"` // greyed with this reason
	VerifiedAt  string `json:"verifiedAt,omitempty"`  // model-list last-verified date
}

var OpenRouterCatalog = []ModelInfo{
	{ID: "openrouter/free", Name: "Free Models Router (auto free)", Context: 200000, Free: true, Note: "router"},
	{ID: "google/gemma-4-31b-it:free", Name: "Gemma 4 31B", Context: 262144, Free: true},
	{ID: "google/gemma-4-26b-a4b-it:free", Name: "Gemma 4 26B A4B", Context: 262144, Free: true},
	{ID: "z-ai/glm-5.3:free", Name: "GLM 5.3", Context: 1048576, Free: true},
	{ID: "~z-ai/glm-latest:free", Name: "GLM Latest", Context: 1048576, Free: true},
	{ID: "nvidia/nemotron-3-ultra-550b-a55b:free", Name: "Nemotron 3 Ultra", Context: 1000000, Free: true},
	{ID: "nvidia/nemotron-3.5-super-vl:free", Name: "Nemotron 3.5 Super VL (vision)", Context: 1000000, Free: true},
	{ID: "nvidia/nemotron-3.5-lightning:free", Name: "Nemotron 3.5 Lightning (fast)", Context: 1000000, Free: true},
	{ID: "nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free", Name: "Nemotron 3 Nano Omni", Context: 256000, Free: true},
	{ID: "prime-intellect/intellect-4:free", Name: "INTELLECT-4", Context: 1048576, Free: true},
	{ID: "particle-ai/particle-1:free", Name: "Particle-1", Context: 1048576, Free: true},
	{ID: "~recursive/flint-latest:free", Name: "Flint Latest", Context: 262144, Free: true},
	{ID: "recursive/flint-v1.1:free", Name: "Flint 1.1", Context: 262144, Free: true},
	{ID: "liquid/lfm-3-1.7b:free", Name: "LFM3 1.7B (small/fast)", Context: 262144, Free: true},
	{ID: "cognitivecomputations/dolphin-mistral-24b-venice-edition", Name: "Venice Uncensored (Dolphin 24B)", Context: 128000, Note: "uncensored"},
	{ID: "thedrummer/cydonia-24b-v4.1", Name: "Cydonia 24B v4.1", Context: 131072, Note: "uncensored"},
	{ID: "openrouter/auto", Name: "Auto (paid, best available)", Note: "paid"},
	{ID: "anthropic/claude-sonnet-4.5", Name: "Claude Sonnet 4.5", Note: "paid"},
	{ID: "openai/gpt-4o-mini", Name: "GPT-4o mini", Note: "paid"},
	{ID: "openai/gpt-4o", Name: "GPT-4o", Note: "paid"},
	{ID: "google/gemini-3.8-flash", Name: "Gemini 3.8 Flash", Note: "paid"},
	{ID: "meta-llama/llama-3.3-70b-instruct", Name: "Llama 3.3 70B", Context: 131072, Note: "paid"},
	{ID: "deepseek/deepseek-r1", Name: "DeepSeek R1", Note: "paid"},
	{ID: "x-ai/grok-4", Name: "Grok 4", Note: "paid"},
	{ID: "mistralai/mistral-large", Name: "Mistral Large", Note: "paid"},
}

func openRouterModelIDs() []string {
	ids := make([]string, len(OpenRouterCatalog))
	for i, m := range OpenRouterCatalog {
		ids[i] = m.ID
	}
	return ids
}

func isFreeOpenRouterModel(id string) bool {
	for _, m := range OpenRouterCatalog {
		if m.ID == id {
			return m.Free
		}
	}
	return false
}

// openRouterFallbacks: free selection falls back to other free models
// (rate-limit resilience, still $0). Paid/uncensored/custom selections
// get NO silent fallback — switching an uncensored pick to a restricted
// free model, or a paid pick to anything, would break exact obedience.
func openRouterFallbacks(model string) []string {
	if !isFreeOpenRouterModel(model) {
		return nil
	}
	out := []string{model}
	for _, id := range []string{"openrouter/free", "google/gemma-4-31b-it:free",
		"z-ai/glm-5.3:free", "nvidia/nemotron-3.5-lightning:free",
		"liquid/lfm-3-1.7b:free"} {
		if id != model {
			out = append(out, id)
		}
	}
	return out
}

// Catalog metadata enrichment (v7.21): every OpenRouter entry gets
// the list's last-verified date and a truthful free/paid cost note;
// the free router is the recommended default. Speed tiers are only
// claimed where the model name itself states it (fast/lightning).
func init() {
	for i := range OpenRouterCatalog {
		m := &OpenRouterCatalog[i]
		m.VerifiedAt = "2026-12-25"
		if m.Free {
			m.Cost = "free (rate-limited)"
		} else if m.Cost == "" {
			m.Cost = "paid"
		}
		if m.ID == "openrouter/free" {
			m.Recommended = true
			m.Speed = "balanced"
		}
		low := m.Name
		if containsFold(low, "lightning") || containsFold(low, "fast") || containsFold(low, "small") {
			m.Speed = "fast"
		}
		if containsFold(low, "vision") {
			m.Vision = true
		}
	}
}

func containsFold(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			ok := true
			for j := 0; j < len(sub); j++ {
				a, b := s[i+j], sub[j]
				if 'A' <= a && a <= 'Z' {
					a += 'a' - 'A'
				}
				if a != b {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
		}
		return false
	})()
}
