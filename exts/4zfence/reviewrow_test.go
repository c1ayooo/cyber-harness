package fence

// Review rows (转人工档) meet the configured judge before their hold: a
// built-in row, an instance red line or an explicit project command row that
// stops a call hands the matched row's reason to the judge first — ALLOW
// passes with a record decision, REVIEW holds on the ordinary approval
// lifecycle, BLOCK refuses — and deny rows never reach the judge at all.
// Without a judge the row holds exactly as before. The doubles here never
// touch a real provider.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/aop"
	operationpb "github.com/chainreactors/cyber/aop/operation"
	"github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/operation"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	fenceconfig "github.com/chainreactors/cyber/exts/4zfence/config"
	"github.com/chainreactors/cyber/exts/4zfence/policy"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	"github.com/chainreactors/cyber/tools/resources"
)

// rowJudge is a policy.Policy double with the hit-context capability: it
// records every judgment and the matched row reason the fence handed it.
type rowJudge struct {
	mu       sync.Mutex
	calls    int
	lastHit  string
	decision *guardrailext.Decision
	err      error
}

func (f *rowJudge) Check(ctx context.Context, ev toolhooks.CallEvent) (*guardrailext.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.decision, f.err
}

func (f *rowJudge) CheckHit(ctx context.Context, ev toolhooks.CallEvent, hit string) (*guardrailext.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastHit = hit
	return f.decision, f.err
}

func (f *rowJudge) Confirm(context.Context, toolhooks.CallEvent) (*guardrailext.Decision, error) {
	return nil, policy.ErrNoConsequence
}

// snapshot returns the call count and the last hit context.
func (f *rowJudge) snapshot() (int, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.lastHit
}

// plainJudge hides a rowJudge's CheckHit behind the bare Policy interface —
// the shape a judge without the hit-context capability presents.
type plainJudge struct{ judge *rowJudge }

func (p plainJudge) Check(ctx context.Context, ev toolhooks.CallEvent) (*guardrailext.Decision, error) {
	return p.judge.Check(ctx, ev)
}

func (p plainJudge) Confirm(ctx context.Context, ev toolhooks.CallEvent) (*guardrailext.Decision, error) {
	return p.judge.Confirm(ctx, ev)
}

// reviewRowFixture builds the fence with stores, a bound approval runtime and
// an optional judge, and returns a decision collector over the same stream.
func reviewRowFixture(t *testing.T, cfg fenceconfig.Config, judge policy.Policy) (*Extension, *guardrailext.Runtime, *rowJudge, func() []redlineEvent) {
	t.Helper()
	installStores(t)
	stream := events.New()
	var mu sync.Mutex
	var collected []redlineEvent
	stream.Observe(func(event *aop.Event) {
		mu.Lock()
		collected = append(collected, redlineEvent{SessionID: event.GetSessionId(), TurnID: event.GetTurnId(), Payload: event.GetExtension()})
		mu.Unlock()
	})
	rt := newApprovalRuntime(t, stream)
	e := testFenceWith(stream)
	if judge != nil {
		e.policy = judge
	}
	e.fence = cfg.Defaults()
	e.options = newJudgeOptions(cfg.Defaults())
	e.Bind(rt)
	double, _ := judge.(*rowJudge)
	return e, rt, double, func() []redlineEvent {
		mu.Lock()
		defer mu.Unlock()
		return append([]redlineEvent(nil), collected...)
	}
}

// rowCall builds one bash tool call; tests build it on their own goroutine
// and hand it to admit.
func rowCall(t *testing.T, command, op string) toolhooks.CallEvent {
	t.Helper()
	return toolhooks.CallEvent{
		Call:      &aop.ToolCall{Name: "bash", Arguments: &aop.EncodedValue{Data: []byte(`{"command":` + quoteJSON(t, command) + `}`)}},
		Operation: &operationpb.Ref{OperationId: op},
	}
}

