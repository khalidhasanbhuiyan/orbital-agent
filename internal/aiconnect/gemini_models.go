package aiconnect

import "strings"

// Gemini model catalog (v7.21). IDs verified 2026-12-25 against the
// current Gemini lineup (Google AI Studio models page as reported
// Dec 19-24, 2026): Helium is the current fast default, Carbon the
// strongest, Neon balanced, Hydrogen the previous fast model, 3.8
// Flash stable, 3.5 Flash-Lite cheapest. Friendly names only in the
// normal UI; raw IDs stay in the picker value, never as the label.
const GeminiCatalogVerified = "2026-12-25"

var GeminiCatalog = []ModelInfo{
	{ID: "gemini-helium", Name: "Gemini Helium — fast (recommended)", Context: 1048576,
		Note: "paid", Speed: "fast", Cost: "$1.50 / $7.50 per 1M tokens, free tier available",
		Vision: true, Bangla: true, Recommended: true, VerifiedAt: GeminiCatalogVerified},
	{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon — strongest", Context: 1048576,
		Note: "paid", Speed: "deep", Cost: "$4.00 / $20.00 per 1M tokens",
		Vision: true, Bangla: true, VerifiedAt: GeminiCatalogVerified},
	{ID: "gemini-4-neon", Name: "Gemini 4 Neon — balanced", Context: 1048576,
		Note: "paid", Speed: "balanced", Cost: "$3.00 / $15.00 per 1M tokens",
		Vision: true, Bangla: true, VerifiedAt: GeminiCatalogVerified},
	{ID: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen — fast", Context: 1048576,
		Note: "paid", Speed: "fast", Cost: "$1.50 / $7.50 per 1M tokens, free tier available",
		Vision: true, Bangla: true, VerifiedAt: GeminiCatalogVerified},
	{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash — stable", Context: 1048576,
		Note: "paid", Speed: "fast", Cost: "$0.75 / $3.75 per 1M tokens through Dec 2026, free tier available",
		Vision: true, Bangla: true, VerifiedAt: GeminiCatalogVerified},
	{ID: "gemini-3.5-flash-lite", Name: "Gemini 3.5 Flash-Lite — cheapest", Context: 1048576,
		Note: "paid", Speed: "fastest", Cost: "$0.30 / $2.50 per 1M tokens, free tier available",
		Vision: true, Bangla: true, VerifiedAt: GeminiCatalogVerified},
	// Previous flagship preview: listed greyed, not selectable, until
	// its exact API ID is verified — never guess an ID.
	{ID: "", Name: "Gemini 3.1 Pro (preview)", Note: "paid", Speed: "deep",
		Vision: true, Bangla: true, Unavailable: "preview — exact API ID not verified yet",
		VerifiedAt: GeminiCatalogVerified},
}

func geminiModelIDs() []string {
	var ids []string
	for _, m := range GeminiCatalog {
		if m.ID != "" && m.Unavailable == "" {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// MigrateGeminiModel maps a saved legacy Gemini model ID to its
// current replacement so an old saved choice never dead-ends:
// Argon routed to Carbon (Dec 15, 2026), 3.7 Flash to 3.8 Flash,
// 2.5 Pro to 3.8 Flash, 2.5 Flash to 3.5 Flash-Lite, and the old
// 2.0/1.5/3-Flash defaults to the current fast default (Helium).
func MigrateGeminiModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case m == "":
		return "gemini-helium"
	case m == "gemini-4-argon":
		return "gemini-4-carbon"
	case m == "gemini-3.7-flash" || m == "gemini-2.5-pro":
		return "gemini-3.8-flash"
	case m == "gemini-2.5-flash" || m == "gemini-2.5-flash-lite":
		return "gemini-3.5-flash-lite"
	case strings.HasPrefix(m, "gemini-2.0") || strings.HasPrefix(m, "gemini-1.5") ||
		m == "gemini-3-flash" || strings.HasPrefix(m, "gemini-3-pro"):
		return "gemini-helium"
	default:
		return model
	}
}
