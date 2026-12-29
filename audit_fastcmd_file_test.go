package main

import (
	"strings"
	"testing"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/fastcmd"
	"orbital-agent/internal/security"
	"orbital-agent/internal/uploads"
)

// Sensitive fastcmd type: approval step carries Text (not Target),
// so ValidateStep/ExecuteStep type the exact approved text.
func TestAuditFastcmdTypeTextField(t *testing.T) {
	cfg := config.Config{Language: "en"}
	resp := approvalReply(cfg, "type", "password: hunter2", "Type sensitive text")
	if resp.PendingConfirm == nil || resp.PendingConfirm.Text != "password: hunter2" || resp.PendingConfirm.Target != "" {
		t.Fatalf("type approval step must carry Text: %+v", resp.PendingConfirm)
	}
	if err := brain.ValidateStep(*resp.PendingConfirm); err != nil {
		t.Fatalf("type approval step must validate: %v", err)
	}
}

// Ask-every-time and DualCheck gate fast commands; workflow delete
// always approves; double/right click guard flags unidentified
// targets under DualCheck.
func TestAuditFastcmdGate(t *testing.T) {
	a := &app{approvals: security.NewApprovals()}
	ask := config.Config{Language: "en", SafetyLevel: "ask", SafeMode: true}
	for _, cmd := range []fastcmd.Cmd{
		{Kind: fastcmd.KindScroll, Amount: 100},
		{Kind: fastcmd.KindType, Arg: "hello"},
		{Kind: fastcmd.KindOpenFolder, Arg: "downloads"},
	} {
		if g := a.fastGate(cmd, ask); g.needs {
			t.Errorf("ordinary %s must never ask, any mode", cmd.Kind)
		}
	}
	if g := a.fastGate(fastcmd.Cmd{Kind: fastcmd.KindSaveWorkflow, Arg: "demo", Steps: []string{"scroll down"}}, ask); !g.needs {
		t.Error("ask-every-time must gate save workflow (tier2)")
	}
	if g := a.fastGate(fastcmd.Cmd{Kind: fastcmd.KindListWorkflows}, ask); g.needs {
		t.Error("read-only list workflows must not ask")
	}
	dual := config.Config{Language: "en", DualCheck: true}
	if g := a.fastGate(fastcmd.Cmd{Kind: fastcmd.KindPress, Arg: "shift+delete"}, dual); !g.needs {
		t.Error("dual must gate destructive press")
	}
	if g := a.fastGate(fastcmd.Cmd{Kind: fastcmd.KindDoubleClick}, dual); g.needs {
		t.Error("ordinary double click must not ask")
	}
	if g := a.fastGate(fastcmd.Cmd{Kind: fastcmd.KindRightClick}, dual); g.needs {
		t.Error("ordinary right click must not ask")
	}
	plain := config.Config{Language: "en"}
	if g := a.fastGate(fastcmd.Cmd{Kind: fastcmd.KindDeleteWorkflow, Arg: "demo"}, plain); !g.needs || g.tier != 3 {
		t.Error("workflow delete must always approve at tier 3")
	}
}

// Workflow failure reports done/failed/remaining; a step needing
// approval notes the remaining steps.
func TestAuditWorkflowFailureRemaining(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := &app{approvals: security.NewApprovals(), eng: brain.New()}
	cfg := config.Config{Language: "en", DualCheck: true}
	if err := workflowStore().Save("demo", []string{"scroll down", "press delete", "scroll up"}); err != nil {
		t.Fatal(err)
	}
	resp, handled := a.tryFastCommand("run workflow demo", cfg)
	if !handled || !resp.NeedsApproval {
		t.Fatalf("workflow delete step must pause for approval: %+v", resp)
	}
	if !strings.Contains(resp.Reply, "Remaining workflow steps") || !strings.Contains(resp.Reply, "scroll up") {
		t.Fatalf("approval must note remaining steps: %q", resp.Reply)
	}
	fail := workflowFail(cfg, "demo", []string{"scroll down"}, "press delete", "boom", []string{"scroll up"})
	if !strings.Contains(fail.Reply, "Done before: scroll down") ||
		!strings.Contains(fail.Reply, "Remaining steps not run: scroll up") {
		t.Fatalf("failure must report done/remaining: %q", fail.Reply)
	}
	// Approving continues the workflow to completion.
	out := a.approvals.DecideOutcome(resp.ApprovalID, true)
	if out.Outcome != "executed" || !strings.Contains(out.Message, "done (3 steps)") {
		t.Fatalf("approved workflow must continue remaining steps: %+v", out)
	}
}

func auditAppWithFile(t *testing.T, name, kind string) (*app, []uploads.Meta) {
	t.Helper()
	dir := t.TempDir()
	store := config.NewStoreAt(dir)
	a := &app{store: store, approvals: security.NewApprovals(), eng: brain.New()}
	m, err := a.uploadStore().Save(name, strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	m.Kind = kind
	return a, []uploads.Meta{m}
}

// File delete/open: question and modes block, delete always
// approves, program open approves, approval closure deletes.
func TestAuditFileDeleteOpen(t *testing.T) {
	a, ms := auditAppWithFile(t, "notes.txt", "text")
	cfg := config.Config{Language: "en"}
	if resp, _ := a.fileBrainReply("should I delete this file?", ms, cfg); resp.NeedsApproval ||
		!strings.Contains(resp.Reply, "did not delete") {
		t.Fatalf("question must not delete: %+v", resp)
	}
	if _, ok := a.uploadStore().Get(ms[0].ID); !ok {
		t.Fatal("question deleted the file")
	}
	ro := cfg
	ro.ControlMode = "readonly"
	if resp, _ := a.fileBrainReply("delete the attached file", ms, ro); resp.NeedsApproval ||
		!strings.Contains(resp.Reply, "Read-only") {
		t.Fatalf("readonly must block delete: %+v", resp)
	}
	resp, _ := a.fileBrainReply("delete the attached file", ms, cfg)
	if !resp.NeedsApproval || resp.ApprovalID == "" {
		t.Fatalf("delete must need approval: %+v", resp)
	}
	if _, ok := a.uploadStore().Get(ms[0].ID); !ok {
		t.Fatal("file deleted before approval")
	}
	out := a.approvals.DecideOutcome(resp.ApprovalID, true)
	if out.Outcome != "executed" {
		t.Fatalf("approve delete: %+v", out)
	}
	if _, ok := a.uploadStore().Get(ms[0].ID); ok {
		t.Fatal("approved delete must delete")
	}
	// Program open approves even Safe Mode off / no Ask/Dual.
	a2, ms2 := auditAppWithFile(t, "evil.exe", "program")
	resp, _ = a2.fileBrainReply("open the attached file", ms2, cfg)
	if !resp.NeedsApproval {
		t.Fatalf("program open must need approval: %+v", resp)
	}
	if resp, _ := a2.fileBrainReply("what happens if I open this?", ms2, cfg); resp.NeedsApproval ||
		!strings.Contains(resp.Reply, "did not open") {
		t.Fatalf("question must not open: %+v", resp)
	}
}