// rowAdmit admits one bash command for a session and returns the admission.
func rowAdmit(t *testing.T, e *Extension, session, command, op string) toolhooks.Admission {
	t.Helper()
	ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{SessionID: session, TurnID: "turn-1"})
	admission, _ := e.admit(ctx, rowCall(t, command, op))
	return admission
}

// rowDecisions decodes the Decision payloads the collector saw. The pointers
// keep vet quiet: a Decision value carries a mutex, so it is never copied.
func rowDecisions(t *testing.T, events []redlineEvent) []*guardrailext.Decision {
	t.Helper()
	var out []*guardrailext.Decision
	for _, event := range events {
		if event.Payload == nil {
			continue
		}
		var decision guardrailext.Decision
		if event.Payload.MessageIs(&decision) && event.Payload.UnmarshalTo(&decision) == nil {
			out = append(out, &decision)
		}
	}
	return out
}

// rowPending waits until the runtime holds a pending review and returns it.
func rowPending(t *testing.T, rt *guardrailext.Runtime, session string) *guardrailext.Review {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		if pending := rt.Pending(session); len(pending) > 0 {
			return pending[0]
		}
		select {
		case <-deadline:
			t.Fatal("review row neither held nor resolved")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// rowResolve approves or rejects one pending review through the control
// emitter, like the console does.
func rowResolve(t *testing.T, rt *guardrailext.Runtime, session, op string, approve bool) {
	t.Helper()
	ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{SessionID: session, Emitter: "control"})
	if err := rt.Resolve(ctx, op, approve); err != nil {
		t.Fatal(err)
	}
}

// rowReleased waits for a held admission to come back after resolution.
func rowReleased(t *testing.T, done <-chan toolhooks.Admission) {
	t.Helper()
	select {
	case admission := <-done:
		if admission.Deny != nil {
			t.Fatalf("approved hold still denied: %v", admission.Deny)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approval did not release the held row")
	}
}

// firstBuiltinRow returns the corpus's first row of one action.
func firstBuiltinRow(t *testing.T, action string) resources.BuiltinRow {
	t.Helper()
	for _, row := range resources.GuardrailBuiltinRows {
		if row.Action == action {
			return row
		}
	}
	t.Fatalf("corpus has no %s row", action)
	return resources.BuiltinRow{}
}

const reviewRowInstanceSet = `{
	"enabled_commands": true,
	"commands": [
		{"id": "rj-deny", "pattern": "^kill\\s+-KILL\\b", "desc": "强杀服务", "action": "deny"},
		{"id": "rj-review", "pattern": "^curl\\b", "desc": "curl 需人工", "action": "review"},
		{"id": "rj-norm", "pattern": "^nmap\\b", "desc": "扫描器需人工", "action": "review"}
	]
}`

// An allowed row passes with a record decision whose reason names the hit
// row and the judge's own reason, and the judge saw the matched row.
func TestReviewRowJudgeAllowsWithRowReason(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}}
	e, rt, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	if err := testFence.globals.SetRules("sess-rj", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	before := len(collected())
	if admission := rowAdmit(t, e, "sess-rj", "curl https://example.test", "op-rj-allow"); admission.Deny != nil {
		t.Fatalf("an allowed review row was denied: %v", admission.Deny)
	}
	calls, hit := judge.snapshot()
	if calls != 1 {
		t.Fatalf("judge was called %d times, want 1", calls)
	}
	if hit != "global.rj-review（curl 需人工）" {
		t.Fatalf("judge saw hit %q", hit)
	}
	if pending := rt.Pending("sess-rj"); len(pending) != 0 {
		t.Fatal("an allowed row still entered the approval queue")
	}
	decisions := rowDecisions(t, collected()[before:])
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD {
		t.Fatalf("want one record decision, got %+v", decisions)
	}
	if !strings.Contains(decisions[0].Reason, "global.rj-review") || !strings.Contains(decisions[0].Reason, judge.decision.Reason) {
		t.Fatalf("record reason lost the row or the judge: %q", decisions[0].Reason)
	}
}

// A built-in review row composes the same way, straight from the corpus.
func TestBuiltinReviewRowThroughJudge(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}}
	e, _, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	row := firstBuiltinRow(t, builtinActionReview)
	before := len(collected())
	if admission := rowAdmit(t, e, "sess-builtin", row.Hit[0], "op-rj-builtin"); admission.Deny != nil {
		t.Fatalf("an allowed built-in review row was denied: %v", admission.Deny)
	}
	_, hit := judge.snapshot()
	if hit != builtinReason(row) {
		t.Fatalf("judge saw hit %q, want the row reason %q", hit, builtinReason(row))
	}
	decisions := rowDecisions(t, collected()[before:])
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD ||
		!strings.Contains(decisions[0].Reason, "builtin."+row.ID) {
		t.Fatalf("record decision lost the built-in row: %+v", decisions)
	}
}

