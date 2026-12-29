package updater

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// v7.0 audit S6: update downloads must never follow a redirect down
// to plain HTTP.
func TestV70HTTPSRedirectGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/evil.exe", http.StatusFound)
	}))
	defer srv.Close()
	_, err := httpsClient(5 * time.Second).Get(srv.URL)
	if err == nil || !strings.Contains(err.Error(), "non-HTTPS redirect") {
		t.Fatalf("http redirect must be refused, got %v", err)
	}
}
