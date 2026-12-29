package main

import (
	"strings"

	"orbital-agent/internal/config"
	"time"

	"orbital-agent/internal/brain"
)

// v5.8 manual brain selector: the user chooses which brain answers
// chat/voice — Orbital Brain (default, offline), Muse AI (bridge),
// or a connected other AI from AI Connect. Manual brain-file add
// stays removed (v5.5); this only selects among existing brains.

type brainOption struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"` // orbital|muse|provider
	Name       string `json:"name"`
	Model      string `json:"model,omitempty"`
	Connected  bool   `json:"connected"`
	Selectable bool   `json:"selectable"`
	Active     bool   `json:"active"`
	Status     string `json:"status"`   // waiting|connected|ready|not_connected
	StatusBN   string `json:"statusBn"` // Bangla status, UI picks by language
	Hint       string `json:"hint,omitempty"`
	HintBN     string `json:"hintBn,omitempty"`
}

// museProofCurrent: Muse made an authenticated MCP call under the
// current token generation. No idle expiry: a paired bridge stays
// connected while its transport is ready (connectStatus used this
// rule, the selector's extra 15-minute expiry made the dropdown
// drop to waiting/not-connected while Ready+museConnected held).
// Disconnect/rotate/stop clear the proof (clearMuseConnected).
func (a *app) museProofCurrent() bool {
	return a.museLastCall.Load() > 0 &&
		a.museConnectedGen.Load() == a.tokenGen.Load()
}

// museBridgeState: ready tunnel OR ready WSS relay (v7.0 B1 —
// relay-only pairing previously showed false not_connected) + the
// connected proof means Muse is actually connected; ready alone
// is waiting.
func (a *app) museBridgeState() (state string, connected bool) {
	tunnelState, relayState := a.bridgeStates()
	if tunnelState == "ready" || relayState == "ready" {
		if a.museProofCurrent() {
			return "connected", true
		}
		return "waiting", false
	}
	if tunnelState == "connecting" || relayState == "connecting" {
		return "connecting", false
	}
	if tunnelState != "stopped" && tunnelState != "" {
		return tunnelState, false
	}
	return relayState, false
}

