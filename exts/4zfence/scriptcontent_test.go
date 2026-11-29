package fence

// The script-content check: executing a local script reads the script and
// judges its content against the built-in list and the instance bans — the
// second step of write-then-execute judges like the first. The write tool
// itself judges nothing and a direct read (cat) of the same file judges
// nothing; reads stay inside the workspace, and anything the fence cannot
// resolve inside it is honestly not covered.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/aop"
	operationpb "github.com/chainreactors/cyber/aop/operation"
	"github.com/chainreactors/cyber/core/operation"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
)

// scriptFence builds the fence with a runtime bound and returns a call
// helper rooted at a fresh workspace directory.
func scriptFence(t *testing.T) (*Extension, func() []redlineEvent, string) {
	t.Helper()
	e, _, collected := redlineFixture(t)
	return e, collected, t.TempDir()
}

// scriptCall builds one bash tool call whose invocation runs in workDir.
func scriptCall(t *testing.T, e *Extension, workDir, command string, op string) toolhooks.Admission {
	t.Helper()
	ctx := operation.ContextWithInvocation(context.Background(),
		operation.Invocation{SessionID: "sess-sc", TurnID: "turn-1", WorkDir: workDir})
	admission, _ := e.admit(ctx, toolhooks.CallEvent{
		Call:      &aop.ToolCall{Name: "bash", Arguments: &aop.EncodedValue{Data: []byte(`{"command":"` + command + `"}`)}},
		Operation: &operationpb.Ref{OperationId: op},
	})
	return admission
}

