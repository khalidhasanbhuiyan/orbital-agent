package system

// UIA-first targeting (v7.24): before falling back to vision coordinates,
// Orbital asks Windows UI Automation what clickable elements the foreground
// window actually exposes, matches the requested name against them, and
// clicks the element's real bounds. Number labels (set-of-marks) come from
// the same enumeration: Numbered assigns 1..N to clickable elements and the
// overlay draws a badge per number (ui.OverlayNumbers).
//
// This file is pure, build-tag-free logic (matching, numbering, JSON
// parsing, point recheck) so it is unit-testable on any OS. The platform
// enumeration lives in uia_windows.go (PowerShell + UIAutomationClient,
// fixed script, no user input) and uia_other.go (unsupported stub; Mac
// behaviour is unchanged — this is a new API, nothing existing calls it
// off Windows).

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrUIAUnsupported is returned by ForegroundElements off Windows.
var ErrUIAUnsupported = errors.New("system: UI Automation enumeration is only available on Windows")

const (
	// MaxUIElements caps one foreground enumeration (the Windows script
	// stops collecting at this many; ParseElementsJSON enforces it too).
	MaxUIElements = 200
	// MaxNumberedElements caps number labels at 20 (Arena audit:
	// more badges than this are unreadable and mis-clicked). It
	// matches the overlay cap (ui.MaxOverlayItems) and the fastcmd
	// parse cap (fastcmd.MaxNumber) so every numbered element can
	// actually be shown and spoken — a number the user cannot see
	// must not be clickable by voice either.
	MaxNumberedElements = 20

	uiaMaxNameRunes = 200
	uiaMaxCoord     = 20000 // multi-monitor origins can be negative; clamp absurd values
	uiaMaxJSONBytes = 1 << 20
)

// UIElement is one element from the foreground window's UIA tree, in
// absolute screen coordinates. Invoke reports whether the element exposes
// the UIA Invoke pattern (a real "press" action, not just a click point).
type UIElement struct {
	Name        string `json:"name"`
	ControlType string `json:"controlType"` // e.g. "Button", "Edit", "MenuItem"
	X           int    `json:"x"`
	Y           int    `json:"y"`
	W           int    `json:"w"`
	H           int    `json:"h"`
	Invoke      bool   `json:"invoke"`
}

// Center is the click point for the element.
func (e UIElement) Center() (x, y int) { return e.X + e.W/2, e.Y + e.H/2 }

// Contains reports whether (x, y) lies inside the element bounds
// (right/bottom edges exclusive, matching Win32 rect semantics).
func (e UIElement) Contains(x, y int) bool {
	return e.W > 0 && e.H > 0 && x >= e.X && x < e.X+e.W && y >= e.Y && y < e.Y+e.H
}

// Clickable reports whether the element's control type is one Orbital
// numbers and targets directly.
func (e UIElement) Clickable() bool { return IsClickableControlType(e.ControlType) }

var clickableControlTypes = map[string]bool{
	"button": true, "menuitem": true, "tabitem": true, "hyperlink": true,
	"checkbox": true, "radiobutton": true, "edit": true, "combobox": true,
	"listitem": true,
}

// IsClickableControlType reports whether a UIA control type (with or
// without the "ControlType." programmatic prefix, any case) is clickable.
func IsClickableControlType(controlType string) bool {
	return clickableControlTypes[strings.ToLower(cleanControlType(controlType))]
}

func cleanControlType(controlType string) string {
	ct := strings.TrimSpace(controlType)
	if i := strings.LastIndex(ct, "."); i >= 0 {
		ct = ct[i+1:]
	}
	return strings.TrimSpace(ct)
}

// NumberedElement pairs a 1-based label number with its element.
type NumberedElement struct {
	Num     int       `json:"num"`
	Element UIElement `json:"element"`
}

// Numbered assigns 1..N to the clickable elements, in enumeration order
// (UIA tree order, roughly reading order). Non-clickable types and
// degenerate (zero-size, e.g. offscreen) elements are skipped, exact
// duplicates (same name/type/bounds — UIA trees repeat these) collapse to
// one number, and the result is capped at MaxNumberedElements.
func Numbered(elements []UIElement) []NumberedElement {
	out := make([]NumberedElement, 0, min(len(elements), MaxNumberedElements))
	seen := make(map[UIElement]bool, len(elements))
	for _, e := range elements {
		if len(out) >= MaxNumberedElements {
			break
		}
		if !e.Clickable() || e.W <= 0 || e.H <= 0 {
			continue
		}
		if seen[e] {
			continue
		}
		// Crowded badges are dropped, never overlapped (Opensky
		// numbers design): a badge is ~32x24px centred on the
		// element's top-left corner, so an element whose corner
		// falls inside an already-kept badge would hide/be hidden
		// by it and invite a mis-click. First (reading-order)
		// element wins; the dropped one stays reachable by name.
		crowded := false
		for _, kept := range out {
			dx, dy := e.X-kept.Element.X, e.Y-kept.Element.Y
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			if dx < 34 && dy < 26 {
				crowded = true
				break
			}
		}
		if crowded {
			continue
		}
		seen[e] = true
		out = append(out, NumberedElement{Num: len(out) + 1, Element: e})
	}
	return out
}

