package updater

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

func TestCompareVersionsV43(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"4.2.0", "4.1.0", 1}, {"v4.2.0", "4.1.0", 1}, {"V4.2", "4.1.9", 1},
		{" 4.2.0 ", "4.2.0", 0}, {"4.10.0", "4.2.0", 1}, {"4.1.0", "4.2.0", -1},
		{"4.3.0+build1", "4.3.0", 0},
	}
	for _, c := range cases {
		got := CompareVersions(c.a, c.b)
		if (got > 0) != (c.want > 0) || (got < 0) != (c.want < 0) {
			t.Errorf("CompareVersions(%q,%q)=%d want sign %d", c.a, c.b, got, c.want)
		}
	}
}

func mockManifest(t *testing.T, version string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"version":%q,"asset":"OrbitalAgent.exe","size":123,"sha256":%q,"notes":"n"}`,
			version, strings.Repeat("a", 64))
	}))
	t.Cleanup(srv.Close)
	old := manifestURLForTest
	manifestURLForTest = srv.URL
	t.Cleanup(func() { manifestURLForTest = old })
}

func TestCheckAvailableMockManifest(t *testing.T) {
	mockManifest(t, "99.0.0")
	st := Check()
	if !st.Available || st.State != "available" || st.LatestVersion != "99.0.0" ||
		st.CurrentVersion != config.Version || !strings.Contains(st.MessageBN, "99.0.0") {
		t.Fatalf("available status %+v", st)
	}
}

func TestCheckUpToDateMockManifest(t *testing.T) {
	mockManifest(t, config.Version)
	st := Check()
	if st.Available || st.State != "up_to_date" || st.Error {
		t.Fatalf("up_to_date status %+v", st)
	}
}

func TestCheckFailureNeverNewest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", 500)
	}))
	defer srv.Close()
	oldM, oldA := manifestURLForTest, apiURLForTest
	manifestURLForTest, apiURLForTest = srv.URL, srv.URL
	defer func() { manifestURLForTest, apiURLForTest = oldM, oldA }()
	st := Check()
	if st.Available || st.State != "error" || !st.Error ||
		strings.Contains(st.Message, "latest version") || st.MessageBN == "" {
		t.Fatalf("error status must not claim newest: %+v", st)
	}
}
