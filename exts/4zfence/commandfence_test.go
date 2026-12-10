package fence

// The project command fence rides the fence's own tool.before admission
// (4zdesign/20): after the instance red lines, before the policy judge. A
// command the section refuses denies the call — the executor reads the rule
// and the refused targets from the reason — and the decision is published in
// the guardrail journal shape so the control plane can queue the asset.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/chainreactors/cyber/aop"
	operationpb "github.com/chainreactors/cyber/aop/operation"
	"github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/operation"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
)

// commandFenceFixture wires a fence extension with project rule stores and a
// decision collector; no policy provider and no guardrail runtime — the
// command fence must deny without either.
func commandFenceFixture(t *testing.T) (*Extension, func() []guardrailext.Decision) {
	t.Helper()
	installStores(t)
	stream := events.New()
	var mu sync.Mutex
	var collected []guardrailext.Decision
	stream.Observe(func(event *aop.Event) {
		if event.GetExtension() == nil {
			return
		}
		var decision guardrailext.Decision
		if event.GetExtension().MessageIs(&decision) && event.GetExtension().UnmarshalTo(&decision) == nil {
			mu.Lock()
			collected = append(collected, decision)
			mu.Unlock()
		}
	})
	return testFenceWith(stream), func() []guardrailext.Decision {
		mu.Lock()
		defer mu.Unlock()
		return append([]guardrailext.Decision(nil), collected...)
	}
}

func admitCommand(t *testing.T, e *Extension, command string) toolhooks.Admission {
	t.Helper()
	invocation := operation.Invocation{SessionID: "sess-cf", TurnID: "turn-1"}
	ctx := operation.ContextWithInvocation(context.Background(), invocation)
	admission, _ := e.admit(ctx, toolhooks.CallEvent{
		Call:      &aop.ToolCall{Name: "bash", Arguments: &aop.EncodedValue{Data: []byte(`{"command":` + quoteJSON(t, command) + `}`)}},
		Operation: &operationpb.Ref{OperationId: "op-cf"},
	})
	return admission
}

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	quoted, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("quote command: %v", err)
	}
	return string(quoted)
}

const commandFenceSet = `{
	"enabled": true, "default_action": "record", "rules": [],
	"command": {
		"enabled": true, "default_action": "review",
		"rules": [
			{"id": "cf-block", "action": "block", "target": "*", "content": "(?i)\\bhydra\\b", "desc": "爆破工具"},
			{"id": "cf-range", "action": "record", "target": "10.0.128.0/18", "content": "*"}
		]
	}
}`

func TestAdmitProjectCommandFence(t *testing.T) {
	e, collected := commandFenceFixture(t)
	if err := testFence.scopes.SetRules("sess-cf", []byte(commandFenceSet)); err != nil {
		t.Fatal(err)
	}

	// Out of range: refused, and the refusal names the refused target.
	if admission := admitCommand(t, e, `nmap -sV 10.0.99.1`); admission.Deny == nil {
		t.Fatal("an out-of-range command passed the project command fence")
	}
	for _, decision := range collected() {
		if strings.Contains(decision.Reason, "target=10.0.99.1") {
			return
		}
	}
	t.Fatalf("no decision names the refused target: %+v", collected())
}

func TestAdmitCommandFenceRefusalCarriesTokens(t *testing.T) {
	e, collected := commandFenceFixture(t)
	if err := testFence.scopes.SetRules("sess-cf", []byte(commandFenceSet)); err != nil {
		t.Fatal(err)
	}
	_ = admitCommand(t, e, `nmap -sV 10.0.99.1`)
	for _, decision := range collected() {
		if strings.Contains(decision.Reason, "target=10.0.99.1") {
			if decision.Action != guardrailext.Action_ACTION_BLOCK {
				t.Fatalf("refusal action = %v, want BLOCK", decision.Action)
			}
			return
		}
	}
	t.Fatalf("no refusal decision: %+v", collected())
}

