package main

import (
	"strings"
	"testing"
)

// v7.7: uninstall must not delete downloaded models/engine or
// settings unless the user explicitly chooses /REMOVEDATA.
const (
	v77Local   = `C:\Users\u\AppData\Local`
	v77Roaming = `C:\Users\u\AppData\Roaming`
)

func norm(p string) string { return strings.ToLower(strings.ReplaceAll(p, "/", `\`)) }

func TestV77UninstallPlanKeepsDataByDefault(t *testing.T) {
	dir := InstallDir(v77Local)
	plan, err := UninstallPlan(dir, v77Local, v77Roaming, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 1 || norm(plan[0]) != norm(dir) {
		t.Fatalf("default plan must be install dir only: %v", plan)
	}
	for _, p := range plan {
		for _, protected := range ProtectedDataDirs(v77Local, v77Roaming) {
			if PathsOverlap(p, protected) {
				t.Fatalf("default uninstall would delete data: %s overlaps %s", p, protected)
			}
		}
		if strings.Contains(norm(p), `orbital\models`) ||
			strings.Contains(norm(p), `orbital\engine`) {
			t.Fatalf("default uninstall deletes models/engine: %s", p)
		}
	}
	// Manifest documents where the kept data lives.
	m := Manifest(v77Local, v77Roaming, `C:\Users\u`)
	if !strings.HasSuffix(norm(m["modelsDir"]), `orbital\models`) ||
		!strings.HasSuffix(norm(m["engineDir"]), `orbital\engine`) ||
		m["dataKeptOnUninstall"] != "true" {
		t.Fatalf("manifest data dirs: %v", m)
	}
}

func TestV77UninstallPlanRemoveDataExplicitOnly(t *testing.T) {
	dir := InstallDir(v77Local)
	plan, err := UninstallPlan(dir, v77Local, v77Roaming, true)
	if err != nil {
		t.Fatal(err)
	}
	joined := norm(strings.Join(plan, ";"))
	for _, want := range []string{`programs\orbitalagent`, `local\orbital`, `roaming\orbitalagent`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("remove-data plan missing %s: %v", want, plan)
		}
	}
	// Flag parsing: explicit only, never a default.
	if ParseArgs([]string{"/UNINSTALL"}).RemoveData {
		t.Fatal("RemoveData must default off")
	}
	if !ParseArgs([]string{"/UNINSTALL", "/REMOVEDATA"}).RemoveData {
		t.Fatal("/REMOVEDATA not parsed")
	}
	if !ParseArgs([]string{"--uninstall", "--purgedata"}).RemoveData {
		t.Fatal("--purgedata not parsed")
	}
}

func TestV77InstallDirMustNotOverlapData(t *testing.T) {
	protected := ProtectedDataDirs(v77Local, v77Roaming)
	bad := []string{
		v77Local + `\Orbital`,             // the data dir itself
		v77Local + `\Orbital\models`,      // inside models
		v77Local,                          // ancestor of models/engine
		`C:\Users\u\AppData`,              // ancestor of everything
		v77Roaming + `\OrbitalAgent`,      // config dir
		v77Roaming + `\OrbitalAgent\sub`,  // inside config
		v77Local + `\Programs\..\Orbital`, // traversal into data
	}
	for _, d := range bad {
		if err := ValidateInstallDirAgainst(d, protected); err == nil {
			t.Errorf("install dir %q overlaps data, must reject", d)
		}
		// And a default uninstall from there must refuse, not wipe.
		if _, err := UninstallPlan(d, v77Local, v77Roaming, false); err == nil {
			t.Errorf("default uninstall plan for %q must refuse", d)
		}
	}
	good := []string{
		InstallDir(v77Local),
		v77Local + `\Programs\OrbitalAgent2`,
		`D:\Apps\OrbitalAgent`,
	}
	for _, d := range good {
		if err := ValidateInstallDirAgainst(d, protected); err != nil {
			t.Errorf("install dir %q must be allowed: %v", d, err)
		}
	}
	// Explicit remove-data may uninstall even an overlapping dir.
	plan, err := UninstallPlan(v77Local+`\Orbital`, v77Local, v77Roaming, true)
	if err != nil || len(plan) == 0 {
		t.Fatalf("explicit remove-data overlapping plan: %v %v", plan, err)
	}
}

func TestV77PathOverlapPure(t *testing.T) {
	if !PathWithinOrEqual(`c:\users\u\appdata\local\orbital\models\x.gguf`,
		`C:\Users\u\AppData\Local\Orbital`) {
		t.Fatal("case-insensitive within check failed")
	}
	if PathWithinOrEqual(`C:\Users\u\AppData\Local\OrbitalAgent`,
		`C:\Users\u\AppData\Local\Orbital`) {
		t.Fatal("sibling prefix must not count as within")
	}
	if PathsOverlap(InstallDir(v77Local), ModelsDir(v77Local)) {
		t.Fatal("default install dir must not overlap models dir")
	}
}
