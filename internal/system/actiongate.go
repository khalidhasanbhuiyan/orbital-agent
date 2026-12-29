package system

// ActionGate (Arena audit): one FIFO queue serialising every
// mutating desktop action, whichever surface asked for it (local
// dispatch, fast commands, MCP approve). Before this, a fast
// command, a brain plan and a Muse tool call could interleave
// clicks/typing into the same window.
//
// Properties:
//   - FIFO: waiters are granted the gate in arrival order.
//   - Monotonic action IDs: every granted (or queued) action gets
//     the next ID, so results/logs can be ordered and deduped.
//   - Client-ID dedupe: a repeated client action ID within
//     gateDedupeTTL is reported as a duplicate instead of running
//     twice (at-least-once callers retrying a lost response).
//   - Stop generation: BumpGeneration (Stop) aborts every queued
//     waiter; the current holder is not preempted (a half-sent
//     click cannot be unsent) but its lease reports Stopped.
//     New acquires after the bump capture the new generation and
//     proceed — the stopped latch itself lives in SetStopped.
//   - Reentrancy without deadlock: a lease carried in a context
//     (lease.Context(ctx)) makes AcquireContext on the same gate
//     nest (depth-counted) instead of queueing behind itself.
//     Call sites that cannot nest (dispatch, execFast depth 0, MCP
//     approve) use plain Acquire; their callees never re-enter
//     those entry points, and workflow steps run at depth > 0
//     under the depth-0 lease.

import (
	"context"
	"sync"
	"time"
)

const (
	gateDedupeTTL = 2 * time.Minute
	gateDedupeCap = 256
)

type gateWaiter struct {
	id       uint64
	gen      uint64
	ch       chan struct{}
	signaled bool
}

type gateSeen struct {
	id uint64
	at time.Time
}

// ActionGate is the FIFO action queue. The zero value is not
// usable; use NewActionGate or DefaultActionGate.
type ActionGate struct {
	mu         sync.Mutex
	nextID     uint64
	generation uint64
	holder     *gateWaiter
	queue      []*gateWaiter
	seen       map[string]gateSeen
	seenOrder  []string
}

func NewActionGate() *ActionGate {
	return &ActionGate{seen: map[string]gateSeen{}}
}

var defaultActionGate = NewActionGate()

// DefaultActionGate is the process-wide gate shared by dispatch,
// fast commands and the MCP server unless a caller injects its own.
func DefaultActionGate() *ActionGate { return defaultActionGate }

// GateResult is the outcome of an Acquire call: exactly one of
// Lease (granted), DuplicateID (same client ID already ran/queued)
// or Aborted (Stop bumped the generation while queued) is set.
type GateResult struct {
	Lease       *GateLease
	DuplicateID uint64
	Aborted     bool
}

// GateLease is a granted turn. Release it exactly once per Acquire
// (nested context acquires share the lease and depth-count).
type GateLease struct {
	gate   *ActionGate
	waiter *gateWaiter
	mu     sync.Mutex
	depth  int
	done   bool
}

type gateLeaseKey struct{}

// ID is the monotonic action ID for this turn.
func (l *GateLease) ID() uint64 { return l.waiter.id }

// Generation is the stop generation captured at acquire time.
func (l *GateLease) Generation() uint64 { return l.waiter.gen }

// Stopped reports whether Stop bumped the generation after this
// lease was granted; holders should abandon remaining steps.
func (l *GateLease) Stopped() bool {
	l.gate.mu.Lock()
	defer l.gate.mu.Unlock()
	return l.waiter.gen != l.gate.generation
}

// Context carries the lease so nested AcquireContext calls on the
// same gate nest instead of deadlocking behind themselves.
func (l *GateLease) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, gateLeaseKey{}, l)
}

