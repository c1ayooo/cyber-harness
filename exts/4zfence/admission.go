package fence

// The fence's own tool admission (4zdesign/19 P1-4): the built-in
// non-executable list and the instance fence red lines judge on a tool.before
// hook registered ahead of the guardrail extension, so a red line denies —
// or holds on the ordinary approval lifecycle via guardrail's SubmitReview
// seam (G3) — before any policy concern, and no provider state can suppress
// the built-in list. The guardrail runtime keeps its policy providers (JEV, LLM,
// hybrid) as the approval queue; the two judges compose through the veto
// reducer (first deny wins) and never import each other's admission logic.
//
// The guardrail runtime reaches this extension through Bind, called by a
// one-line composition hook after both extensions load (fence must subscribe
// before guardrail, so it cannot resolve the runtime in its own Load).

import (
	"context"
	"fmt"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/operation"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	"github.com/chainreactors/cyber/tools/resources"
	protobuf "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/chainreactors/cyber/exts/4zfence/globalfence"
	"github.com/chainreactors/cyber/exts/4zfence/scoperules"
)

// Bind the guardrail runtime whose journal shape and approval lifecycle the
// fence composes with. Called by the composition after both extensions load.
func (e *Extension) Bind(rt *guardrailext.Runtime) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.guardrail = rt
}

// admit is the fence's tool.before handler: the built-in non-executable
// list, then the instance fence, then the project fence. An empty admission
// hands the call to the next judge.
func (e *Extension) admit(ctx context.Context, ev toolhooks.CallEvent) (toolhooks.Admission, error) {
	// The built-in non-executable list (the factory hard fence): only
	// command-like calls are judged — a pattern is a statement about commands,
	// and a write tool whose content quotes "rm -rf /" is a document, not one.
	// A deny row refuses with the platform-control message, a review row holds
	// on the ordinary approval lifecycle; this judges before the instance
	// fence and every policy concern, so no provider state can suppress it.
	if commandLikeCall(ev.Call) {
		if row, hit := BuiltinCommandHit(commandText(ev.Call)); hit {
			return e.builtinRow(ctx, ev, row)
		}
	}
	// The instance fence: only command-like calls are judged (fork patch 35) —
	// a pattern is a statement about commands, and a write tool whose content
	// quotes "rm -rf /" is a document, not one. Other calls skip the red lines
	// but still reach the policy judge (4zdesign/19 E3-3).
	if commandLikeCall(ev.Call) {
		if _, globals, _ := e.stores(); globals != nil {
			if rule, hit := globals.JudgeCommand(operation.InvocationFromContext(ctx).SessionID, commandText(ev.Call)); hit {
				return e.redLine(ctx, ev, rule)
			}
		}
	}
	// The project command fence (4zdesign/20): the manifest's command section
	// judges command-like calls the way the proxy judges requests — the object
	// axis (the targets the command touches, extracted lexically) and the
	// content axis (the raw text) against one rule table. A refusal denies the
	// call here: the fence's fallback is refuse-and-queue, the same semantics
	// the traffic fence's default miss carries, and the reason names the rule
	// (rule=) and the refused targets (target=) the control plane parses into
	// the pending-asset flow. A record verdict passes this stage and still
	// reaches the policy judge below, whose risk judgment is independent of
	// the project's range.
	if commandLikeCall(ev.Call) {
		if scopes, _, _ := e.stores(); scopes != nil {
			if verdict, judged := scopes.JudgeCommandSession(operation.InvocationFromContext(ctx).SessionID, commandText(ev.Call)); judged {
				reason := commandFenceReason(verdict)
				// Shadow judges and passes — always (红队 CMD-4): the verdict is
				// the trial output, never an enforcement.
				if verdict.Shadow {
					e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD,
						Reason: "影子模式：" + reason}, ev)
					return toolhooks.Admission{}, nil
				}
				switch {
				case verdict.Action == scoperules.ActionRecord:
					// The decision records what HAPPENED to the call: passed this
					// stage; the policy judge below still sees the invocation.
					e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: reason}, ev)
				case verdict.Action == scoperules.ActionReview && !verdict.DefaultMissed:
					// An EXPLICIT review row holds on the ordinary approval
					// lifecycle (红队 CMD-3): the operator's own row named this
					// shape as human-decision territory, same as the instance
					// red lines and the traffic fence's review rows. The section
					// DEFAULT review is different — refuse-and-queue below: the
					// approval that matters is the ASSET's (pending flow), and
					// approving one request cannot admit the target.
					rt := e.boundRuntime()
					if rt == nil {
						return denied(reason + "（fence admission is not bound to a guardrail runtime）"), nil
					}
					if admission := rt.SubmitReview(ctx, ev, &guardrailext.Decision{
						Action: guardrailext.Action_ACTION_REVIEW, Reason: reason,
					}); admission.Deny == nil {
						return admission, nil
					}
					return denied(reason), nil
				default:
					// Block rows and the default miss: refuse-and-queue — the
					// reason names the rule (rule=) and the refused targets
					// (target=) the control plane parses into the pending-asset
					// flow.
					e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: reason}, ev)
					return denied(reason), nil
				}
			}
		}
	}
	// The policy judge (4zdesign/19 E3-3) runs last: a red line denies — or holds
	// — before any model judge sees the invocation.
	return e.judge(ctx, ev, e.options)
}

