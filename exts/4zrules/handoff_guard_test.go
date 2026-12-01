package rules

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gogopkg "github.com/chainreactors/gogo/v2/pkg"
	sdkgo "github.com/chainreactors/sdk/gogo"
	sdkproton "github.com/chainreactors/sdk/proton"
	sdkzombie "github.com/chainreactors/sdk/zombie"
	spraypkg "github.com/chainreactors/spray/pkg"
	"github.com/chainreactors/utils/parsers"
)

// A consumer that did not take a change is visible in the state file, the
// put verdict does not claim "applied", and the next idle pass retries it.
func TestHandoffFailureIsRecordedAndRetried(t *testing.T) {
	dir := t.TempDir()
	set := engines(t)
	set.Gogo = &sdkgo.Engine{}
	set.Zombie = &sdkzombie.Engine{}

	oldFingers, oldPOCs, oldZombie := handoffGogoFingers, handoffGogoPOCs, handoffZombie
	handoffGogoFingers = func(*sdkgo.Engine) error { return errors.New("finger hand-off failed") }
	handoffGogoPOCs = func(*sdkgo.Engine) error { return nil }
	handoffZombie = func(*sdkzombie.Engine, context.Context) error { return nil }

	brick, _ := newBrickWithSet(t, dir, set)
	// The watch goroutine reads these variables under the brick lock; stop it
	// before the test restores them.
	t.Cleanup(func() {
		_ = brick.Close(context.Background())
		handoffGogoFingers, handoffGogoPOCs, handoffZombie = oldFingers, oldPOCs, oldZombie
	})

	write(t, dir, "fingers/custom/handoff.yaml", fingerNamed("handoff-finger", "handoff-marker"))
	state := brick.Refresh(context.Background())
	handoff, ok := state.Handoffs[handoffGogoFingersKey]
	if !ok || handoff.Error == "" || handoff.At.IsZero() {
		t.Fatalf("the failed hand-off is not in the state: %+v", state.Handoffs)
	}
	if _, ok := state.Handoffs[handoffGogoPOCsKey]; ok {
		t.Fatalf("a successful hand-off was recorded: %+v", state.Handoffs)
	}

	verdict, err := brick.Put(context.Background(), kindFingers, "handoff-two",
		[]byte(fingerNamed("handoff-two", "handoff-marker-two")), nil)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if verdict.State != stateHandoffPending || !strings.Contains(verdict.Reason, handoffGogoFingersKey) {
		t.Fatalf("the put verdict = %+v; want handoff_pending naming the engine", verdict)
	}

	// Cancel the failure: the next idle pass retries and clears it even
	// though the directory signature did not change. The swap is under the
	// brick lock the watch goroutine also holds while it reads the variable.
	brick.mu.Lock()
	handoffGogoFingers = func(*sdkgo.Engine) error { return nil }
	// The failure scheduled a retry delay; the test forces the retry now.
	brick.handoffRetryAt = time.Time{}
	brick.mu.Unlock()
	state = brick.Refresh(context.Background())
	if len(state.Handoffs) != 0 {
		t.Fatalf("the retry did not clear the hand-off: %+v", state.Handoffs)
	}
}

// An instance file larger than the generated-file limit is marked failed and
// never read.
func TestOversizedInstanceFileIsMarkedAndNotRead(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	full := filepath.Join(dir, "fingers", "gen", "huge.yaml")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(MaxGeneratedFileSize + 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	state := brick.Refresh(context.Background())
	record, ok := stateFile(state, "fingers/gen/huge.yaml")
	if !ok {
		t.Fatalf("the oversized file has no record: %+v", state.Files)
	}
	if record.State != stateFailed || !strings.Contains(record.Reason, "16 MiB") {
		t.Fatalf("the oversized file record = %+v; want failed with the size", record)
	}
}

// A symbolic link in a generated directory is refused by the runtime writes
// and by the directory traversal.
func TestSymlinkedGeneratedDirectoryIsRefused(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	if err := os.MkdirAll(filepath.Join(dir, "spray-rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "spray-rules", "gen")); err != nil {
		t.Fatal(err)
	}
	if _, err := brick.Put(context.Background(), kindSprayRules, "escape", []byte("$h"), nil); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("put through a symlinked gen = %v", err)
	}
	if _, err := brick.Remove(context.Background(), kindSprayRules, "escape"); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("remove through a symlinked gen = %v", err)
	}
	state := brick.Refresh(context.Background())
	if !strings.Contains(state.Error, "symbolic link") {
		t.Fatalf("the traversal accepted the symlink: %+v", state)
	}
}