// Release ends the turn and grants the next FIFO waiter. Extra
// calls are no-ops.
func (l *GateLease) Release() {
	l.mu.Lock()
	if l.done {
		l.mu.Unlock()
		return
	}
	l.depth--
	if l.depth > 0 {
		l.mu.Unlock()
		return
	}
	l.done = true
	l.mu.Unlock()

	g := l.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holder == l.waiter {
		g.holder = nil
	}
	g.grantNextLocked()
}

// Generation returns the current stop generation.
func (g *ActionGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// BumpGeneration is Stop: queued waiters abort, the holder keeps
// its lease (and sees Stopped). Returns the new generation.
func (g *ActionGate) BumpGeneration() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.generation++
	for _, w := range g.queue {
		g.signalLocked(w)
	}
	return g.generation
}

func (g *ActionGate) signalLocked(w *gateWaiter) {
	if !w.signaled {
		w.signaled = true
		close(w.ch)
	}
}

// grantNextLocked grants the gate to the oldest live waiter.
func (g *ActionGate) grantNextLocked() {
	for g.holder == nil && len(g.queue) > 0 {
		w := g.queue[0]
		g.queue = g.queue[1:]
		if w.gen != g.generation {
			g.signalLocked(w) // stale: it aborts on wake
			continue
		}
		g.holder = w
		g.signalLocked(w)
	}
}

func (g *ActionGate) removeWaiterLocked(w *gateWaiter) {
	for i, q := range g.queue {
		if q == w {
			g.queue = append(g.queue[:i], g.queue[i+1:]...)
			return
		}
	}
}

// Acquire queues for a turn. clientID may be "" (no dedupe).
// It blocks until granted or aborted by a generation bump.
func (g *ActionGate) Acquire(clientID string) GateResult {
	return g.acquire(nil, clientID)
}

// AcquireContext is Acquire with lease nesting: if ctx already
// carries a live lease from this gate, the call nests (same lease,
// depth+1) instead of queueing behind itself.
func (g *ActionGate) AcquireContext(ctx context.Context, clientID string) GateResult {
	if ctx != nil {
		if l, ok := ctx.Value(gateLeaseKey{}).(*GateLease); ok && l != nil && l.gate == g {
			l.mu.Lock()
			if !l.done {
				l.depth++
				l.mu.Unlock()
				return GateResult{Lease: l}
			}
			l.mu.Unlock()
		}
	}
	return g.acquire(ctx, clientID)
}

func (g *ActionGate) acquire(_ context.Context, clientID string) GateResult {
	g.mu.Lock()
	if clientID != "" {
		if seen, ok := g.seen[clientID]; ok && time.Since(seen.at) < gateDedupeTTL {
			g.mu.Unlock()
			return GateResult{DuplicateID: seen.id}
		}
	}
	g.nextID++
	w := &gateWaiter{id: g.nextID, gen: g.generation, ch: make(chan struct{})}
	if clientID != "" {
		if _, ok := g.seen[clientID]; !ok {
			g.seenOrder = append(g.seenOrder, clientID)
		}
		g.seen[clientID] = gateSeen{id: w.id, at: time.Now()}
		for len(g.seenOrder) > gateDedupeCap {
			delete(g.seen, g.seenOrder[0])
			g.seenOrder = g.seenOrder[1:]
		}
	}
	g.queue = append(g.queue, w)
	g.grantNextLocked()
	granted := g.holder == w
	g.mu.Unlock()
	if !granted {
		<-w.ch
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holder == w && w.gen == g.generation {
		return GateResult{Lease: &GateLease{gate: g, waiter: w, depth: 1}}
	}
	// Aborted by a stop bump while queued (or granted then bumped
	// before we woke): leave the queue/holder slot clean and let
	// the same client ID retry after Resume.
	g.removeWaiterLocked(w)
	if g.holder == w {
		g.holder = nil
	}
	if clientID != "" {
		if seen, ok := g.seen[clientID]; ok && seen.id == w.id {
			delete(g.seen, clientID)
		}
	}
	g.grantNextLocked()
	return GateResult{Aborted: true}
}
