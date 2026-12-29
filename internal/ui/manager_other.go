//go:build !windows

package ui

import (
	"image"
	"sync"
)

// Manager is the non-Windows stub: same API as the Windows implementation,
// no native windows. It still runs the pill state machine, validates and
// records overlay commands, and computes snap positions, so main-agent
// integration code and smoke tests behave identically off Windows.
type Manager struct {
	cb        Callbacks
	pill      *PillMachine
	esc       *EscTracker
	mu        sync.Mutex
	started   bool
	closed    bool
	hidden    bool
	last      OverlayCmd
	hasLast   bool
	title     string
	pid       uint32
	fallback  bool
	x, y      int
	screenW   int
	screenH   int
	guard     CollapseGuards
	maximized bool // v7.23.3 manual maximize (big only, parity)
	minimized bool
}

func NewManager(cb Callbacks) *Manager {
	return &Manager{
		cb: cb, pill: NewPillMachine(StartupState), esc: NewEscTracker(),
		screenW: 1920, screenH: 1080,
	}
}

// Start is a no-op success on non-Windows (idempotent until Close).
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	m.started = true
	return nil
}

// Close is idempotent.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.started = false
}

func (m *Manager) Started() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started
}

// HotkeyError is always nil on non-Windows (no hotkey is registered).
func (m *Manager) HotkeyError() error { return nil }

// SetTyping tells the Esc-Esc tracker the user is typing (ignore Esc).
func (m *Manager) SetTyping(typing bool) { m.esc.SetTyping(typing) }

// SetCollapseGuards records JS-side busy states for outside-click collapse.
func (m *Manager) SetCollapseGuards(g CollapseGuards) {
	m.mu.Lock()
	m.guard = g
	m.mu.Unlock()
}

// CollapseOnOutsideClick collapses expanded -> pill unless guarded.
func (m *Manager) CollapseOnOutsideClick() bool {
	m.mu.Lock()
	g := m.guard
	m.mu.Unlock()
	if !ShouldCollapseOnOutsideClick(m.pill.State(), g) {
		return false
	}
	return m.ResizePill(PillBar) == nil
}

// Overlay validates and records the command (see LastOverlay).
func (m *Manager) Overlay(cmd OverlayCmd) error {
	validated, err := cmd.Validate(m.screenW, m.screenH)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	m.last, m.hasLast = validated, true
	return nil
}

func (m *Manager) ClearOverlay() error { return m.Overlay(OverlayCmd{Kind: OverlayClear}) }

// LastOverlay returns the most recent validated overlay command, if any.
// The returned Items slice is a copy; mutating it cannot corrupt the
// recorded command.
func (m *Manager) LastOverlay() (OverlayCmd, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last.clone(), m.hasLast
}

// StylePillWindow records the title substring and docks top-center. There is
// no real window to find on non-Windows, so it never returns
// ErrPillWindowNotFound here.
func (m *Manager) StylePillWindow(titleSubstr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	m.title = titleSubstr
	m.x, m.y = m.dockFor(m.pill.State())
	return nil
}

// SetBrowserPID records the launched browser PID (parity with Windows).
func (m *Manager) SetBrowserPID(pid uint32) {
	m.mu.Lock()
	m.pid = pid
	m.mu.Unlock()
}

// FallbackNormalWindow records the normal-window fallback (parity).
func (m *Manager) FallbackNormalWindow(titleSubstr string) error {
	if err := m.ResizePill(PillExpanded); err != nil {
		return err
	}
	m.mu.Lock()
	m.title = titleSubstr
	m.fallback = true
	m.mu.Unlock()
	return nil
}

// MovePill moves the recorded position by (dx, dy); on drag end (end=true)
// it snaps to a top dock zone.
func (m *Manager) MovePill(dx, dy int, end bool) (x, y int, zone SnapZone, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0, 0, SnapNone, ErrClosed
	}
	if m.maximized && m.pill.State() == PillBig {
		return m.x, m.y, SnapNone, nil
	}
	m.x += dx
	m.y += dy
	if end && !IsNormalWindowState(m.pill.State()) {
		w, h := PillSize(m.pill.State())
		m.x, m.y, zone = SnapPosition(m.screenW, m.screenH, w, h, m.x, m.y)
		return m.x, m.y, zone, nil
	}
	return m.x, m.y, SnapNone, nil
}

// ResizePill transitions the pill machine (invalid transitions rejected).
func (m *Manager) ResizePill(state PillState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	prev := m.pill.State()
	if err := m.pill.Transition(state); err != nil {
		return err
	}
	if state != PillBig {
		m.maximized = false
	}
	m.minimized = false
	if state == PillBig && prev == PillBig {
		return nil // keep dragged position, never re-centre
	}
	m.x, m.y = m.dockFor(m.pill.State())
	return nil
}

// MinimizeWindow parity stub: records minimized (taskbar restore
// is Windows-only; Mac shell keeps its own behaviour).
func (m *Manager) MinimizeWindow() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	m.minimized = true
	return nil
}

// ToggleMaximize parity stub (big only).
func (m *Manager) ToggleMaximize() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return m.maximized, ErrClosed
	}
	if m.pill.State() != PillBig {
		return false, nil
	}
	m.maximized = !m.maximized
	return m.maximized, nil
}

func (m *Manager) Maximized() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maximized
}

// CloseRequestSeq: no WM_CLOSE gate off Windows.
func (m *Manager) CloseRequestSeq() int64 { return 0 }

// dockFor mirrors Windows placeWindow: big centred, panel top-centre,
// orb/pill/ask top-right.
func (m *Manager) dockFor(s PillState) (int, int) {
	w, h := PillSize(s)
	if s == PillBig {
		return CenterPosition(m.screenW, m.screenH, w, h)
	}
	return DockPosition(s, m.screenW, w)
}

// TogglePill collapses to the orb or expands the orb to the pill bar.
func (m *Manager) TogglePill() (PillState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return m.pill.State(), ErrClosed
	}
	if m.hidden {
		m.hidden = false
		return m.pill.State(), nil
	}
	state := m.pill.Toggle()
	m.x, m.y = m.dockFor(m.pill.State())
	return state, nil
}

// ShowPill / HidePill are no-ops here beyond the closed check; on Windows
// they show/hide the real pill window without changing its state.
func (m *Manager) ShowPill() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	m.hidden = false
	m.minimized = false
	return nil
}

// HidePill fully hides window+orb+overlay (X close); tray remains.
func (m *Manager) HidePill() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	m.hidden = true
	m.hasLast = false
	return nil
}

func (m *Manager) Hidden() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hidden
}

func (m *Manager) PillState() PillState { return m.pill.State() }

// AffinityOK: off Windows the Mac shell sets sharingType=.readWrite
// (always capture-visible); no affinity to verify here.
func (m *Manager) AffinityOK() (pill, overlay bool) { return true, true }

// OwnRects returns the recorded pill rect for capture masking.
func (m *Manager) OwnRects() []image.Rectangle {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, h := PillSize(m.pill.State())
	return []image.Rectangle{image.Rect(m.x, m.y, m.x+w, m.y+h)}
}

func (m *Manager) ResetPosition() error { return m.ResizePill(PillExpanded) }

func (m *Manager) AdoptNativeWindow(hwnd uintptr) error { return ErrNotStarted }