// A judge that says REVIEW holds the call on the ordinary lifecycle, with
// the judge's reason riding into the approval next to the matched row.
func TestReviewRowJudgeHoldCarriesJudgeReason(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_REVIEW, Reason: "judge wants a human"}}
	e, rt, _, _ := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	if err := testFence.globals.SetRules("sess-rj-hold", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	call := rowCall(t, "curl https://example.test", "op-rj-hold")
	ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{SessionID: "sess-rj-hold", TurnID: "turn-1"})
	done := make(chan toolhooks.Admission, 1)
	go func() {
		admission, _ := e.admit(ctx, call)
		done <- admission
	}()
	review := rowPending(t, rt, "sess-rj-hold")
	if review.GetDecision().GetReason() == "" ||
		!strings.Contains(review.GetDecision().GetReason(), "global.rj-review") ||
		!strings.Contains(review.GetDecision().GetReason(), judge.decision.Reason) {
		t.Fatalf("pending review lost the row or the judge reason: %q", review.GetDecision().GetReason())
	}
	if review.GetDecision().GetAction() != guardrailext.Action_ACTION_REVIEW {
		t.Fatalf("pending review action = %v", review.GetDecision().GetAction())
	}
	rowResolve(t, rt, "sess-rj-hold", "op-rj-hold", true)
	rowReleased(t, done)
}

// A judge refusal denies: the model sees that the judge rejected the call and
// which row stopped it, and the audit carries the same reason.
func TestReviewRowJudgeRefusalDenies(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: "would corrupt data integrity"}}
	e, _, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	if err := testFence.globals.SetRules("sess-rj-deny", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	before := len(collected())
	admission := rowAdmit(t, e, "sess-rj-deny", "curl https://example.test", "op-rj-refuse")
	if admission.Deny == nil || !strings.Contains(admission.Deny.Error(), "global.rj-review") ||
		!strings.Contains(admission.Deny.Error(), judge.decision.Reason) {
		t.Fatalf("refusal lost the row or the judge: %v", admission.Deny)
	}
	decisions := rowDecisions(t, collected()[before:])
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_BLOCK ||
		!strings.Contains(decisions[0].Reason, "global.rj-review") {
		t.Fatalf("want one block decision with the row, got %+v", decisions)
	}
}

// Without a judge the row holds exactly as before the judge existed.
func TestReviewRowWithoutJudgeHoldsAsBefore(t *testing.T) {
	e, rt, judge, _ := reviewRowFixture(t, fenceconfig.Config{}, nil)
	if err := testFence.globals.SetRules("sess-rj-plain", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	call := rowCall(t, "curl https://example.test", "op-rj-plain")
	ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{SessionID: "sess-rj-plain", TurnID: "turn-1"})
	done := make(chan toolhooks.Admission, 1)
	go func() {
		admission, _ := e.admit(ctx, call)
		done <- admission
	}()
	review := rowPending(t, rt, "sess-rj-plain")
	if review.GetDecision().GetReason() != "global.rj-review（curl 需人工）" {
		t.Fatalf("plain hold reason = %q", review.GetDecision().GetReason())
	}
	rowResolve(t, rt, "sess-rj-plain", "op-rj-plain", true)
	rowReleased(t, done)
	if judge != nil {
		t.Fatal("a judge was installed in the no-judge fixture")
	}
}

