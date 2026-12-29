package updater

import (
	"runtime"
	"testing"
)

func TestV44AssetsAndProgressCap(t *testing.T) {
	if runtime.GOOS == "windows" {
		names := expectedAssetNames()
		if names[0] != "OrbitalAgent.exe" || names[1] != "OrbitalAgent-v4.4.exe" {
			t.Fatalf("asset order %v", names)
		}
	}
	if capPercent(250) != 100 || capPercent(-5) != -1 {
		t.Fatal("progress cap")
	}
	assets := []ghAsset{{Name: "OrbitalAgent-v9.9.exe", BrowserDownloadURL: "https://example.invalid/x"}}
	if a := pickAsset(assets); a == nil || a.Name != "OrbitalAgent-v9.9.exe" {
		t.Fatal("future versioned OrbitalAgent exe fallback")
	}
	if a := pickAsset([]ghAsset{{Name: "OrbitalAgentSetup.exe"}}); a != nil {
		t.Fatal("installer must never be picked as the app binary")
	}
	assets = append(assets, ghAsset{Name: "OrbitalAgent.exe", BrowserDownloadURL: "https://example.invalid/y"})
	if a := pickAsset(assets); a == nil || a.Name != "OrbitalAgent.exe" {
		t.Fatal("canonical preferred")
	}
}