func TestAdmitCommandFenceHitNamesRule(t *testing.T) {
	e, collected := commandFenceFixture(t)
	if err := testFence.scopes.SetRules("sess-cf", []byte(commandFenceSet)); err != nil {
		t.Fatal(err)
	}
	// In range: passes (empty admission), and the audit names the rule with
	// the rule= token the control plane parses.
	if admission := admitCommand(t, e, `nmap -sV 10.0.169.138`); admission.Deny != nil {
		t.Fatalf("in-range command refused: %v", admission.Deny)
	}
	for _, decision := range collected() {
		if strings.HasPrefix(decision.Reason, "rule=cf-range") {
			return
		}
	}
	t.Fatalf("no hit decision carries the rule token: %+v", collected())
}

func TestAdmitCommandFenceContentRedline(t *testing.T) {
	e, _ := commandFenceFixture(t)
	if err := testFence.scopes.SetRules("sess-cf", []byte(commandFenceSet)); err != nil {
		t.Fatal(err)
	}
	// The target is inside the range; the content row (first) refuses anyway.
	// The command deliberately matches no built-in row, so the refusal comes
	// from the project fence itself.
	if admission := admitCommand(t, e, `hydra -L users.txt -P pass.txt 10.0.169.5 ssh`); admission.Deny == nil {
		t.Fatal("an in-range brute-force command passed the command fence")
	}
}

func TestAdmitInstanceRedLineWinsOverCommandFence(t *testing.T) {
	e, _ := commandFenceFixture(t)
	if err := testFence.scopes.SetRules("sess-cf", []byte(commandFenceSet)); err != nil {
		t.Fatal(err)
	}
	if err := testFence.globals.SetRules("sess-cf", []byte(`{
		"enabled_commands": true,
		"commands": [{"id": "gf-x", "pattern": "\\bmasscan\\b", "action": "deny"}]
	}`)); err != nil {
		t.Fatal(err)
	}
	// The command is out of range AND matches the instance deny (and no
	// built-in row); the red line judges first, so the refusal reason carries
	// the global rule's identity.
	admission := admitCommand(t, e, `masscan 10.0.99.1 -p1-65535`)
	if admission.Deny == nil {
		t.Fatal("a masscan command passed both fences")
	}
	if !strings.HasPrefix(admission.Deny.Error(), operation.ErrDenied.Error()+": global.gf-x") &&
		!strings.Contains(admission.Deny.Error(), "global.gf-x") {
		t.Fatalf("red line did not win: %v", admission.Deny)
	}
}

func TestAdmitCommandFenceDisabledLeavesCallsAlone(t *testing.T) {
	e, _ := commandFenceFixture(t)
	if err := testFence.scopes.SetRules("sess-cf", []byte(`{"enabled":true,"default_action":"record","rules":[]}`)); err != nil {
		t.Fatal(err)
	}
	if admission := admitCommand(t, e, `nmap -sV 10.0.99.1`); admission.Deny != nil {
		t.Fatalf("a project table without a command section refused a command: %v", admission.Deny)
	}
}

// The project content axis gets the normalized second pass like every other
// command judge: a content rule spelled lower-case catches the upper-case
// command the raw pass cannot match.
func TestAdmitProjectContentNormPass(t *testing.T) {
	e, _ := commandFenceFixture(t)
	if err := testFence.scopes.SetRules("sess-cf", []byte(`{
		"enabled": true, "default_action": "record", "rules": [],
		"command": {
			"enabled": true, "default_action": "record",
			"rules": [{"id": "cf-norm", "action": "block", "target": "*", "content": "^nmap", "desc": "小写才命中"}]
		}
	}`)); err != nil {
		t.Fatal(err)
	}
	admission := admitCommand(t, e, `NMAP -SV 10.0.99.1`)
	if admission.Deny == nil || !strings.Contains(admission.Deny.Error(), "cf-norm") {
		t.Fatalf("the normalized content pass did not judge: %v", admission.Deny)
	}
}