// A judge failure follows the fence section's on_error: the default holds
// for a human, allow passes with a record, block refuses.
func TestReviewRowJudgeFailureFollowsOnError(t *testing.T) {
	for _, test := range []struct {
		name    string
		onError string
	}{
		{name: "default_review", onError: ""},
		{name: "review", onError: "review"},
		{name: "allow", onError: "allow"},
		{name: "block", onError: "block"},
	} {
		t.Run(test.name, func(t *testing.T) {
			judge := &rowJudge{err: errors.New("judge broken")}
			cfg := fenceconfig.Config{Provider: "llm", OnError: test.onError}
			e, rt, _, collected := reviewRowFixture(t, cfg, judge)
			session, op := "sess-rj-fail-"+test.onError, "op-rj-fail-"+test.onError
			if err := testFence.globals.SetRules(session, []byte(reviewRowInstanceSet)); err != nil {
				t.Fatal(err)
			}
			call := rowCall(t, "curl https://example.test", op)
			ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{SessionID: session, TurnID: "turn-1"})
			before := len(collected())
			done := make(chan toolhooks.Admission, 1)
			go func() {
				admission, _ := e.admit(ctx, call)
				done <- admission
			}()
			switch test.onError {
			case "allow":
				admission := <-done
				if admission.Deny != nil {
					t.Fatalf("on_error=allow still denied: %v", admission.Deny)
				}
				decisions := rowDecisions(t, collected()[before:])
				if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD ||
					!strings.Contains(decisions[0].Reason, "global.rj-review") {
					t.Fatalf("on_error=allow lost the row record: %+v", decisions)
				}
			case "block":
				admission := <-done
				if admission.Deny == nil || !strings.Contains(admission.Deny.Error(), "global.rj-review") {
					t.Fatalf("on_error=block passed or lost the row: %v", admission.Deny)
				}
			default:
				review := rowPending(t, rt, session)
				if !strings.Contains(review.GetDecision().GetReason(), "global.rj-review") {
					t.Fatalf("on_error=review hold lost the row: %q", review.GetDecision().GetReason())
				}
				rowResolve(t, rt, session, op, true)
				rowReleased(t, done)
			}
		})
	}
}

// Deny rows refuse before any judge sees the call.
func TestDenyRowsNeverAskTheJudge(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "would allow"}}
	e, _, _, _ := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	if err := testFence.globals.SetRules("sess-rj-denyrow", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	if admission := rowAdmit(t, e, "sess-rj-denyrow", "kill -KILL myservice", "op-rj-globaldeny"); admission.Deny == nil {
		t.Fatal("an instance deny row passed")
	}
	row := firstBuiltinRow(t, builtinActionDeny)
	if admission := rowAdmit(t, e, "sess-rj-denyrow", row.Hit[0], "op-rj-builtindeny"); admission.Deny == nil {
		t.Fatal("a built-in deny row passed")
	}
	if calls, _ := judge.snapshot(); calls != 0 {
		t.Fatalf("deny rows asked the judge %d times", calls)
	}
}

const reviewRowProjectSet = `{
	"enabled": true, "default_action": "record", "rules": [],
	"command": {
		"enabled": true, "default_action": "review",
		"rules": [
			{"id": "rj-cf", "action": "review", "target": "*", "content": "(?i)\\bnmap\\b", "desc": "扫描需人工"}
		]
	}
}`

