package updater

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Concurrent checks (bell auto-check + manual check + Install's
// check) must all return the real result, never a fake "checking"
// state that cleared the badge / stuck the panel / refused Install.
// A check during an in-progress Apply must also answer for real.
func TestV7282ConcurrentCheckNeverChecking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(250 * time.Millisecond) // force overlap
		fmt.Fprintf(w, `{"version":"99.0.0","asset":"OrbitalAgent.exe","size":123,"sha256":%q,"notes":"n"}`,
			strings.Repeat("a", 64))
	}))
	defer srv.Close()
	old := manifestURLForTest
	manifestURLForTest = srv.URL
	defer func() { manifestURLForTest = old }()

	var wg sync.WaitGroup
	results := make([]Status, 3)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = Check()
		}(i)
	}
	wg.Wait()
	for i, st := range results {
		if st.State != "available" || !st.Available {
			t.Fatalf("concurrent check %d = %+v, want available", i, st)
		}
	}

	applyMu.Lock()
	st := Check()
	applyMu.Unlock()
	if st.State != "available" || !st.Available {
		t.Fatalf("check during apply = %+v, want available", st)
	}
}