func (a *app) brainSelector() map[string]any {
	selection := "orbital"
	if a.ai != nil {
		selection = a.ai.Selection()
	}
	museState, museConnected := a.museBridgeState()
	options := []brainOption{}
	if a.ai != nil {
		for _, p := range a.ai.Statuses() {
			if p.ID == "mcp" {
				continue // generic MCP is the same bridge as Muse
			}
			opt := brainOption{
				ID: p.ID, Name: p.Name, Model: p.Model,
				Connected: p.Connected, Active: selection == p.ID,
			}
			switch p.ID {
			case "orbital":
				opt.Kind = "orbital"
				opt.Name = "Orbital Brain"
				opt.Connected = true
				opt.Selectable = true
				opt.Status, opt.StatusBN = "ready", "প্রস্তুত"
				opt.Hint = "Built-in offline brain. Always available."
				opt.HintBN = "ভেতরের অফলাইন ব্রেন। সবসময় আছে।"
			case "muse":
				opt.Kind = "muse"
				opt.Name = "Muse AI"
				opt.Connected = museConnected
				opt.Selectable = true // selectable; prompt shows if not connected
				switch museState {
				case "connected":
					opt.Status, opt.StatusBN = "connected", "সংযুক্ত"
					opt.Hint = "Muse is connected through the bridge."
					opt.HintBN = "Muse ব্রিজ দিয়ে সংযুক্ত আছে।"
				case "waiting":
					if a.store != nil && a.store.Get().MusePaired {
						// v7.25 permanent pairing: bridge ready, Muse
						// reconnects by itself — never "not connected".
						opt.Status, opt.StatusBN = "ready", "প্রস্তুত"
						opt.Hint = "Paired. Muse reconnects automatically."
						opt.HintBN = "যুক্ত আছে। Muse নিজে নিজে আবার যুক্ত হবে।"
					} else {
						opt.Status, opt.StatusBN = "waiting", "অপেক্ষা করছে"
						opt.Hint = "Bridge is ready. Paste the connect details to Muse once."
						opt.HintBN = "ব্রিজ প্রস্তুত। কানেক্ট তথ্য একবার Muse-এ পেস্ট করুন।"
					}
				case "connecting":
					opt.Status, opt.StatusBN = "connecting", "যুক্ত হচ্ছে"
					opt.Hint = "Bridge is connecting…"
					opt.HintBN = "ব্রিজ যুক্ত হচ্ছে…"
				default:
					opt.Status, opt.StatusBN = "not_connected", "সংযুক্ত নয়"
					opt.Hint = "Press Connect Muse first, then paste the details to Muse."
					opt.HintBN = "আগে Muse কানেক্ট চাপুন, তারপর তথ্য Muse-এ পেস্ট করুন।"
				}
			default:
				opt.Kind = "provider"
				// v7.23.3: a saved credential makes the option
				// selectable — selecting it attempts a real test
				// first and only sticks if the test passes.
				opt.Selectable = p.Connected || p.KeySaved || p.ID == "ollama"
				if p.Connected {
					opt.Status, opt.StatusBN = "connected", "সংযুক্ত"
				} else if opt.Selectable {
					opt.Status, opt.StatusBN = "not_connected", "সংযুক্ত নয়"
					opt.Hint = "Select it to test the saved login."
					opt.HintBN = "সিলেক্ট করলে সেভ করা লগইন পরীক্ষা হবে।"
				} else {
					opt.Status, opt.StatusBN = "not_connected", "সংযুক্ত নয়"
					opt.Hint = "Connect it in Brain first."
					opt.HintBN = "আগে ব্রেনে সংযোগ করুন।"
				}
			}
			options = append(options, opt)
		}
	}
	// v7.6 Local LLM option (GGUF inside Orbital). v7.7: discovery
	// auto-detects/auto-selects a model already on this PC (after
	// reinstall: no re-download); "ready" only when the selected
	// file actually exists and is a valid GGUF. Weights load on
	// first chat, or preload here only when Local LLM is the
	// selected brain (idle RAM stays free otherwise).
	{
		mgr := a.llmManager()
		mgr.EnsureDiscovered()
		selFile := mgr.SelectedFile()
		usable := mgr.UsableSelectedFile()
		opt := brainOption{ID: "llm", Kind: "llm", Name: "Local LLM",
			Model: selFile, Connected: usable != "", Selectable: true,
			Active: selection == "llm"}
		switch {
		case usable != "":
			opt.Model = usable
			opt.Status, opt.StatusBN = "ready", "প্রস্তুত"
			opt.Hint = "Runs on this laptop, offline."
			opt.HintBN = "এই ল্যাপটপেই চলে, অফলাইন।"
			if selection == "llm" {
				mgr.Preload() // auto-load after install/startup
			}
		case mgr.RestoringFile() != "":
			opt.Model = mgr.RestoringFile()
			opt.Status, opt.StatusBN = "waiting", "ফিরিয়ে আনা হচ্ছে"
			opt.Hint = "Restoring your downloaded model from this PC — no download needed."
			opt.HintBN = "আপনার ডাউনলোড করা মডেল এই পিসি থেকেই ফিরিয়ে আনা হচ্ছে — আবার ডাউনলোড লাগবে না।"
		case selFile != "":
			opt.Status, opt.StatusBN = "not_connected", "মডেল ফাইল নষ্ট"
			opt.Hint = "The selected model file is damaged or incomplete. Download it again in Settings → Local LLM."
			opt.HintBN = "সিলেক্ট করা মডেল ফাইলটা নষ্ট বা অসম্পূর্ণ। Settings → Local LLM থেকে আবার ডাউনলোড করুন।"
		case len(mgr.PartialDownloads()) > 0:
			opt.Status, opt.StatusBN = "not_connected", "মডেল নেই"
			opt.Hint = "A model download was interrupted. Tap Download in Settings → Local LLM to resume it."
			opt.HintBN = "একটা মডেল ডাউনলোড মাঝপথে থেমেছে। Settings → Local LLM-এ Download চাপলে সেখান থেকেই চলবে।"
		default:
			opt.Status, opt.StatusBN = "not_connected", "মডেল নেই"
			opt.Hint = "Download a model in Settings → Local LLM."
			opt.HintBN = "Settings → Local LLM থেকে মডেল ডাউনলোড করুন।"
		}
		// Insert after Orbital Brain for a stable, easy order.
		idx := 1
		if len(options) < 1 {
			idx = len(options)
		}
		options = append(options, brainOption{})
		copy(options[idx+1:], options[idx:])
		options[idx] = opt
	}
	for _, cli := range []struct{ id, name string }{{"codex-cli", "ChatGPT (Codex)"}, {"claude-cli", "Claude Code"}} {
		opt := brainOption{ID: cli.id, Kind: "cli", Name: cli.name, Active: selection == cli.id}
		if cliBrainAvailable(cli.id) {
			opt.Connected, opt.Selectable = true, true
			opt.Status, opt.StatusBN = "ready", "প্রস্তুত"
			opt.Hint = "Uses your subscription CLI sign-in. Plans only; Orbital acts with approvals."
			opt.HintBN = "আপনার সাবস্ক্রিপশন CLI সাইন-ইন ব্যবহার করে। শুধু প্ল্যান করে; অনুমতি নিয়ে Orbital কাজ করে।"
		} else {
			opt.Status, opt.StatusBN = "not_connected", "ইনস্টল নেই"
			opt.Hint = "Install the CLI and sign in, then it appears here."
			opt.HintBN = "CLI ইনস্টল করে সাইন ইন করুন, তারপর এখানে আসবে।"
		}
		options = append(options, opt)
	}
	return map[string]any{
		"selection": selection,
		"options":   options,
		"muse": map[string]any{
			"state": museState, "connected": museConnected,
			"queued": a.museQueueLen(),
		},
	}
}

