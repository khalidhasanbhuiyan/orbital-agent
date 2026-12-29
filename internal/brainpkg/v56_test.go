package brainpkg

import "testing"

func TestV56BrainDownloadThenInstallProgress(t *testing.T) {
	setBrainProgress("checking", 0)
	setBrainProgressBytes("downloading", 0, 250, 1000)
	s := brainProgressState()
	if s.downloadPercent != 25 || s.installPercent != 0 || s.downloaded != 250 || s.total != 1000 {
		t.Fatalf("brain download wrong: %+v", s)
	}
	setBrainProgress("verifying", 20)
	setBrainProgress("installing", 60)
	s = brainProgressState()
	if s.downloadPercent != 100 || s.installPercent != 60 || s.downloaded != 1000 {
		t.Fatalf("brain install wrong: %+v", s)
	}
	setBrainProgress("done", 100)
	if s = brainProgressState(); s.percent != 100 || s.downloadPercent != 100 || s.installPercent != 100 {
		t.Fatalf("brain done wrong: %+v", s)
	}
}