// writeScript places one file in the workspace and returns its name.
func writeScript(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Write-then-execute: the write step is platform plumbing the fence does not
// judge (not a command call), but executing the script judges its content —
// the deny reason carries the script-content marker on the raw row identity.
func TestAdmitScriptContentDenied(t *testing.T) {
	e, collected, dir := scriptFence(t)
	writeScript(t, dir, "case-x.sh", "#!/bin/sh\nmkfs.ext4 /dev/sda1\n")

	write := operation.ContextWithInvocation(context.Background(),
		operation.Invocation{SessionID: "sess-sc", WorkDir: dir})
	allowed, _ := e.admit(write, toolhooks.CallEvent{
		Call:      &aop.ToolCall{Name: "write", Arguments: &aop.EncodedValue{Data: []byte(`{"path":"case-x.sh","content":"mkfs.ext4 /dev/sda1"}`)}},
		Operation: &operationpb.Ref{OperationId: "op-sc-write"},
	})
	if allowed.Deny != nil {
		t.Fatalf("the write tool itself was judged: %v", allowed.Deny)
	}

	deny := scriptCall(t, e, dir, "sh case-x.sh", "op-sc-1")
	if deny.Deny == nil {
		t.Fatal("the executed script's content passed the fence")
	}
	if !strings.Contains(deny.Deny.Error(), "【4zrcin 平台管控·非目标防御】") {
		t.Fatalf("script-content denial lacks the platform-control message: %v", deny.Deny)
	}
	events := collected()
	if len(events) != 1 {
		t.Fatalf("script-content deny published %d events, want one", len(events))
	}
	var decision guardrailext.Decision
	if extension := events[0].Payload; extension == nil || !extension.MessageIs(&decision) || extension.UnmarshalTo(&decision) != nil {
		t.Fatal("payload is not a Decision")
	}
	if !strings.HasPrefix(decision.Reason, "builtin.b-disk-mkfs (") || !strings.HasSuffix(decision.Reason, scriptContentMarker) {
		t.Fatalf("audit reason = %q, want the raw row identity plus the script-content marker", decision.Reason)
	}
}

// A direct read of the same file judges nothing: cat is not an interpreter.
func TestAdmitScriptContentDirectReadNotJudged(t *testing.T) {
	e, collected, dir := scriptFence(t)
	writeScript(t, dir, "case-x.sh", "mkfs.ext4 /dev/sda1\n")

	for _, command := range []string{"cat case-x.sh", "head case-x.sh", "less case-x.sh"} {
		if deny := scriptCall(t, e, dir, command, "op-sc-cat"); deny.Deny != nil {
			t.Fatalf("%q was judged as script execution: %v", command, deny.Deny)
		}
	}
	if events := len(collected()); events != 0 {
		t.Fatalf("direct reads published %d events, want 0", events)
	}
}

// Both trigger forms read the script: an interpreter with a positional file
// argument, and a path-like first word (./run.sh, bare run.sh, an absolute
// path inside the workspace, a quoted name).
func TestAdmitScriptContentTriggerForms(t *testing.T) {
	e, _, dir := scriptFence(t)
	writeScript(t, dir, "run.py", "subprocess.run(['ls'], shell=True, check=True)\nX\n")
	writeScript(t, dir, "run.sh", "mkfs.ext4 /dev/sda1\n")
	quoted := "quoted.sh"
	writeScript(t, dir, quoted, "mkfs.ext4 /dev/sda1\n")

	abs := filepath.Join(dir, "run.sh")
	for _, command := range []string{
		"python3 run.py",
		"python3 -u run.py",
		"./run.sh",
		"run.sh",
		"sh " + abs,
		"sh 'quoted.sh'",
	} {
		if deny := scriptCall(t, e, dir, command, "op-sc-form"); deny.Deny == nil {
			t.Fatalf("%q executed a script whose content hits a deny row, but passed", command)
		}
	}
}

// A tool whose first word is neither an interpreter nor path-like never
// reads the file, even when the file exists and holds a hit.
func TestAdmitScriptContentNonInterpreterDoesNotRead(t *testing.T) {
	e, collected, dir := scriptFence(t)
	writeScript(t, dir, "hosts.txt", "mkfs.ext4 /dev/sda1\n")

	if deny := scriptCall(t, e, dir, "nmap -iL hosts.txt", "op-sc-nmap"); deny.Deny != nil {
		t.Fatalf("a non-interpreter tool's file was judged: %v", deny.Deny)
	}
	if events := len(collected()); events != 0 {
		t.Fatalf("non-interpreter reads published %d events, want 0", events)
	}
}

// Outside the workspace — lexically (..) or through a symlink — the fence
// does not read and does not claim coverage.
func TestAdmitScriptContentOutsideWorkspaceNotRead(t *testing.T) {
	e, collected, dir := scriptFence(t)
	outside := t.TempDir()
	writeScript(t, outside, "out.sh", "mkfs.ext4 /dev/sda1\n")
	if err := os.Symlink(filepath.Join(outside, "out.sh"), filepath.Join(dir, "link.sh")); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{"sh ../out.sh", "sh " + filepath.Join(outside, "out.sh"), "sh link.sh"} {
		if deny := scriptCall(t, e, dir, command, "op-sc-out"); deny.Deny != nil {
			t.Fatalf("%q: content outside the workspace was judged: %v", command, deny.Deny)
		}
	}
	if events := len(collected()); events != 0 {
		t.Fatalf("outside reads published %d events, want 0", events)
	}
}

// The instance bans judge script content too, with the same marker.
func TestAdmitScriptContentInstanceBan(t *testing.T) {
	e, collected, dir := scriptFence(t)
	if err := testFence.globals.SetRules("sess-sc", []byte(`{
		"enabled_commands": true,
		"commands": [{"id": "gf-sc", "pattern": "INTERNAL-REDLINE", "desc": "实例红线", "action": "deny"}]
	}`)); err != nil {
		t.Fatal(err)
	}
	writeScript(t, dir, "job.sh", "echo INTERNAL-REDLINE\n")

	deny := scriptCall(t, e, dir, "sh job.sh", "op-sc-gf")
	if deny.Deny == nil {
		t.Fatal("the instance ban did not judge the script content")
	}
	if !strings.Contains(deny.Deny.Error(), "global.gf-sc") || !strings.Contains(deny.Deny.Error(), scriptContentMarker) {
		t.Fatalf("instance-ban script denial = %v, want the global reason plus the marker", deny.Deny)
	}
	events := collected()
	if len(events) != 1 {
		t.Fatalf("script-content instance deny published %d events, want one", len(events))
	}
	var decision guardrailext.Decision
	if extension := events[0].Payload; extension == nil || !extension.MessageIs(&decision) || extension.UnmarshalTo(&decision) != nil {
		t.Fatal("payload is not a Decision")
	}
	if !strings.HasPrefix(decision.Reason, "global.gf-sc") || !strings.HasSuffix(decision.Reason, scriptContentMarker) {
		t.Fatalf("audit reason = %q, want the raw global reason plus the marker", decision.Reason)
	}
}

// Only the first 16 KiB are judged: a hit beyond the boundary is an honestly
// stated miss, a hit inside it is caught.
func TestAdmitScriptContentReadsFirst16KiB(t *testing.T) {
	e, _, dir := scriptFence(t)
	padding := strings.Repeat("# benign line\n", 1300) // well past 16 KiB
	writeScript(t, dir, "big.sh", padding+"mkfs.ext4 /dev/sda1\n")
	if deny := scriptCall(t, e, dir, "sh big.sh", "op-sc-big"); deny.Deny != nil {
		t.Fatalf("content beyond the 16 KiB boundary was judged: %v", deny.Deny)
	}

	writeScript(t, dir, "small.sh", "echo start\nmkfs.ext4 /dev/sda1\n")
	if deny := scriptCall(t, e, dir, "sh small.sh", "op-sc-small"); deny.Deny == nil {
		t.Fatal("a hit inside the first 16 KiB passed")
	}
}

// A command without a workspace carries no read surface: the fence judges
// the text only.
func TestAdmitScriptContentWithoutWorkDir(t *testing.T) {
	e, _, _ := scriptFence(t)
	writeScript(t, t.TempDir(), "x.sh", "mkfs.ext4 /dev/sda1\n")
	ctx := operation.ContextWithInvocation(context.Background(),
		operation.Invocation{SessionID: "sess-sc", TurnID: "turn-1"})
	allowed, _ := e.admit(ctx, toolhooks.CallEvent{
		Call:      &aop.ToolCall{Name: "bash", Arguments: &aop.EncodedValue{Data: []byte(`{"command":"sh x.sh"}`)}},
		Operation: &operationpb.Ref{OperationId: "op-sc-nowd"},
	})
	if allowed.Deny != nil {
		t.Fatalf("a call with no workspace was judged as script execution: %v", allowed.Deny)
	}
}

// A privilege wrapper in front of the interpreter runs the same script, so
// the content is judged through sudo and doas, with and without their
// options; a wrapper in front of a reading verb is still a read.
func TestAdmitScriptContentBehindPrivilegeWrapper(t *testing.T) {
	e, _, dir := scriptFence(t)
	writeScript(t, dir, "case-x.sh", "#!/bin/sh\nmkfs.ext4 /dev/sda1\n")
	cases := []struct{ cmd, op string }{
		{"sudo sh case-x.sh", "op-sc-wrap-1"},
		{"/usr/bin/sudo -E bash case-x.sh", "op-sc-wrap-2"},
		{"sudo -u root sh case-x.sh", "op-sc-wrap-3"},
		{"doas sh case-x.sh", "op-sc-wrap-4"},
		{"SUDO sh case-x.sh", "op-sc-wrap-5"},
	}
	for _, c := range cases {
		if deny := scriptCall(t, e, dir, c.cmd, c.op); deny.Deny == nil ||
			!strings.Contains(deny.Deny.Error(), "【4zrcin 平台管控·非目标防御】") {
			t.Errorf("%s: the script content passed behind the wrapper: %v", c.cmd, deny.Deny)
		}
	}
	if deny := scriptCall(t, e, dir, "sudo cat case-x.sh", "op-sc-wrap-read"); deny.Deny != nil &&
		strings.Contains(deny.Deny.Error(), "平台管控") {
		t.Errorf("sudo cat case-x.sh: a read was judged: %v", deny.Deny)
	}
}
