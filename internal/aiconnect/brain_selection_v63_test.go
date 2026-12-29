package aiconnect

import "testing"

// v6.3 brain-selection audit: every selection persists, routing
// follows it, connect/test never overrides a manual choice,
// disconnect falls back to Orbital, old configs migrate.
func TestBrainSelectionEndToEnd(t *testing.T) {
	m, _ := testManager(t)
	if m.Selection() != "orbital" {
		t.Fatalf("default %q", m.Selection())
	}
	// Orbital -> Muse persists both fields.
	if err := m.SetActive("muse"); err != nil {
		t.Fatal(err)
	}
	if m.Selection() != "muse" || m.Store.Get().BrainSelection != "muse" ||
		m.Store.Get().AIActiveProvider != "muse" {
		t.Fatalf("muse not persisted: %+v", m.Store.Get())
	}
	// Connecting/testing another AI must NOT steal the manual choice.
	m.markConnected("openrouter", "oauth")
	if m.Selection() != "muse" {
		t.Fatalf("connect overrode manual muse selection -> %q", m.Selection())
	}
	// Select connected provider; Chat routing attempts it.
	if err := m.SetActive("openrouter"); err != nil {
		t.Fatal(err)
	}
	if m.Selection() != "openrouter" {
		t.Fatalf("provider selection %q", m.Selection())
	}
	if name, _, attempted := m.ActiveInfo(); !attempted || name == "" {
		t.Fatalf("provider routing info name=%q attempted=%v", name, attempted)
	}
	// Disconnect selected -> fallback Orbital.
	if err := m.Disconnect("openrouter"); err != nil {
		t.Fatal(err)
	}
	if m.Selection() != "orbital" {
		t.Fatalf("disconnect fallback %q", m.Selection())
	}
	// v7.0 B4: connecting never auto-selects, even from Orbital —
	// explicit Orbital and default are indistinguishable in config.
	m.markConnected("openrouter", "oauth")
	if m.Selection() != "orbital" {
		t.Fatalf("connect must not override orbital, got %q", m.Selection())
	}
	if err := m.SetActive("openrouter"); err != nil {
		t.Fatal(err)
	}
	// Unconnected provider cannot be selected.
	_ = m.Disconnect("openrouter")
	if err := m.SetActive("openrouter"); err == nil {
		t.Fatal("unconnected provider selectable")
	}
	// Orbital always selectable; Muse selectable (queue/waiting).
	if err := m.SetActive("orbital"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetActive("muse"); err != nil {
		t.Fatal(err)
	}
	// Chat() must not attempt a provider for muse/orbital selections.
	if r := m.Chat("sys", "hi"); r.Attempted {
		t.Fatalf("muse selection must queue, not provider-chat: %+v", r)
	}
	_ = m.SetActive("orbital")
	if r := m.Chat("sys", "hi"); r.Attempted {
		t.Fatalf("orbital selection must stay local: %+v", r)
	}
}