// --- Name matching ---------------------------------------------------------

// normalizeUIName lowercases, drops accelerator markers ("&Save"),
// replaces punctuation with spaces and collapses whitespace, so matching
// is insensitive to case, decoration and spacing. Letters/digits of any
// script (Bangla included) are kept.
func normalizeUIName(s string) string {
	var b strings.Builder
	space := true // also trims leading space
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

var uiaQueryVerbs = map[string]bool{
	"click": true, "press": true, "tap": true, "select": true,
	"choose": true, "hit": true, "push": true,
}

var uiaTypeWords = map[string]bool{
	"button": true, "menu": true, "tab": true, "link": true,
	"checkbox": true, "radio": true, "box": true, "field": true,
	"item": true, "option": true, "icon": true,
}

// cleanUIQuery normalises a spoken/typed target ("click the Save button"
// -> "save") without ever emptying it: a lone "Open" or "Button" stays.
func cleanUIQuery(query string) string {
	tokens := strings.Fields(normalizeUIName(query))
	for len(tokens) > 1 && (uiaQueryVerbs[tokens[0]] || tokens[0] == "the") {
		tokens = tokens[1:]
	}
	for len(tokens) > 1 && uiaTypeWords[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

// nameVariants is the normalised element name plus, when it ends in a
// control-type word ("Save button" as an accessible name), the name
// without that word.
func nameVariants(name string) []string {
	n := normalizeUIName(name)
	if n == "" {
		return nil
	}
	variants := []string{n}
	if tokens := strings.Fields(n); len(tokens) > 1 && uiaTypeWords[tokens[len(tokens)-1]] {
		variants = append(variants, strings.Join(tokens[:len(tokens)-1], " "))
	}
	return variants
}

// levenshtein is the classic edit distance over runes (names are short;
// callers bound the lengths before calling).
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

// matchScore grades query against one normalised name variant, 0 = no
// usable match. Exact/prefix/contains dominate; token overlap and a
// small edit distance (voice-transcription typos) score lower.
func matchScore(query, name string) int {
	switch {
	case query == "" || name == "":
		return 0
	case query == name:
		return 100
	case strings.HasPrefix(name, query+" "):
		return 85
	case strings.HasPrefix(query, name+" "):
		return 80
	case strings.Contains(name, query):
		return 70
	}
	qTokens := strings.Fields(query)
	nTokens := make(map[string]bool)
	for _, t := range strings.Fields(name) {
		nTokens[t] = true
	}
	matched := 0
	for _, t := range qTokens {
		if nTokens[t] {
			matched++
		}
	}
	if matched == len(qTokens) && matched > 0 {
		return 65 // every query word present, different order/extras
	}
	// Typo tolerance on the space-free forms: "seve" -> "save".
	qc := strings.ReplaceAll(query, " ", "")
	nc := strings.ReplaceAll(name, " ", "")
	if len([]rune(qc)) >= 4 && len([]rune(nc)) <= 40 {
		d := levenshtein(qc, nc)
		if d == 1 || (d == 2 && len([]rune(qc)) >= 8) {
			return 55
		}
	}
	if matched > 0 && len(qTokens) > 1 {
		return 40 * matched / len(qTokens) // partial: below accept threshold alone
	}
	return 0
}

const uiaMatchThreshold = 50

// FindByName fuzzy-matches query against element names and returns the
// best element. Clickable elements get a small bonus and win ties over
// same-named labels/containers; smaller elements win remaining ties
// (the button, not the panel around it). ok=false when nothing matches
// well enough — the caller should fall back to vision, not guess.
func FindByName(elements []UIElement, query string) (best UIElement, ok bool) {
	q := cleanUIQuery(query)
	if q == "" {
		return UIElement{}, false
	}
	bestScore := 0
	for _, e := range elements {
		score := 0
		for _, variant := range nameVariants(e.Name) {
			score = max(score, matchScore(q, variant))
		}
		if score == 0 {
			continue
		}
		if e.Clickable() {
			score += 5
		}
		if e.Invoke {
			score += 2
		}
		if score > bestScore ||
			(score == bestScore && ok && e.W*e.H < best.W*best.H) {
			best, bestScore, ok = e, score, true
		}
	}
	if bestScore < uiaMatchThreshold {
		return UIElement{}, false
	}
	return best, true
}

// --- Close-up recheck ------------------------------------------------------

// RecheckPoint reports whether (x, y) still lies inside some clickable
// element of a fresh enumeration — the close-up check run right before
// clicking, so a UI that moved under the planned point is caught. It
// proves "something clickable is still there", not identity; use
// RecheckElement when the original target is known.
func RecheckPoint(elements []UIElement, x, y int) bool {
	for _, e := range elements {
		if e.Clickable() && e.Contains(x, y) {
			return true
		}
	}
	return false
}

// RecheckElement is the identity form of RecheckPoint: the fresh
// enumeration must still contain the same element. A named original
// requires the same normalised name AND the same control type AND
// bounds overlapping the original (Arena audit: name alone let a
// same-named control of another kind, or one that had moved across
// the window, satisfy the check). Unnamed originals match on
// clickable type plus overlapping bounds. The planned point (x, y)
// no longer has to lie inside the fresh bounds — an element that
// shifted a little is still itself; callers click the FRESH centre
// from RecheckElementFresh, never the stale point.
func RecheckElement(original UIElement, fresh []UIElement, x, y int) bool {
	_, ok := RecheckElementFresh(original, fresh)
	return ok
}

// RecheckElementFresh is RecheckElement returning the matched fresh
// element so the caller clicks its current centre. Among several
// matches (nested/duplicated UIA nodes) the one whose centre is
// closest to the original centre wins, ties broken by smaller area.
func RecheckElementFresh(original UIElement, fresh []UIElement) (UIElement, bool) {
	origName := normalizeUIName(original.Name)
	ocx, ocy := original.Center()
	var best UIElement
	bestDist, found := 0, false
	for _, e := range fresh {
		if !e.Clickable() || e.W <= 0 || e.H <= 0 {
			continue
		}
		if !strings.EqualFold(cleanControlType(e.ControlType), cleanControlType(original.ControlType)) {
			continue
		}
		if !rectsOverlap(original, e) {
			continue
		}
		if origName != "" && normalizeUIName(e.Name) != origName {
			continue
		}
		cx, cy := e.Center()
		dist := (cx-ocx)*(cx-ocx) + (cy-ocy)*(cy-ocy)
		if !found || dist < bestDist ||
			(dist == bestDist && e.W*e.H < best.W*best.H) {
			best, bestDist, found = e, dist, true
		}
	}
	return best, found
}

func rectsOverlap(a, b UIElement) bool {
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

// --- JSON parsing ----------------------------------------------------------

// rawUIElement tolerates PowerShell's doubles for rectangle coordinates
// (BoundingRectangle is float-based); values are rounded into UIElement.
type rawUIElement struct {
	Name        string  `json:"name"`
	ControlType string  `json:"controlType"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	W           float64 `json:"w"`
	H           float64 `json:"h"`
	Invoke      bool    `json:"invoke"`
}

func clampUIInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (r rawUIElement) element() (UIElement, bool) {
	w := int(math.Round(r.W))
	h := int(math.Round(r.H))
	if w <= 0 || h <= 0 || math.IsNaN(r.X) || math.IsNaN(r.Y) ||
		math.IsInf(r.X, 0) || math.IsInf(r.Y, 0) {
		return UIElement{}, false // degenerate/offscreen: not targetable
	}
	name := strings.TrimSpace(r.Name)
	if utf8.RuneCountInString(name) > uiaMaxNameRunes {
		name = string([]rune(name)[:uiaMaxNameRunes])
	}
	return UIElement{
		Name:        name,
		ControlType: cleanControlType(r.ControlType),
		X:           clampUIInt(int(math.Round(r.X)), -uiaMaxCoord, uiaMaxCoord),
		Y:           clampUIInt(int(math.Round(r.Y)), -uiaMaxCoord, uiaMaxCoord),
		W:           clampUIInt(w, 1, uiaMaxCoord),
		H:           clampUIInt(h, 1, uiaMaxCoord),
		Invoke:      r.Invoke,
	}, true
}

// ParseElementsJSON parses the Windows enumerator's stdout. It accepts a
// JSON array, a single JSON object (PowerShell's ConvertTo-Json unrolls
// one-element arrays), and empty/null output (no foreground elements).
// A UTF-8 BOM or leading noise lines are skipped. Degenerate elements
// are dropped and the result is capped at MaxUIElements; malformed JSON
// is an error, never a silent empty list.
func ParseElementsJSON(data []byte) ([]UIElement, error) {
	if len(data) > uiaMaxJSONBytes {
		return nil, fmt.Errorf("system: UIA output too large (%d bytes)", len(data))
	}
	text := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	if text == "" || text == "null" {
		return []UIElement{}, nil
	}
	if i := strings.IndexAny(text, "[{"); i > 0 {
		text = text[i:] // skip any banner/warning lines before the JSON
	}
	var raws []rawUIElement
	if strings.HasPrefix(text, "{") {
		var single rawUIElement
		if err := json.Unmarshal([]byte(text), &single); err != nil {
			return nil, fmt.Errorf("system: parse UIA elements: %w", err)
		}
		raws = []rawUIElement{single}
	} else {
		if err := json.Unmarshal([]byte(text), &raws); err != nil {
			return nil, fmt.Errorf("system: parse UIA elements: %w", err)
		}
	}
	out := make([]UIElement, 0, min(len(raws), MaxUIElements))
	for _, r := range raws {
		if len(out) >= MaxUIElements {
			break
		}
		if e, ok := r.element(); ok {
			out = append(out, e)
		}
	}
	return out, nil
}