// An explicit project review row meets the judge, and so does the section's
// DEFAULT review (the default miss): an allowance passes the call with a
// record; any other answer keeps the refusal, so admitting a target stays
// the asset's own approval.
func TestProjectCommandReviewRowsThroughJudge(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}}
	e, _, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	if err := testFence.scopes.SetRules("sess-rj-cf", []byte(reviewRowProjectSet)); err != nil {
		t.Fatal(err)
	}
	before := len(collected())
	if admission := rowAdmit(t, e, "sess-rj-cf", "nmap -sV 10.0.0.1", "op-rj-cf"); admission.Deny != nil {
		t.Fatalf("an allowed explicit review row was denied: %v", admission.Deny)
	}
	calls, hit := judge.snapshot()
	if calls != 1 || !strings.HasPrefix(hit, "rule=rj-cf") {
		t.Fatalf("judge calls=%d hit=%q, want one call with the rule= hit", calls, hit)
	}
	decisions := rowDecisions(t, collected()[before:])
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD ||
		!strings.Contains(decisions[0].Reason, "rule=rj-cf") {
		t.Fatalf("record decision lost the project row: %+v", decisions)
	}

	before = len(collected())
	if admission := rowAdmit(t, e, "sess-rj-cf", "whoami", "op-rj-cf-miss"); admission.Deny != nil {
		t.Fatalf("an allowed default miss was denied: %v", admission.Deny)
	}
	if calls, _ := judge.snapshot(); calls != 2 {
		t.Fatalf("the default miss did not ask the judge (calls=%d, want 2)", calls)
	}
	decisions = rowDecisions(t, collected()[before:])
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD ||
		!strings.Contains(decisions[0].Reason, "裁判放行") {
		t.Fatalf("the allowed default miss left no record: %+v", decisions)
	}

	judge.decision = &guardrailext.Decision{Action: guardrailext.Action_ACTION_REVIEW, Reason: "operator should decide"}
	before = len(collected())
	if admission := rowAdmit(t, e, "sess-rj-cf", "whoami", "op-rj-cf-miss-2"); admission.Deny == nil {
		t.Fatal("a default miss the judge did not clear passed")
	}
	decisions = rowDecisions(t, collected()[before:])
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_BLOCK {
		t.Fatalf("the refused default miss left no block decision: %+v", decisions)
	}
}

// A script-content hit meets the judge too, and the hit context tells it the
// row matched inside the executed script's content.
func TestScriptContentReviewRowThroughJudge(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}}
	e, _, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	dir := t.TempDir()
	row := firstBuiltinRow(t, builtinActionReview)
	writeScript(t, dir, "rowcase.sh", "#!/bin/sh\n"+row.Hit[0]+"\n")
	ctx := operation.ContextWithInvocation(context.Background(),
		operation.Invocation{SessionID: "sess-rj-sc", TurnID: "turn-1", WorkDir: dir})
	before := len(collected())
	admission, _ := e.admit(ctx, rowCall(t, "sh rowcase.sh", "op-rj-sc"))
	if admission.Deny != nil {
		t.Fatalf("an allowed script-content review row was denied: %v", admission.Deny)
	}
	_, hit := judge.snapshot()
	if !strings.HasPrefix(hit, "builtin."+row.ID) || !strings.HasSuffix(hit, scriptContentMarker) {
		t.Fatalf("judge saw hit %q, want the row reason with the script-content marker", hit)
	}
	decisions := rowDecisions(t, collected()[before:])
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD ||
		!strings.Contains(decisions[0].Reason, scriptContentMarker) {
		t.Fatalf("record decision lost the script-content marker: %+v", decisions)
	}
}

// A review hit that only the normalized second pass finds walks the same
// judge path, with the raw row's identity as the hit context.
func TestNormalizedReviewHitThroughJudge(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}}
	e, _, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, judge)
	if err := testFence.globals.SetRules("sess-rj-norm", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	before := len(collected())
	if admission := rowAdmit(t, e, "sess-rj-norm", `N""MAP -sV 10.0.0.1`, "op-rj-norm"); admission.Deny != nil {
		t.Fatalf("an allowed normalized review hit was denied: %v", admission.Deny)
	}
	calls, hit := judge.snapshot()
	if calls != 1 || hit != "global.rj-norm（扫描器需人工）" {
		t.Fatalf("judge calls=%d hit=%q", calls, hit)
	}
	if decisions := rowDecisions(t, collected()[before:]); len(decisions) != 1 ||
		decisions[0].Action != guardrailext.Action_ACTION_RECORD {
		t.Fatalf("normalized pass published %+v, want one record", decisions)
	}
}

