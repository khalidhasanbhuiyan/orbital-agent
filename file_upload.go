package main

import (
	"fmt"
	"net/http"
	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
	"orbital-agent/internal/uploads"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func (a *app) uploadStore() *uploads.Store {
	return uploads.New(filepath.Join(a.store.Dir(), "uploads"))
}
func (a *app) attached(ids []string) []uploads.Meta {
	var out []uploads.Meta
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if m, ok := a.uploadStore().Get(id); ok {
			out = append(out, m)
		}
		if len(out) >= uploads.MaxFiles {
			break
		}
	}
	return out
}
func (a *app) registerFileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/files", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, map[string]any{"ok": true, "files": a.uploadStore().List()})
			return
		}
		if !postOnly(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, uploads.MaxFileBytes*uploads.MaxFiles+(10<<20))
		mr, e := r.MultipartReader()
		if e != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "multipart required"})
			return
		}
		var saved []uploads.Meta
		for {
			part, e := mr.NextPart()
			if e != nil {
				break
			}
			if part.FormName() != "files" || part.FileName() == "" {
				continue
			}
			if len(saved) >= uploads.MaxFiles {
				break
			}
			m, e := a.uploadStore().Save(part.FileName(), part)
			part.Close()
			if e != nil {
				writeJSON(w, map[string]any{"ok": false, "error": e.Error(), "files": saved})
				return
			}
			saved = append(saved, m)
		}
		writeJSON(w, map[string]any{"ok": true, "files": saved})
	})
	mux.HandleFunc("/api/files/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/files/")
		parts := strings.Split(rest, "/")
		if len(parts) == 0 {
			http.NotFound(w, r)
			return
		}
		m, ok := a.uploadStore().Get(parts[0])
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			if !a.uploadStore().Delete(m.ID) {
				http.Error(w, "delete failed", 500)
				return
			}
			writeJSON(w, map[string]any{"ok": true})
			return
		}
		if len(parts) > 1 && parts[1] == "download" {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", "attachment; filename=\""+strings.ReplaceAll(m.Name, "\"", "_")+"\"")
			http.ServeFile(w, r, m.Path)
			return
		}
		if len(parts) > 1 && parts[1] == "preview" {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
			if (m.Kind == "image" && m.Size <= (25<<20)) ||
				((m.Kind == "video" || m.Kind == "audio") && m.Size <= (500<<20)) {
				w.Header().Set("Content-Type", m.Type)
				http.ServeFile(w, r, m.Path)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "%s\n%d bytes\n%s\nSHA-256 %s\n", m.Name, m.Size, m.Type, m.SHA256)
			if len(m.Archive) > 0 {
				fmt.Fprintln(w, "\nArchive contents:")
				for _, n := range m.Archive {
					fmt.Fprintln(w, "- "+n)
				}
			}
			if m.Preview != "" {
				fmt.Fprintln(w, "\n"+m.Preview)
			}
			return
		}
		writeJSON(w, map[string]any{"ok": true, "file": m})
	})
}

var (
	fileDeleteRe = regexp.MustCompile(`(?i)\b(delete|remove|erase|trash)\b|মুছে|ডিলিট`)
	fileOpenRe   = regexp.MustCompile(`(?i)\b(open|launch|run|execute)\b|খোল|খুল|kholo`)
	// Polite explicit request: "can/could/will you (please) delete/open…"
	filePoliteRe = regexp.MustCompile(`(?i)^(can|could|will|would) you (please )?(delete|remove|erase|open|launch|run)\b`)
)

// fileQuestionBlocked: a question about deleting/opening ("should I
// delete this?", "what happens if I open it?", "how do I delete
// it?") never acts. A polite explicit request ("can you delete
// this?") is a command and proceeds — through approval.
func fileQuestionBlocked(text string) bool {
	if filePoliteRe.MatchString(strings.TrimSpace(text)) {
		return false
	}
	return brain.IsQuestionForm(text)
}

// fileOpenTier classifies opening an attached file by name/kind
// (the stored path is always a path, which would always be
// Tier 3): program/script/unknown extensions default-deny to
// Tier 3 via security.Classify; documents/media/archives are
// Tier 2 (Safe-Mode approval).
func fileOpenTier(m uploads.Meta) int {
	if m.Kind == "program" {
		return 3
	}
	tier, _ := security.Classify("open", m.Name)
	if tier < 2 {
		tier = 2
	}
	return tier
}

