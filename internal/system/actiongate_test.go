package system

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestActionGateFIFOAndMonotonicIDs(t *testing.T) {
	g := NewActionGate()
	first := g.Acquire("")
	if first.Lease == nil {
		t.Fatal("first acquire must grant")
	}
	var mu sync.Mutex
	var order []uint64
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := g.Acquire("")
			if r.Lease == nil {
				t.Error("queued acquire must grant")
				return
			}
			mu.Lock()
			order = append(order, r.Lease.ID())
			mu.Unlock()
			r.Lease.Release()
		}()
		time.Sleep(20 * time.Millisecond) // deterministic queue order
	}
	first.Lease.Release()
	wg.Wait()
	if len(order) != 3 {
		t.Fatalf("order = %v", order)
	}
	for i := 1; i < len(order); i++ {
		if order[i] <= order[i-1] {
			t.Fatalf("FIFO/monotonic violated: %v", order)
		}
	}
	if order[0] <= first.Lease.ID() {
		t.Fatalf("IDs must increase: first %d then %v", first.Lease.ID(), order)
	}
}

func TestActionGateDedupeClientID(t *testing.T) {
	g := NewActionGate()
	r1 := g.Acquire("client-1")
	if r1.Lease == nil {
		t.Fatal("first must grant")
	}
	r1.Lease.Release()
	r2 := g.Acquire("client-1")
	if r2.Lease != nil || r2.DuplicateID != r1.Lease.ID() {
		t.Fatalf("duplicate = %+v, want DuplicateID %d", r2, r1.Lease.ID())
	}
	r3 := g.Acquire("client-2")
	if r3.Lease == nil {
		t.Fatal("different client ID must grant")
	}
	r3.Lease.Release()
	r4 := g.Acquire("") // no client ID: never deduped
	if r4.Lease == nil {
		t.Fatal("empty client ID must grant")
	}
	r4.Lease.Release()
}

func TestActionGateStopAbortsWaitersNotHolder(t *testing.T) {
	g := NewActionGate()
	holder := g.Acquire("holder")
	if holder.Lease == nil {
		t.Fatal("holder must grant")
	}
	done := make(chan GateResult, 1)
	go func() { done <- g.Acquire("waiter") }()
	time.Sleep(30 * time.Millisecond)
	g.BumpGeneration()
	select {
	case r := <-done:
		if !r.Aborted || r.Lease != nil {
			t.Fatalf("waiter = %+v, want aborted", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter did not abort on stop bump")
	}
	if !holder.Lease.Stopped() {
		t.Fatal("holder lease must report Stopped after bump")
	}
	holder.Lease.Release()
	// After the bump, new acquires (Resume path) work, and the
	// aborted client ID may retry.
	r := g.Acquire("waiter")
	if r.Lease == nil {
		t.Fatalf("post-stop acquire = %+v, want grant", r)
	}
	r.Lease.Release()
}

func TestActionGateNestedContextNoDeadlock(t *testing.T) {
	g := NewActionGate()
	outer := g.Acquire("")
	if outer.Lease == nil {
		t.Fatal("outer must grant")
	}
	ctx := outer.Lease.Context(context.Background())
	done := make(chan GateResult, 1)
	go func() { done <- g.AcquireContext(ctx, "") }()
	select {
	case inner := <-done:
		if inner.Lease != outer.Lease {
			t.Fatal("nested acquire must share the lease")
		}
		inner.Lease.Release() // depth back to 1, gate still held
	case <-time.After(2 * time.Second):
		t.Fatal("nested acquire deadlocked")
	}
	// Gate still held by outer: a fresh acquire must queue.
	queued := make(chan GateResult, 1)
	go func() { queued <- g.Acquire("") }()
	select {
	case <-queued:
		t.Fatal("gate released too early by nested Release")
	case <-time.After(50 * time.Millisecond):
	}
	outer.Lease.Release()
	select {
	case r := <-queued:
		if r.Lease == nil {
			t.Fatal("queued must grant after outer release")
		}
		r.Lease.Release()
	case <-time.After(2 * time.Second):
		t.Fatal("queued acquire never granted")
	}
}

func TestActionResultOutcome(t *testing.T) {
	cases := []struct {
		r    ActionResult
		want string
	}{
		{ActionResult{OK: true, Action: "screenshot"}, OutcomeSucceeded},
		{ActionResult{OK: true, Action: "click"}, OutcomeUnknown},
		{ActionResult{OK: true, Action: "click_at"}, OutcomeUnknown},
		{ActionResult{OK: true, Action: "type"}, OutcomeUnknown},
		{ActionResult{OK: true, Action: "hotkey"}, OutcomeUnknown},
		{ActionResult{OK: true, Action: "scroll"}, OutcomeUnknown},
		{ActionResult{OK: true, Action: "media"}, OutcomeUnknown},
		{ActionResult{OK: true, Action: "open"}, OutcomeUnknown}, // unverified launch
		{ActionResult{OK: true, Action: "open", Outcome: OutcomeSucceeded}, OutcomeSucceeded},
		{ActionResult{OK: false, Action: "open"}, OutcomeFailed},
		{ActionResult{OK: false, Action: "click"}, OutcomeFailed},
		{ActionResult{OK: true, Action: "window:focus"}, OutcomeSucceeded},
		{ActionResult{OK: true, Action: "window:close"}, OutcomeUnknown},
		{ActionResult{OK: true, Action: "shell"}, OutcomeSucceeded},
		{ActionResult{OK: true, Action: "clipboard"}, OutcomeSucceeded},
	}
	for i, c := range cases {
		if got := c.r.FinalizeOutcome().Outcome; got != c.want {
			t.Errorf("case %d (%s ok=%v): outcome %q, want %q", i, c.r.Action, c.r.OK, got, c.want)
		}
		if c.r.FinalizeOutcome().OK != c.r.OK {
			t.Errorf("case %d: OK semantics must be preserved", i)
		}
	}
}
