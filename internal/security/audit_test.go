package security

import (
	"strings"
	"testing"
)

// Security audit: open is default-deny for script/admin/unknown
// extensions, trailing-dot spellings, bare shell/admin names,
// .cpl/.msc variants and the startup folder.
func TestAuditOpenDefaultDeny(t *testing.T) {
	tier3 := []string{
		"evil.exe.", "evil.bat.", "evil.ps1", "evil.vbs", "evil.js",
		"evil.wsf", "evil.hta", "evil.jar", "evil.lnk", "evil.url",
		"evil.reg", "evil.cpl", "evil.msc", "evil.xyz", "evil.scr.",
		"report.exe.pdf", "x.cpl.txt", "cmd.", "powershell.", "regedit.",
		"mmc", "gpedit", "secpol", "lusrmgr", "taskschd", "wf",
		"certmgr", "diskmgmt", "compmgmt", "msconfig", "rundll32",
		"mshta", "wscript", "cscript", "regsvr32", "schtasks",
		"gpedit.msc.", "ncpa.cpl.", "ncpa.cpl evil", "control firewall.cpl",
		"shell:Startup", "shell:Common Startup", "shell:startup.",
		"unknownapp --flag", "javascript:alert(1)",
	}
	for _, target := range tier3 {
		if tier, _ := Classify("open", target); tier != 3 {
			t.Errorf("Classify(open,%q)=%d want 3", target, tier)
		}
		if OpenAllowlisted(target) {
			t.Errorf("OpenAllowlisted(%q)=true want false", target)
		}
	}
	for target, want := range map[string]int{
		"notepad": 1, "ncpa.cpl": 1, "https://example.com": 1,
		"unknownapp": 1, "report.pdf": 1, "photo.png": 1, "C:\\Users\\x\\Downloads\\report.pdf": 1,
		"devmgmt": 2, "services": 2, "eventvwr.msc": 2,
	} {
		if tier, _ := Classify("open", target); tier != want {
			t.Errorf("Classify(open,%q)=%d want %d", target, tier, want)
		}
	}
	if tier, _ := Classify("window", "close chrome"); tier != 2 {
		t.Errorf("window close chrome tier=%d want 2", tier)
	}
	if tier, _ := Classify("delete_everything", "x"); tier != 3 {
		t.Errorf("unknown action tier=%d want 3 (default-deny)", tier)
	}
}

// Approval cards describe the canonical action+target, never a
// benign model label alone, and tier cannot be understated.
func TestAuditCanonicalApprovalDescription(t *testing.T) {
	a := NewApprovals()
	id := a.CreateForAction("shell", "Open notes", "shutdown /s", 1, func() (string, error) { return "", nil })
	pend := a.Pending()
	if len(pend) != 1 || pend[0]["approvalId"] != id {
		t.Fatalf("pending=%v", pend)
	}
	desc, _ := pend[0]["description"].(string)
	if !strings.HasPrefix(desc, "Run command: shutdown") || !strings.Contains(desc, "requested as: Open notes") {
		t.Fatalf("description must be canonical first: %q", desc)
	}
	if tier, _ := pend[0]["tier"].(int); tier != 3 {
		t.Fatalf("tier=%d want floored to 3", tier)
	}
	if got := CanonicalDescription("click_at", "0.9,0.9", "Click Send"); !strings.HasPrefix(got, "Click risky control:") {
		t.Fatalf("click canonical=%q", got)
	}
	if got := CanonicalDescription("open", "shell:Startup", "Open folder"); !strings.Contains(got, "startup folder") {
		t.Fatalf("startup canonical=%q", got)
	}
}

// Ask-every-time + DualCheck policy and the single dispatch gate.
func TestAuditPolicyAndDispatchGate(t *testing.T) {
	ask := ApprovalPolicy{SafeMode: true, AskEveryTime: true}
	if ask.NeedsApproval("open", "notepad", 1, false, false) {
		t.Fatal("ordinary open must never ask, any mode (v7.28.3 user rule)")
	}
	if !ask.NeedsApproval("open", "devmgmt.msc", 2, false, false) {
		t.Fatal("ask-every-time must gate tier2")
	}
	if ask.NeedsApproval("stats", "", 1, false, false) {
		t.Fatal("read-only stats must not ask")
	}
	dual := ApprovalPolicy{DualCheck: true}
	// Tier 2 risky target: previously passed dual-check silently.
	if !dual.NeedsApproval("open", "delete-tool", 2, false, false) {
		t.Fatal("dual must flag tier2 risky target")
	}
	if !dual.NeedsApproval("hotkey", "delete", 2, false, false) {
		t.Fatal("dual must flag delete hotkey")
	}
	if dual.NeedsApproval("open", "notepad", 1, false, false) {
		t.Fatal("dual must not flag benign open")
	}
	ro := DispatchGate{ReadOnlyMode: true, Policy: ApprovalPolicy{}}
	if d, _ := ro.Check("type", "hello", 1, false); d != DecisionBlocked {
		t.Fatalf("readonly type decision=%s want blocked", d)
	}
	if d, _ := ro.Check("stats", "", 1, false); d != DecisionAllow {
		t.Fatalf("readonly stats decision=%s want allow", d)
	}
	guide := DispatchGate{GuideMode: true}
	if d, _ := guide.Check("open", "notepad", 1, false); d != DecisionBlocked {
		t.Fatalf("guide open decision=%s want blocked", d)
	}
	if TargetFingerprint("Save", "Button", 1, 2, 3, 4, "App") ==
		TargetFingerprint("Delete", "Button", 1, 2, 3, 4, "App") {
		t.Fatal("fingerprints must differ by element identity")
	}
}