// Local Orbital brain file handling: exactly the requested file action.
// Delete always needs approval; open passes the same dispatch gate
// as every surface (Ask-every-time/DualCheck/Safe Mode, program
// files Tier 3). Guide/read-only/stop block both; questions and
// negations never act. Approvals are server-bound closures that
// re-check modes and file existence at execution.
func (a *app) fileBrainReply(text string, ms []uploads.Meta, cfg config.Config) (brain.Response, bool) {
	if len(ms) == 0 {
		return brain.Response{}, false
	}
	low := strings.ToLower(text)
	lang := brain.DetectLanguage(text, cfg.Language)
	now := time.Now().Format(time.RFC3339)
	reply := func(s string) brain.Response {
		return brain.Response{Reply: s, SpeakText: s, Language: lang, Engine: "orbital-files", Timestamp: now}
	}
	neg := brain.NegatedActionCommand(text)
	names := []string{}
	for _, m := range ms {
		names = append(names, fmt.Sprintf("%s (%d bytes, %s)", m.Name, m.Size, m.Type))
	}
	wantDelete := fileDeleteRe.MatchString(text)
	wantOpen := !wantDelete && fileOpenRe.MatchString(text)
	if wantDelete || wantOpen {
		verb := "open"
		if wantDelete {
			verb = "delete"
		}
		if neg {
			return reply("I did not " + verb + " the attached file."), true
		}
		if fileQuestionBlocked(text) {
			return reply("That sounds like a question, so I did not " + verb + " anything. Attached: " +
				strings.Join(names, ", ") + ". Say \"delete the attached file\" or \"open the attached file\" if you want me to do it (with your approval)."), true
		}
		if system.IsStopped() {
			return reply("Stopped. Press Resume to continue. I did not " + verb + " the attached file."), true
		}
		if cfg.GuideMode || cfg.ControlMode == "readonly" {
			mode := "Guide"
			if cfg.ControlMode == "readonly" && !cfg.GuideMode {
				mode = "Read-only"
			}
			return reply(mode + " mode: showing only, I did not " + verb + " the attached file. Switch to Do mode first."), true
		}
		policy := fastPolicy(cfg)
		if wantDelete {
			// Destructive: always approval, every mode/policy.
			return a.directApproval(cfg, "delete_file", strings.Join(names, ", "),
				"Delete attached file(s): "+strings.Join(names, ", "), 3, nil,
				func(fresh config.Config) brain.Response {
					var deleted, failed []string
					for _, m := range ms {
						if _, ok := a.uploadStore().Get(m.ID); !ok {
							failed = append(failed, m.Name+" (already gone)")
							continue
						}
						if a.uploadStore().Delete(m.ID) {
							deleted = append(deleted, m.Name)
						} else {
							failed = append(failed, m.Name)
						}
					}
					msg := "Deleted attached file(s): " + strings.Join(deleted, ", ")
					if len(failed) > 0 {
						msg += ". Could not delete: " + strings.Join(failed, ", ")
					}
					return reply(msg)
				}), true
		}
		// Open: gate per file; the strictest file decides.
		tier := 0
		for _, m := range ms {
			if t := fileOpenTier(m); t > tier {
				tier = t
			}
		}
		needs := policy.NeedsApproval("open", ms[0].Name, tier, tier >= 3, false)
		openAll := func(fresh config.Config) brain.Response {
			for _, m := range ms {
				cur, ok := a.uploadStore().Get(m.ID)
				if !ok {
					return reply("Attached file " + m.Name + " is no longer available.")
				}
				res := system.OpenTarget(cur.Path)
				if !res.OK {
					return reply("Could not open " + m.Name + ": " + res.Message)
				}
			}
			return reply("Opened " + strings.Join(names, ", "))
		}
		if needs {
			return a.directApproval(cfg, "open", strings.Join(names, ", "),
				"Open attached file(s): "+strings.Join(names, ", "), tier, nil, openAll), true
		}
		return openAll(cfg), true
	}
	switch {
	case strings.Contains(low, "archive") || strings.Contains(low, "zip") || strings.Contains(low, "inside") || strings.Contains(low, "ভিতরে"):
		var b strings.Builder
		for _, m := range ms {
			b.WriteString(m.Name + ":\n")
			if len(m.Archive) == 0 {
				b.WriteString("No archive listing available.\n")
			} else {
				for _, n := range m.Archive {
					b.WriteString("- " + n + "\n")
				}
			}
		}
		return reply(strings.TrimSpace(b.String())), true
	case strings.Contains(low, "summar") || strings.Contains(low, "summary") || strings.Contains(low, "read") || strings.Contains(low, "explain") || strings.Contains(low, "what") || strings.Contains(low, "পড়") || strings.Contains(low, "বলো"):
		var b strings.Builder
		for _, m := range ms {
			fmt.Fprintf(&b, "%s — %d bytes, %s, SHA-256 %s.\n", m.Name, m.Size, m.Type, m.SHA256)
			if m.Preview != "" {
				p := m.Preview
				if len(p) > 2000 {
					p = system.TruncateUTF8(p, 2000) + "…"
				}
				b.WriteString(p + "\n")
			} else if len(m.Archive) > 0 {
				b.WriteString("Archive contains: " + strings.Join(m.Archive, ", ") + "\n")
			} else {
				b.WriteString("Binary/non-text file: metadata shown; select Muse/Local LLM/OpenRouter for deeper content work, or ask me to open it.\n")
			}
		}
		return reply(strings.TrimSpace(b.String())), true
	default:
		return reply("Attached: " + strings.Join(names, ", ") + ". Tell me exactly what to do with it — read, summarize, open, list archive, or delete."), true
	}
}

func attachmentContext(ms []uploads.Meta) string { return uploads.Context(ms) }

var _ = os.Getenv