// The judge's scope routes the row: a call outside the configured tools
// holds for a human without being judged.
func TestReviewRowOutOfJudgeScopeHolds(t *testing.T) {
	judge := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}}
	e, rt, _, _ := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", Scope: []string{"bash"}}, judge)
	if err := testFence.globals.SetRules("sess-rj-scope", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{SessionID: "sess-rj-scope", TurnID: "turn-1"})
	done := make(chan toolhooks.Admission, 1)
	go func() {
		admission, _ := e.admit(ctx, toolhooks.CallEvent{
			Call:      &aop.ToolCall{Name: "exec", Arguments: &aop.EncodedValue{Data: []byte(`"curl https://example.test"`)}},
			Operation: &operationpb.Ref{OperationId: "op-rj-scope"},
		})
		done <- admission
	}()
	rowPending(t, rt, "sess-rj-scope")
	rowResolve(t, rt, "sess-rj-scope", "op-rj-scope", true)
	rowReleased(t, done)
	if calls, _ := judge.snapshot(); calls != 0 {
		t.Fatalf("out-of-scope tool asked the judge %d times", calls)
	}
}

// Shadow judges and records but never enforces a red line: whatever the
// trial verdict says, the row holds for a human.
func TestReviewRowShadowJudgesButNeverEnforces(t *testing.T) {
	for _, test := range []struct {
		name     string
		decision *guardrailext.Decision
	}{
		{name: "allow", decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}},
		{name: "block", decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: "would corrupt data integrity"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			judge := &rowJudge{decision: test.decision}
			e, rt, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", Shadow: true}, judge)
			if err := testFence.globals.SetRules("sess-rj-shadow", []byte(reviewRowInstanceSet)); err != nil {
				t.Fatal(err)
			}
			call := rowCall(t, "curl https://example.test", "op-rj-shadow")
			ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{SessionID: "sess-rj-shadow", TurnID: "turn-1"})
			before := len(collected())
			done := make(chan toolhooks.Admission, 1)
			go func() {
				admission, _ := e.admit(ctx, call)
				done <- admission
			}()
			review := rowPending(t, rt, "sess-rj-shadow")
			if review.GetDecision().GetReason() != "global.rj-review（curl 需人工）" {
				t.Fatalf("shadow hold reason = %q", review.GetDecision().GetReason())
			}
			rowResolve(t, rt, "sess-rj-shadow", "op-rj-shadow", true)
			rowReleased(t, done)
			decisions := rowDecisions(t, collected()[before:])
			if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD ||
				!strings.Contains(decisions[0].Reason, "影子") || !strings.Contains(decisions[0].Reason, test.decision.Reason) {
				t.Fatalf("shadow trial decision = %+v", decisions)
			}
		})
	}
}

// A judge without the hit-context capability still judges the row, through
// the plain Policy seam: the row is judged, only the context is lost.
func TestReviewRowJudgeWithoutHitCapabilityStillJudges(t *testing.T) {
	double := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "no clear harm established"}}
	e, _, _, collected := reviewRowFixture(t, fenceconfig.Config{Provider: "llm", OnError: "review"}, plainJudge{judge: double})
	if err := testFence.globals.SetRules("sess-rj-plaincap", []byte(reviewRowInstanceSet)); err != nil {
		t.Fatal(err)
	}
	before := len(collected())
	if admission := rowAdmit(t, e, "sess-rj-plaincap", "curl https://example.test", "op-rj-plaincap"); admission.Deny != nil {
		t.Fatalf("an allowed row was denied behind the plain seam: %v", admission.Deny)
	}
	if calls, hit := double.snapshot(); calls != 1 || hit != "" {
		t.Fatalf("plain seam calls=%d hit=%q, want one call and no hit context", calls, hit)
	}
	if decisions := rowDecisions(t, collected()[before:]); len(decisions) != 1 ||
		decisions[0].Action != guardrailext.Action_ACTION_RECORD {
		t.Fatalf("plain seam published %+v, want one record", decisions)
	}
}

