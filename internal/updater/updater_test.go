package updater

import (
	"runtime"
	"testing"
)

func TestEncodeDecodeRepo(t *testing.T) {
	slug := "example-user/orbital-agent"
	enc := EncodeRepo(slug)
	if enc == slug {
		t.Fatalf("expected encoded string to differ from plain slug")
	}
	got, ok := DecodeRepo(enc)
	if !ok || got != slug {
		t.Fatalf("expected decode %q, got %q (ok=%v)", slug, got, ok)
	}
}

func TestCompareVersions(t *testing.T) {
	if CompareVersions("1.1.0", "1.0.9") <= 0 {
		t.Fatalf("expected 1.1.0 > 1.0.9")
	}
	if CompareVersions("v1.0.0", "1.0.0") != 0 {
		t.Fatalf("expected v1.0.0 == 1.0.0")
	}
	if CompareVersions("1.0.0", "2.0.0") >= 0 {
		t.Fatalf("expected 1.0.0 < 2.0.0")
	}
}

func TestVerifyChecksum(t *testing.T) {
	manifest := "abcdef1234  OrbitalAgent.exe\n999999  other.bin\n"
	if err := VerifyChecksum(manifest, "OrbitalAgent.exe", "abcdef1234"); err != nil {
		t.Fatalf("expected valid checksum, got %v", err)
	}
	if err := VerifyChecksum(manifest, "OrbitalAgent.exe", "deadbeef"); err == nil {
		t.Fatalf("expected mismatch error")
	}
}

func TestVerifyChecksumFailClosed(t *testing.T) {
	if err := VerifyChecksum("abc  other.exe\n", "OrbitalAgent-v2.exe", "abc"); err == nil {
		t.Fatal("missing manifest entry must refuse update")
	}
	if err := VerifyChecksum("", "OrbitalAgent-v2.exe", "abc"); err == nil {
		t.Fatal("empty manifest must refuse update")
	}
	slug, ok := DecodeRepo(EncodedRepo)
	if !ok || slug == "" {
		t.Fatal("baked-in update repo must decode")
	}
}

func TestProgressAndAssetNames(t *testing.T) {
	setProgress("downloading", 42, "Downloading...", "ডাউনলোড হচ্ছে...", "4.1.0")
	p := Progress()
	if p.Phase != "downloading" || p.Percent != 42 || p.MessageBN == "" {
		t.Fatalf("progress %+v", p)
	}
	setProgress("idle", -1, "", "", "")
	names := expectedAssetNames()
	if runtime.GOOS == "windows" && (len(names) == 0 || names[0] != "OrbitalAgent.exe") {
		t.Fatalf("canonical asset must be first for old versions: %v", names)
	}
}