// builtinRow enforces one built-in hit: a deny row refuses with the
// platform-control denial — the model must see this is platform control, not
// target-side defense, or it spends turns trying to bypass a WAF — and a
// review row holds on the ordinary approval lifecycle, like the instance red
// lines. The Decision event keeps the raw reason ("builtin.<id> (<desc>)");
// only the model-visible text carries the message. Without a bound runtime
// the hold cannot happen, so the fence fails closed.
func (e *Extension) builtinRow(ctx context.Context, ev toolhooks.CallEvent, row resources.BuiltinRow) (toolhooks.Admission, error) {
	reason := builtinReason(row)
	if row.Action == builtinActionDeny {
		e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: reason}, ev)
		return denied(builtinDenyMessage(reason, row.Category)), nil
	}
	rt := e.boundRuntime()
	if rt == nil {
		return denied(reason + "（fence admission is not bound to a guardrail runtime）"), nil
	}
	if admission := rt.SubmitReview(ctx, ev, &guardrailext.Decision{
		Action: guardrailext.Action_ACTION_REVIEW, Reason: reason,
	}); admission.Deny == nil {
		return admission, nil
	}
	return denied(reason), nil
}

// commandFenceReason renders one command-fence verdict as the decision
// reason: a hit names its rule with the rule= token (the control plane's
// documented parse convention), a default miss carries no rule token but its
// verdict text already names the refused targets with target= tokens.
func commandFenceReason(verdict scoperules.Verdict) string {
	if verdict.RuleID != "" {
		return "rule=" + verdict.RuleID + " " + verdict.Reason
	}
	return verdict.Reason
}

// redLine enforces one instance-fence row: a deny refuses here, a review
// holds on the ordinary approval lifecycle. The operator decides this exact
// invocation, not a model judge. The bound guardrail runtime owns the
// pending queue; without it the hold cannot happen, so the fence fails
// closed.
func (e *Extension) redLine(ctx context.Context, ev toolhooks.CallEvent, rule globalfence.CommandRule) (toolhooks.Admission, error) {
	reason := "global." + rule.ID
	if rule.Desc != "" {
		reason += "（" + rule.Desc + "）"
	}
	decision := &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: reason}
	if rule.Action == globalfence.ActionDeny {
		e.emitDecision(ctx, decision, ev)
		return denied(reason), nil
	}
	// A review red line holds on the ordinary approval lifecycle: the
	// operator decides this exact invocation, not a model judge. The bound
	// guardrail runtime owns the pending queue; without it the hold cannot
	// happen, so the fence fails closed.
	e.mu.Lock()
	rt := e.guardrail
	e.mu.Unlock()
	if rt == nil {
		return denied(reason + "（fence admission is not bound to a guardrail runtime）"), nil
	}
	if admission := rt.SubmitReview(ctx, ev, decision); admission.Deny == nil {
		return admission, nil
	}
	return denied(reason), nil
}

// denied builds the admission denial the guardrail journal already uses.
func denied(reason string) toolhooks.Admission {
	return toolhooks.Admission{Deny: fmt.Errorf("%w: %s", operation.ErrDenied, reason)}
}

// emitDecision publishes one decision event in the guardrail journal shape
// (the emitter stays "guardrail" so the control plane renders fence rows
// exactly like admission rows).
func (e *Extension) emitDecision(ctx context.Context, decision protobuf.Message, ev toolhooks.CallEvent) {
	invocation := operation.InvocationFromContext(ctx)
	encoded, err := anypb.New(decision)
	if err != nil {
		return
	}
	event := &aop.Event{
		SessionId: invocation.SessionID, TurnId: invocation.TurnID, Emitter: "guardrail",
		Payload: &aop.Event_Extension{Extension: encoded},
	}
	if ev.Operation != nil {
		if ref, err := anypb.New(ev.Operation); err == nil {
			event.Extensions = append(event.Extensions, ref)
		}
	}
	e.stream.Publish(event)
}

// commandLikeCall reports whether a tool call IS a command — its arguments
// are a bare command string, or an object carrying one of the documented
// command fields under the encoding/json key-matching rules (fork patch 35).
// Everything else is a different shape of work: a write tool whose content
// quotes a blocked command is a document.
func commandLikeCall(call *aop.ToolCall) bool {
	if call == nil {
		return false
	}
	_, ok := commandField(call.GetArguments().GetData())
	return ok
}
