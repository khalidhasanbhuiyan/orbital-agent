package brainpkg

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestV713BrainManifestURLForm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"version":"5.0.0","url":"https://github.com/khalidhasanbhuiyan/orbital-brain/releases/download/brain-v5.0.0/orbital-brain-v5.orbitalbrain","sha256":"e505322861e32474c2326a66314504d1ac313bf58c7ecef22c4c43bf1b67721d","size":49776993}`))
	}))
	defer srv.Close()
	BrainManifestURLForTest = srv.URL
	BrainAssetBaseForTest = srv.URL + "/"
	defer func() { BrainManifestURLForTest = ""; BrainAssetBaseForTest = "" }()
	mf, _, e := fetchBrainManifest()
	if e != nil || mf.Asset != "orbital-brain-v5.orbitalbrain" {
		t.Fatal(mf, e)
	}
	if BuiltinBrainVersion != "5.0.0" {
		t.Fatal(BuiltinBrainVersion)
	}
}
