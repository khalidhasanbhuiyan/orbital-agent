package brainpkg

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// v7.0 audit S6: brain downloads must never follow a redirect down
// to plain HTTP (outside the httptest seams).
func TestV70BrainHTTPSRedirectGuard(t *testing.T) {
	oldM, oldB := BrainManifestURLForTest, BrainAssetBaseForTest
	BrainManifestURLForTest, BrainAssetBaseForTest = "", ""
	defer func() { BrainManifestURLForTest, BrainAssetBaseForTest = oldM, oldB }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/evil.orbitalbrain", http.StatusFound)
	}))
	defer srv.Close()
	_, err := httpsClient(5 * time.Second).Get(srv.URL)
	if err == nil || !strings.Contains(err.Error(), "non-HTTPS redirect") {
		t.Fatalf("http redirect must be refused, got %v", err)
	}
}
