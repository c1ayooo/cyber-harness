package fence

// The judge's mode is the one admission knob a runtime switch may reinstall
// (the guardrail mode live switch): scope, prefixes and shadow stay
// load-time-fixed. The switch's whole point is the behavioral flip — auto
// denies a risky judgment outright, the same judgment under safe holds for a
// human — so these tests pin the behavior, not the field write.

import (
	"errors"
	"testing"
	"time"

	"github.com/chainreactors/cyber/core/operation"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	fenceconfig "github.com/chainreactors/cyber/exts/4zfence/config"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
)

func TestSetModeReinstallsTheJudgeLive(t *testing.T) {
	judge := &scriptedJudge{check: fixedDecision(guardrailext.Action_ACTION_REVIEW, "risky")}
	e, rt, registry, _ := judgeFixture(t, fenceconfig.Config{Mode: "auto"}, judge)
	run, executed := executionCounter()
	// Auto denies the risky judgment outright; the tool never runs.
	if _, err := toolhooks.Execute(judgeCallContext(), registry, "bash", `{"command":"id"}`, run); !errors.Is(err, operation.ErrDenied) {
		t.Fatalf("auto mode did not deny the risky call: %v", err)
	}
	if executed.Load() != 0 {
		t.Fatalf("denied call executed %d times", executed.Load())
	}
	// The live switch installs safe: the same judgment now holds for a human.
	if err := e.SetMode(string(guardrailext.ModeSafe)); err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := toolhooks.Execute(judgeCallContext(), registry, "bash", `{"command":"id"}`, run)
		done <- err
	}()
	var pending bool
	for i := 0; i < 200 && !pending; i++ {
		if len(rt.Pending("session")) > 0 {
			pending = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !pending {
		t.Fatal("safe mode did not hold the risky call for review")
	}
	if err := rt.Resolve(judgeCallContext(), rt.Pending("session")[0].Operation.OperationId, true); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || executed.Load() != 1 {
		t.Fatalf("approved call: err=%v executions=%d", err, executed.Load())
	}
	// Back to auto: the same judgment denies again.
	if err := e.SetMode(string(guardrailext.ModeAuto)); err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	if _, err := toolhooks.Execute(judgeCallContext(), registry, "bash", `{"command":"id"}`, run); !errors.Is(err, operation.ErrDenied) {
		t.Fatalf("auto mode did not deny after switching back: %v", err)
	}
	if executed.Load() != 1 {
		t.Fatalf("denied call executed %d times", executed.Load())
	}
}

func TestSetModeRejectsUnknownValues(t *testing.T) {
	judge := &scriptedJudge{check: fixedDecision(guardrailext.Action_ACTION_REVIEW, "risky")}
	e, _, _, _ := judgeFixture(t, fenceconfig.Config{Mode: "auto"}, judge)
	for _, mode := range []string{"", "bogus", "SAFE"} {
		if err := e.SetMode(mode); err == nil {
			t.Fatalf("SetMode(%q) accepted an unknown mode", mode)
		}
	}
}