// A scan in flight sets pending; when it ends and the retry succeeds the flag
// must clear, so the next put is not answered "a scan is running".
func TestPendingClearsAfterTheScanAndTheHandoffRetry(t *testing.T) {
	dir := t.TempDir()
	set := engines(t)
	set.Gogo = &sdkgo.Engine{}
	set.Zombie = &sdkzombie.Engine{}
	oldFingers, oldPOCs, oldZombie := handoffGogoFingers, handoffGogoPOCs, handoffZombie
	handoffGogoFingers = func(*sdkgo.Engine) error { return errors.New("finger hand-off failed") }
	handoffGogoPOCs = func(*sdkgo.Engine) error { return nil }
	handoffZombie = func(*sdkzombie.Engine, context.Context) error { return nil }
	brick, _ := newBrickWithSet(t, dir, set)
	t.Cleanup(func() {
		_ = brick.Close(context.Background())
		handoffGogoFingers, handoffGogoPOCs, handoffZombie = oldFingers, oldPOCs, oldZombie
	})

	write(t, dir, "fingers/custom/pending.yaml", fingerNamed("pending-finger", "pending-marker"))
	state := brick.Refresh(context.Background())
	if state.Pending || len(state.Handoffs) == 0 {
		t.Fatalf("the first pass = pending %v handoffs %+v; want the failure recorded", state.Pending, state.Handoffs)
	}
	brick.mu.Lock()
	brick.inflight["test-scan"] = struct{}{}
	brick.mu.Unlock()
	state = brick.Refresh(context.Background())
	if !state.Pending {
		t.Fatalf("a scan in flight did not set pending: %+v", state)
	}

	// The scan ends and the consumer accepts the change on the retry.
	brick.mu.Lock()
	delete(brick.inflight, "test-scan")
	brick.handoffRetryAt = time.Time{}
	handoffGogoFingers = func(*sdkgo.Engine) error { return nil }
	brick.mu.Unlock()
	state = brick.Refresh(context.Background())
	if state.Pending || len(state.Handoffs) != 0 {
		t.Fatalf("after the retry = pending %v handoffs %+v; want both clear", state.Pending, state.Handoffs)
	}
	verdict, err := brick.Put(context.Background(), kindDicts, "after-pending", []byte("one\n"), nil)
	if err != nil || verdict.State != stateApplied {
		t.Fatalf("put after the retry = %+v, %v; want applied", verdict, err)
	}
}

// A failing hand-off retries on a delay, not once per tick, and a repeated
// identical failure does not rewrite the state file.
func TestHandoffRetryBacksOffAndDoesNotRewriteState(t *testing.T) {
	oldInterval := handoffRetryInterval
	handoffRetryInterval = time.Hour
	dir := t.TempDir()
	set := engines(t)
	set.Gogo = &sdkgo.Engine{}
	set.Zombie = &sdkzombie.Engine{}
	oldFingers, oldPOCs, oldZombie := handoffGogoFingers, handoffGogoPOCs, handoffZombie
	calls := 0
	handoffGogoFingers = func(*sdkgo.Engine) error { calls++; return errors.New("finger hand-off failed") }
	handoffGogoPOCs = func(*sdkgo.Engine) error { return nil }
	handoffZombie = func(*sdkzombie.Engine, context.Context) error { return nil }
	brick, _ := newBrickWithSet(t, dir, set)
	t.Cleanup(func() {
		_ = brick.Close(context.Background())
		handoffGogoFingers, handoffGogoPOCs, handoffZombie = oldFingers, oldPOCs, oldZombie
		handoffRetryInterval = oldInterval
	})

	write(t, dir, "fingers/custom/backoff.yaml", fingerNamed("backoff-finger", "backoff-marker"))
	brick.Refresh(context.Background())
	if calls != 1 {
		t.Fatalf("the first failure attempted %d hand-offs, want 1", calls)
	}
	before := readState(t, dir).UpdatedAt
	// Inside the backoff window the retry is skipped and the state is not
	// rewritten.
	brick.Refresh(context.Background())
	if calls != 1 {
		t.Fatalf("the retry ran inside the backoff window: %d calls", calls)
	}
	if after := readState(t, dir).UpdatedAt; !after.Equal(before) {
		t.Fatalf("the state was rewritten without a change: %v -> %v", before, after)
	}
	// A forced retry that fails the same way is also not written again.
	brick.mu.Lock()
	brick.handoffRetryAt = time.Time{}
	brick.mu.Unlock()
	brick.Refresh(context.Background())
	if calls != 2 {
		t.Fatalf("the forced retry did not run: %d calls", calls)
	}
	if after := readState(t, dir).UpdatedAt; !after.Equal(before) {
		t.Fatalf("an identical failure rewrote the state: %v -> %v", before, after)
	}
	// The success clears the entry and writes the state once.
	brick.mu.Lock()
	brick.handoffRetryAt = time.Time{}
	handoffGogoFingers = func(*sdkgo.Engine) error { return nil }
	brick.mu.Unlock()
	state := brick.Refresh(context.Background())
	if len(state.Handoffs) != 0 {
		t.Fatalf("the successful retry did not clear the hand-off: %+v", state.Handoffs)
	}
	if after := readState(t, dir).UpdatedAt; !after.After(before) {
		t.Fatalf("the success did not rewrite the state: %v -> %v", before, after)
	}
}