// selectBrain validates + persists a manual brain choice. Single
// validation rule in aiconnect.SetActive, shared with
// /api/ai/active (v7.0 B4). A real switch cancels ALL in-flight
// work of the old brain — chat contexts, provider request, local
// LLM generation, CLI child processes — and bumps the approvals
// epoch, so the old brain can never execute in parallel or after
// the fact. Re-selecting the same brain cancels nothing.
func (a *app) selectBrain(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	old := ""
	if a.ai != nil {
		old = a.ai.Selection()
	} else if a.store != nil {
		old = a.store.Get().BrainSelection
	}
	if id == "codex-cli" || id == "claude-cli" {
		if !cliBrainAvailable(id) {
			return errBrainNotConnected
		}
		if id != old {
			a.brainEpoch.Add(1)
			a.cancelInFlightWork()
		}
		_, err := a.store.Update(func(c *config.Config) {
			c.BrainSelection = id
			c.AIActiveProvider = id
		})
		return err
	}
	if a.ai == nil {
		return errBrainNotConnected
	}
	// Empty/unknown/generic-MCP ids must fail BEFORE cancelling the
	// current brain's work (they previously bumped the epoch and
	// killed in-flight work, then SetActive rejected them).
	if id != "orbital" && id != "muse" && id != "llm" {
		known := false
		for _, p := range a.ai.Statuses() {
			if p.ID == id && p.ChatCapable {
				known = true
			}
		}
		if !known {
			return errBrainNotConnected
		}
	}
	// Validate a provider switch before cancelling the old brain's
	// work: a failed switch must not kill a running task. SetActive
	// revalidates inside its update (TOCTOU-safe).
	if id != "" && id != "orbital" && id != "muse" && id != "llm" {
		connected, selectable := false, false
		for _, p := range a.ai.Statuses() {
			if p.ID == id {
				connected = p.Connected
				selectable = p.KeySaved || p.ID == "ollama"
			}
		}
		if !connected && selectable {
			// Saved login / local Ollama: selecting tests it first
			// (the selector hint promises this); only sticks on pass.
			if ok, _ := a.ai.TestConnection(id); ok {
				connected = true
			}
		}
		if !connected {
			return errBrainNotConnected
		}
	}
	if id != old {
		a.brainEpoch.Add(1)
		a.cancelInFlightWork() // CLI + LLM + provider + contexts + approvals epoch
	}
	return a.ai.SetActive(id)
}

var errBrainNotConnected = &brainSelectError{"that AI is not connected yet / সেই এআই এখনো সংযুক্ত নয়"}

type brainSelectError struct{ msg string }

func (e *brainSelectError) Error() string { return e.msg }

// museBrainReply queues a chat/voice command for Muse instead of
// running the local brain, with an honest waiting/connected status.
func (a *app) museBrainReply(text, uiLang string, voice bool) brain.Response {
	lang := brain.DetectLanguage(text, uiLang)
	state, connected := a.museBridgeState()
	queueText := text
	if brain.IsManualGUITask(text) {
		queueText = text + brain.ManualGUIInstruction
	}
	id, _, queuedOK := a.queueMuseCommand(queueText, voice)
	now := time.Now().Format(time.RFC3339)
	// v7.23: Reply is ONE short line; count/state/age detail lives
	// in the UI queue line, not a paragraph bubble per command.
	var msg string
	switch {
	case connected:
		if lang == "bn" {
			msg = "Muse ভাবছে…"
		} else {
			msg = "Muse is thinking…"
		}
	case state == "connecting":
		if lang == "bn" {
			msg = "Muse-এর জন্য রাখা হয়েছে, যুক্ত হচ্ছে…"
		} else {
			msg = "Queued for Muse, connecting…"
		}
	case state == "waiting":
		if lang == "bn" {
			msg = "Muse-এর অপেক্ষায় রাখা হয়েছে।"
		} else {
			msg = "Queued for Muse."
		}
	default:
		if lang == "bn" {
			msg = "Muse সংযুক্ত নয় — আগে কানেক্ট করুন।"
		} else {
			msg = "Muse is not connected — press Connect first."
		}
	}
	if !queuedOK {
		if lang == "bn" {
			msg = "Muse-এর অপেক্ষার তালিকা ভরে গেছে, তাই এটা রাখা যায়নি।"
		} else {
			msg = "The Muse waiting list is full, so this could not be queued."
		}
		id = ""
	}
	speak := msg
	if lang == "bn" {
		speak = "Muse-এর অপেক্ষা করছি।"
	} else {
		speak = "Waiting for Muse."
	}
	return brain.Response{
		Reply: msg, SpeakText: speak, Language: lang,
		Engine: "muse-bridge", Timestamp: now,
		PendingMuseID: id, MuseState: state,
	}
}
