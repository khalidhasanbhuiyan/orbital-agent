package main

import "net/http"

// AI Connect + Brain Update endpoints. Secrets are write-only here:
// requests may carry a key, responses never echo one back.

func (a *app) aiRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/ai/providers", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "providers": a.ai.Statuses()})
	})
	mux.HandleFunc("/api/ai/credits", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		writeJSON(w, map[string]any{"ok": true, "credit": a.ai.Credits(r.Context(), req.Provider)})
	})
	mux.HandleFunc("/api/ai/save", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Provider     string `json:"provider"`
			BaseURL      string `json:"baseUrl"`
			Model        string `json:"model"`
			APIKey       string `json:"apiKey"`
			ClientID     string `json:"clientId"`
			ClientSecret string `json:"clientSecret"`
			ProjectID    string `json:"projectId"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.ai.Save(req.Provider, req.BaseURL, req.Model, req.APIKey, req.ClientID, req.ClientSecret, req.ProjectID); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "providers": a.ai.Statuses()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "providers": a.ai.Statuses(),
			"message":   "Saved. The key is stored safely and never shown.",
			"messageBn": "সেভ হয়েছে। কী নিরাপদে রাখা আছে, দেখানো হবে না।"})
	})
	mux.HandleFunc("/api/ai/test", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		ok, msg := a.ai.TestConnection(req.Provider)
		writeJSON(w, map[string]any{"ok": ok, "message": msg, "providers": a.ai.Statuses()})
	})
	mux.HandleFunc("/api/ai/active", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		// Same validation as /api/brain/select (v7.0 B4).
		if err := a.selectBrain(req.Provider); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(),
				"brainSelector": a.brainSelector(), "providers": a.ai.Statuses()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "brainSelector": a.brainSelector(),
			"providers": a.ai.Statuses()})
	})
	mux.HandleFunc("/api/ai/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.ai.Disconnect(req.Provider); err != nil {
			writeJSON(w, map[string]any{"ok": false, "providers": a.ai.Statuses(),
				"message":   "Disconnect failed. The saved key may still be there — try again.",
				"messageBn": "বিচ্ছিন্ন করা যায়নি। সংরক্ষিত কী থাকতে পারে — আবার চেষ্টা করুন।"})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "providers": a.ai.Statuses(),
			"message":   "Disconnected. The saved key was removed.",
			"messageBn": "বিচ্ছিন্ন হয়েছে, সংরক্ষিত কী মুছে গেছে।"})
	})
	mux.HandleFunc("/api/ai/hf-token-page", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.ai.OpenHFTokenPage()
		writeJSON(w, map[string]any{"ok": true, "providers": a.ai.Statuses(),
			"message":   "Token page opened. Create a Read/Inference token, copy it, paste it in Orbital, then press Test.",
			"messageBn": "টোকেনের পেজ খুলেছে। Read/Inference টোকেন বানিয়ে কপি করে Orbital-এ পেস্ট করুন, তারপর Test চাপুন।"})
	})
	mux.HandleFunc("/api/ai/oauth/start", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.ai.StartOAuth(req.Provider); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "providers": a.ai.Statuses()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "providers": a.ai.Statuses(),
			"message":   "Log in in your browser, then come back here.",
			"messageBn": "ব্রাউজারে লগইন করুন, তারপর এখানে ফিরে আসুন।"})
	})
	mux.HandleFunc("/api/ai/oauth/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.ai.CancelOAuth(req.Provider)
		writeJSON(w, map[string]any{"ok": true, "providers": a.ai.Statuses()})
	})
}

func (a *app) brainRoutes(mux *http.ServeMux) {
	// v5.8 manual brain selector: Orbital / Muse AI / connected AI.
	mux.HandleFunc("/api/brain/selector", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "brainSelector": a.brainSelector(),
			"providers": a.ai.Statuses()})
	})
	mux.HandleFunc("/api/brain/select", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Brain string `json:"brain"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.selectBrain(req.Brain); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(),
				"brainSelector": a.brainSelector(), "providers": a.ai.Statuses()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "brainSelector": a.brainSelector(),
			"providers": a.ai.Statuses()})
	})
	// v5.5: direct Brain Update only. No manual brain add, file
	// picker, select or remove entry points — the built-in brain
	// updates straight from the main account brain repo.
	mux.HandleFunc("/api/brains", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "brainUpdate": a.brains.LocalBrainStatus()})
	})
	// One click: check -> download -> verify -> auto-install -> confirm.
	mux.HandleFunc("/api/brains/update", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		st, err := a.brains.UpdateBrain()
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "brainUpdate": st})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "brainUpdate": st})
	})
	mux.HandleFunc("/api/brains/update/check", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		writeJSON(w, map[string]any{"ok": true, "brainUpdate": a.brains.CheckBrainUpdate()})
	})
	mux.HandleFunc("/api/brains/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		st, err := a.brains.ApplyBrainUpdate()
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "brainUpdate": st})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "brainUpdate": st})
	})
	mux.HandleFunc("/api/brains/update/rollback", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		st, err := a.brains.RollbackBrain()
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "brainUpdate": st})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "brainUpdate": st})
	})
	mux.HandleFunc("/api/brains/update/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "brainUpdate": a.brains.LocalBrainStatus()})
	})
}