// A rewrite over the size limit is refused like any other bad rewrite: the
// version that was running stays in the engines.
func TestOversizedRewriteKeepsThePreviousVersion(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() { spraypkg.RemoveInstanceDict("huge") })
	write(t, dir, "dicts/huge.txt", "keep-me\n")
	if state := brick.Refresh(context.Background()); file(t, state, "dicts/huge.txt").State != stateApplied {
		t.Fatalf("the first dictionary was not applied")
	}
	full := filepath.Join(dir, "dicts", "huge.txt")
	if err := os.Truncate(full, MaxGeneratedFileSize+1); err != nil {
		t.Fatal(err)
	}
	state := brick.Refresh(context.Background())
	record := file(t, state, "dicts/huge.txt")
	if record.State != stateFailed || !strings.Contains(record.Reason, "16 MiB") || !strings.Contains(record.Reason, keepsPrevious) {
		t.Fatalf("the oversized rewrite record = %+v; want failed with the size and the previous version", record)
	}
	if words := spraypkg.InstanceDicts()["huge"]; len(words) != 1 || words[0] != "keep-me" {
		t.Fatalf("the oversized rewrite replaced the running dictionary: %v", words)
	}
}

// Removing a generated fingerprint whose hand-off failed does not claim
// "applied: removed".
func TestRemoveReportsHandoffPending(t *testing.T) {
	dir := t.TempDir()
	set := engines(t)
	set.Gogo = &sdkgo.Engine{}
	set.Zombie = &sdkzombie.Engine{}
	oldFingers, oldPOCs, oldZombie := handoffGogoFingers, handoffGogoPOCs, handoffZombie
	handoffGogoFingers = func(*sdkgo.Engine) error { return errors.New("finger hand-off failed") }
	handoffGogoPOCs = func(*sdkgo.Engine) error { return nil }
	handoffZombie = func(*sdkzombie.Engine, context.Context) error { return nil }
	brick, _ := newBrickWithSet(t, dir, set)
	t.Cleanup(func() {
		_ = brick.Close(context.Background())
		handoffGogoFingers, handoffGogoPOCs, handoffZombie = oldFingers, oldPOCs, oldZombie
	})

	verdict, err := brick.Put(context.Background(), kindFingers, "rm-finger",
		[]byte(fingerNamed("rm-finger", "rm-marker")), nil)
	if err != nil || verdict.State != stateHandoffPending {
		t.Fatalf("put = %+v, %v; want handoff_pending", verdict, err)
	}
	verdict, err = brick.Remove(context.Background(), kindFingers, "rm-finger")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if verdict.State != stateHandoffPending || !strings.Contains(verdict.Reason, "removed") ||
		!strings.Contains(verdict.Reason, handoffGogoFingersKey) {
		t.Fatalf("remove verdict = %+v; want handoff_pending naming the engine and the removal", verdict)
	}
}

// The extract kind's gogo consumer fails after the spray layer took the doc:
// the spray layer is rolled back and the file is refused.
func TestExtractSecondConsumerFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	old := addGogoExtract
	addGogoExtract = func(*parsers.Extractor) error { return errors.New("gogo extract failed") }
	t.Cleanup(func() {
		addGogoExtract = old
		spraypkg.SetInstanceExtracts(nil)
		gogopkg.SetInstanceExtracts(nil)
	})
	verdict, err := brick.Put(context.Background(), kindExtract, "fail-extract",
		[]byte("- name: fail-extract\n  regexps:\n    - fail-[0-9]+\n"), nil)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if verdict.State != stateFailed || !strings.Contains(verdict.Reason, "gogo extract") {
		t.Fatalf("verdict = %+v; want failed with the gogo reason", verdict)
	}
	if _, ok := spraypkg.InstanceExtracts()["fail-extract"]; ok {
		t.Fatal("the spray layer kept the extract after the gogo consumer failed")
	}
	if extractorNamed(gogopkg.InstanceExtracts(), "fail-extract") {
		t.Fatal("the gogo layer kept the extract after its own failure")
	}
}

