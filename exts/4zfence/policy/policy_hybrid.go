package policy

import (
	"context"
	"errors"
	"fmt"

	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	guardrail "github.com/chainreactors/cyber/exts/guardrail"
	"google.golang.org/protobuf/proto"
)

// confidencePolicy is an optional Policy capability. A policy that can express
// its own confidence lets hybrid recognize an on_error decision (negative
// confidence) and keep it final instead of escalating it.
type confidencePolicy interface {
	Policy
	CheckWithConfidence(context.Context, toolhooks.CallEvent) (*guardrail.Decision, float64, error)
}

// hitConfidencePolicy is the hit-context variant of the confidence seam: it
// pairs the fence's matched-row context with the model's own confidence, so
// hybrid keeps an on_error answer final during a review-row judgment too.
type hitConfidencePolicy interface {
	Policy
	CheckHitWithConfidence(context.Context, toolhooks.CallEvent, string) (*guardrail.Decision, float64, error)
}

// hybridPolicy runs the cheap LLM judge first and spends a JEV review only for
// an explicit REVIEW decision. Low-confidence or uncalibrated answers are
// already mapped to ALLOW by the LLM policy's uncertainty-is-allow rule, so they
// never trigger JEV. It is the same Policy interface, so the runtime and
// configuration remain provider-agnostic. Both stages are injected, which keeps
// hybrid tests independent of any real provider.
type hybridPolicy struct {
	llm Policy
	jev Policy
}

func newHybridPolicy(llm, jev Policy) *hybridPolicy {
	return &hybridPolicy{llm: llm, jev: jev}
}

// Check implements the documented escalation table: ALLOW and BLOCK from the
// LLM are final, and only an explicit REVIEW is confirmed by JEV. The JEV
// decision maps straight through: record permits execution, block denies it,
// review reaches the human (or auto-mode rejection).
func (h *hybridPolicy) Check(ctx context.Context, ev toolhooks.CallEvent) (*guardrail.Decision, error) {
	return h.check(ctx, ev, "")
}

// CheckHit implements HitContextPolicy: the LLM stage judges with the fence's
// matched-row context, and an explicit REVIEW still escalates to JEV — which
// also receives the hit when it carries the capability. The escalation table
// is Check's.
func (h *hybridPolicy) CheckHit(ctx context.Context, ev toolhooks.CallEvent, hit string) (*guardrail.Decision, error) {
	return h.check(ctx, ev, hit)
}

// check is Check with an optional fence hit context passed down both stages.
func (h *hybridPolicy) check(ctx context.Context, ev toolhooks.CallEvent, hit string) (*guardrail.Decision, error) {
	llmDecision, confidence, err := hybridLLMDecision(h.llm, ctx, ev, hit)
	if err != nil {
		return nil, err
	}
	// A negative confidence means the LLM stage answered through its on_error
	// policy (allow/review/block). That decision is already the operator's
	// failure policy, so hybrid must not override it with a JEV review.
	if confidence < 0 {
		return llmDecision, nil
	}
	if llmDecision.Action != guardrail.Action_ACTION_REVIEW {
		return llmDecision, nil
	}
	reviewed, err := hybridJEVDecision(h.jev, ctx, ev, hit)
	if err != nil {
		return nil, err
	}
	if reviewed == nil {
		return nil, errors.New("JEV review returned no decision")
	}
	out := proto.Clone(reviewed).(*guardrail.Decision)
	out.Reason = fmt.Sprintf("%s\nHybrid JEV review (explicit REVIEW): %s", llmDecision.Reason, reviewed.Reason)
	return out, nil
}

// Confirm has no second stage: hybrid already escalated to JEV inside Check, so
// auto mode keeps the combined verdict instead of calling the providers again.
func (h *hybridPolicy) Confirm(context.Context, toolhooks.CallEvent) (*guardrail.Decision, error) {
	return nil, ErrNoConsequence
}

func hybridLLMDecision(llm Policy, ctx context.Context, ev toolhooks.CallEvent, hit string) (*guardrail.Decision, float64, error) {
	if hitConfidence, ok := llm.(hitConfidencePolicy); ok && hit != "" {
		return hitConfidence.CheckHitWithConfidence(ctx, ev, hit)
	}
	if hitPolicy, ok := llm.(HitContextPolicy); ok && hit != "" {
		decision, err := hitPolicy.CheckHit(ctx, ev, hit)
		return decision, 1, err
	}
	if policy, ok := llm.(confidencePolicy); ok {
		return policy.CheckWithConfidence(ctx, ev)
	}
	decision, err := llm.Check(ctx, ev)
	if err != nil {
		return nil, 0, err
	}
	return decision, 1, nil
}

// hybridJEVDecision asks the escalation stage, passing the fence's hit
// context when the JEV policy carries the capability.
func hybridJEVDecision(jev Policy, ctx context.Context, ev toolhooks.CallEvent, hit string) (*guardrail.Decision, error) {
	if hitPolicy, ok := jev.(HitContextPolicy); ok && hit != "" {
		return hitPolicy.CheckHit(ctx, ev, hit)
	}
	return jev.Check(ctx, ev)
}
