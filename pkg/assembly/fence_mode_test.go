package assembly

// The guardrail mode live switch: the operator's interaction mode is written
// on the guardrail section (the approval queue's own field), so the judge a
// composition builds must seed its mode from there when the fence section
// carries none — otherwise a switched mode silently reverts on the next
// profile build. A fence section that names its own mode stays the more
// specific spelling and wins.

import (
	"context"
	"testing"

	fenceconfig "github.com/chainreactors/cyber/exts/4zfence/config"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
)

func TestJudgeModeSeedsFromApprovalSection(t *testing.T) {
	if got := judgeMode(fenceconfig.Config{}, guardrailext.Config{Mode: guardrailext.ModeSafe}); got != string(guardrailext.ModeSafe) {
		t.Fatalf("judge mode = %q, want the approval section's safe", got)
	}
	if got := judgeMode(fenceconfig.Config{Mode: "auto"}, guardrailext.Config{Mode: guardrailext.ModeSafe}); got != "auto" {
		t.Fatalf("the fence section's own mode must win, got %q", got)
	}
	if got := judgeMode(fenceconfig.Config{}, guardrailext.Config{}); got != "" {
		t.Fatalf("no mode anywhere: the default stays empty (fenceconfig applies it), got %q", got)
	}
}

// The profile's live switch reaches both halves a composition actually judges
// with: the fence's judge and the guardrail runtime's approval queue. An
// unknown mode must be refused by the fence's validation before anything
// flips.
func TestSetGuardrailModeSwitchesTheLiveJudge(t *testing.T) {
	p, err := buildCyberScanProfile(minimalConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	if err := p.SetGuardrailMode("safe"); err != nil {
		t.Fatalf("SetGuardrailMode(safe): %v", err)
	}
	if err := p.SetGuardrailMode("junk"); err == nil {
		t.Fatal("SetGuardrailMode accepted an unknown mode")
	}
	if err := p.SetGuardrailMode("auto"); err != nil {
		t.Fatalf("SetGuardrailMode(auto): %v", err)
	}
}
