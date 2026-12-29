package updater

import "testing"

func TestRepoSlugsMainOnly(t *testing.T) {
	slugs := RepoSlugs()
	if len(slugs) != 1 || slugs[0] != "khalidhasanbhuiyan/orbital-agent" {
		t.Fatalf("slugs %v", slugs)
	}
}
