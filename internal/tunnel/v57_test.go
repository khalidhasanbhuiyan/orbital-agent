package tunnel

import (
	"context"
	"testing"
	"time"
)

// v5.7: parallel race reaches Ready fast even though SSH providers
// would each block serially before cloudflare in the old ladder.
func TestV57RaceFastReady(t *testing.T) {
	stubVerify(t, true)
	bin := fakeBinary(t, `sleep 1; echo "https://brave-otter-1234.trycloudflare.com" >&2; sleep 5`)
	overrideFinder(t, func(string) string { return bin })
	m := New(t.TempDir(), 47891)
	start := time.Now()
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	st := waitForState(t, m, "ready")
	elapsed := time.Since(start)
	t.Logf("race ready in %v provider=%v", elapsed, st["provider"])
	if elapsed > 4*time.Second {
		t.Fatalf("too slow %v", elapsed)
	}
	m.Stop()
}

func TestV57DoHProbeBypassesLocalDNS(t *testing.T) {
	orig := dohProbe
	defer func() { dohProbe = orig }()
	dohProbe = func(ctx context.Context, url string) bool { return true }
	start := time.Now()
	if !realVerifyReachableDiag(context.Background(), "https://nonexistent-xyz.invalid", nil) {
		t.Fatal("DoH probe should pass")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("too slow")
	}
}
