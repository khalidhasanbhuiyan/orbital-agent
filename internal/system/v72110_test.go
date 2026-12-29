package system

import "testing"

func TestParseCodeSignDiag(t *testing.T) {
	dv := "Identifier=io.github.khalidhasanbhuiyan.orbital-agent\nSignature=adhoc\nTeamIdentifier=not set\nCDHash=abc123\n"
	d := ParseCodeSignDiag(dv, "designated => cdhash H\"abc123\"")
	if d.Identifier == "" || d.Signature != "adhoc" || d.CDHash != "abc123" ||
		d.TeamIdentifier != "not set" || d.DesignatedRequirement != "cdhash" {
		t.Fatalf("diag %+v", d)
	}
	d2 := ParseCodeSignDiag(dv, `designated => identifier "io.github.khalidhasanbhuiyan.orbital-agent"`)
	if d2.DesignatedRequirement != "identifier-only" {
		t.Fatalf("weakened DR not detected: %+v", d2)
	}
}
