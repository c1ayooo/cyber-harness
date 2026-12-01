package rules

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdkgo "github.com/chainreactors/sdk/gogo"
	sdkzombie "github.com/chainreactors/sdk/zombie"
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
	brick, _ := newBrick(t, dir)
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
	brick, _ := newBrick(t, dir)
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

func stateFile(state State, path string) (FileState, bool) {
	for _, file := range state.Files {
		if file.Path == path {
			return file, true
		}
	}
	return FileState{}, false
}