// The section DEFAULT review (a command names a literal no row admits) also
// meets the judge first: when the judge clears it, the call passes with a
// record and nothing is queued for the asset flow; review, block, a judge
// that cannot answer and no judge at all keep the refuse-and-queue outcome.
func TestDefaultReviewMeetsJudge(t *testing.T) {
	const set = `{"enabled":true,"default_action":"record","rules":[],"command":{"enabled":true,"default_action":"review","rules":[{"action":"record","target":"10.0.0.0/8","content":"*"}]}}`
	const command = `for u in 'https://marketplace.dify.ai/' 'http://10.0.0.5/'; do curl -s -m 8 "http://10.0.188.65/?u=$u" -o raw/o.html; done`

	jAllow := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: "payload text, not a request"}}
	e, _, judge, collected := reviewRowFixture(t, fenceconfig.Config{}, jAllow)
	if err := e.scopes.SetRules("sess-dm", []byte(set)); err != nil {
		t.Fatal(err)
	}
	if admission := rowAdmit(t, e, "sess-dm", command, "op-dm-allow"); admission.Deny != nil {
		t.Fatalf("judge ALLOW: denied %v", admission.Deny)
	}
	if calls, hit := judge.snapshot(); calls != 1 || !strings.Contains(hit, "范围外 target=marketplace.dify.ai") {
		t.Fatalf("judge ALLOW: calls %d, hit %q; want one call naming the refused target", calls, hit)
	}
	decisions := rowDecisions(t, collected())
	if len(decisions) != 1 || decisions[0].Action != guardrailext.Action_ACTION_RECORD ||
		!strings.Contains(decisions[0].Reason, "裁判放行") || strings.Contains(decisions[0].Reason, "target=") {
		t.Fatalf("judge ALLOW: decisions %v; want one record carrying the allowance and no target= token", decisionReasons(decisions))
	}

	jReview := &rowJudge{decision: &guardrailext.Decision{Action: guardrailext.Action_ACTION_REVIEW, Reason: "operator should admit the target"}}
	e, _, judge, _ = reviewRowFixture(t, fenceconfig.Config{}, jReview)
	if err := e.scopes.SetRules("sess-dm", []byte(set)); err != nil {
		t.Fatal(err)
	}
	admission := rowAdmit(t, e, "sess-dm", command, "op-dm-review")
	if admission.Deny == nil || !strings.Contains(admission.Deny.Error(), "target=marketplace.dify.ai") {
		t.Fatalf("judge REVIEW: admission %v; want the refusal that queues the asset", admission.Deny)
	}
	if calls, _ := judge.snapshot(); calls != 1 {
		t.Fatalf("judge REVIEW: calls %d, want 1", calls)
	}

	e, _, judge, _ = reviewRowFixture(t, fenceconfig.Config{}, nil)
	if judge != nil {
		t.Fatal("a judge was installed in the no-judge fixture")
	}
	if err := e.scopes.SetRules("sess-dm", []byte(set)); err != nil {
		t.Fatal(err)
	}
	if admission := rowAdmit(t, e, "sess-dm", command, "op-dm-plain"); admission.Deny == nil || !strings.Contains(admission.Deny.Error(), "target=marketplace.dify.ai") {
		t.Fatalf("no judge: admission %v; want the refusal as before", admission.Deny)
	}
}

func decisionReasons(decisions []*guardrailext.Decision) []string {
	out := make([]string, 0, len(decisions))
	for _, d := range decisions {
		out = append(out, d.Action.String()+":"+d.Reason)
	}
	return out
}
