package updater

import "testing"

func TestV56DownloadThenInstallProgress(t *testing.T) {
	setProgressBytes("downloading", 0, "", "", "5.6.0", 0, 1000)
	setProgressBytes("downloading", 42, "", "", "5.6.0", 420, 1000)
	p := Progress()
	if p.DownloadPercent != 42 || p.InstallPercent != 0 || p.DownloadedBytes != 420 || p.TotalBytes != 1000 {
		t.Fatalf("download progress wrong: %+v", p)
	}
	setProgress("verifying", 15, "", "", "5.6.0")
	p = Progress()
	if p.DownloadPercent != 100 || p.InstallPercent != 15 || p.DownloadedBytes != 1000 {
		t.Fatalf("verify progress wrong: %+v", p)
	}
	setProgress("installing", 70, "", "", "5.6.0")
	if p = Progress(); p.InstallPercent != 70 {
		t.Fatalf("install progress wrong: %+v", p)
	}
	setProgress("done", 100, "", "", "5.6.0")
	if p = Progress(); p.DownloadPercent != 100 || p.InstallPercent != 100 || p.Percent != 100 {
		t.Fatalf("done progress wrong: %+v", p)
	}
	setProgress("idle", -1, "", "", "")
}