// The proton/keys spray consumer fails after the sdk layer took the template:
// the sdk layer is rolled back and the file is refused.
func TestProtonKeysSecondConsumerFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	old := addSprayProton
	addSprayProton = func(string, string, []byte) error { return errors.New("spray proton failed") }
	t.Cleanup(func() {
		addSprayProton = old
		sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil)
		spraypkg.SetInstanceProtons(spraypkg.ProtonKindFoundKeys, nil)
	})
	verdict, err := brick.Put(context.Background(), kindProtonKeys, "fail-key",
		[]byte(protonDoc("fail-key", "fail-marker")), nil)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if verdict.State != stateFailed || !strings.Contains(verdict.Reason, "spray proton") {
		t.Fatalf("verdict = %+v; want failed with the spray reason", verdict)
	}
	if _, ok := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["fail-key"]; ok {
		t.Fatal("the sdk layer kept the template after the spray consumer failed")
	}
	if _, ok := spraypkg.InstanceProtons(spraypkg.ProtonKindFoundKeys)["fail-key"]; ok {
		t.Fatal("the spray layer kept the template after its own failure")
	}
}

// A generated proton template the library rejects (or that does not parse)
// leaves the previous version running.
func TestABadGeneratedRewriteKeepsThePreviousVersion(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() {
		sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil)
		spraypkg.SetInstanceProtons(spraypkg.ProtonKindFoundKeys, nil)
	})
	good := []byte(protonDoc("keep-key", "keep-marker"))
	if verdict, err := brick.Put(context.Background(), kindProtonKeys, "keep-key", good, nil); err != nil || verdict.State != stateApplied {
		t.Fatalf("the first template = %+v, %v; want applied", verdict, err)
	}
	// The library refuses a template with no file request.
	verdict, err := brick.Put(context.Background(), kindProtonKeys, "keep-key",
		[]byte("id: keep-key\ninfo:\n  name: Keep\n  severity: info\n"), nil)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if verdict.State != stateFailed || !strings.Contains(verdict.Reason, keepsPrevious) {
		t.Fatalf("library refusal verdict = %+v; want failed with the previous version", verdict)
	}
	if got := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["keep-key"]; got == nil || !bytes.Contains(got, []byte("keep-marker")) {
		t.Fatalf("the previous template is not running after the library refusal: %q", got)
	}
	// A file that does not parse is refused the same way.
	verdict, err = brick.Put(context.Background(), kindProtonKeys, "keep-key", []byte("id: [\n"), nil)
	if err != nil {
		t.Fatalf("put bad yaml: %v", err)
	}
	if verdict.State != stateFailed || !strings.Contains(verdict.Reason, keepsPrevious) {
		t.Fatalf("parse refusal verdict = %+v; want failed with the previous version", verdict)
	}
	if got := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["keep-key"]; got == nil || !bytes.Contains(got, []byte("keep-marker")) {
		t.Fatalf("the previous template is not running after the parse refusal: %q", got)
	}
}

// The symlink guard covers the proton route gen and the kind directory
// itself, not only <kind>/gen.
func TestSymlinkedProtonRouteAndKindDirectoryAreRefused(t *testing.T) {
	outside := t.TempDir()

	protonDir := t.TempDir()
	protonBrick, _ := newBrickWithSet(t, protonDir, sprayFamilyEngines(t))
	if err := os.MkdirAll(filepath.Join(protonDir, "proton", "keys"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(protonDir, "proton", "keys", "gen")); err != nil {
		t.Fatal(err)
	}
	if _, err := protonBrick.Put(context.Background(), kindProtonKeys, "escape",
		[]byte(protonDoc("escape", "escape-marker")), nil); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("put through a symlinked proton route gen = %v", err)
	}
	if state := protonBrick.Refresh(context.Background()); !strings.Contains(state.Error, "symbolic link") {
		t.Fatalf("the traversal accepted the proton route symlink: %+v", state)
	}

	kindDir := t.TempDir()
	kindBrick, _ := newBrickWithSet(t, kindDir, sprayFamilyEngines(t))
	if err := os.Symlink(outside, filepath.Join(kindDir, "spray-rules")); err != nil {
		t.Fatal(err)
	}
	if _, err := kindBrick.Put(context.Background(), kindSprayRules, "escape", []byte("$h"), nil); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("put through a symlinked kind directory = %v", err)
	}
	if state := kindBrick.Refresh(context.Background()); !strings.Contains(state.Error, "symbolic link") {
		t.Fatalf("the traversal accepted the kind directory symlink: %+v", state)
	}
}

func stateFile(state State, path string) (FileState, bool) {
	for _, file := range state.Files {
		if file.Path == path {
			return file, true
		}
	}
	return FileState{}, false
}
