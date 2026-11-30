package scanner

import (
	"context"
	"errors"
	"testing"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/subagent"
	aop "github.com/chainreactors/cyber/aop"
	coreevents "github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/operation"
	"github.com/chainreactors/utils/parsers"
)

// usageStubExecutor stands in for the subagent registry: scanWorker's contract
// is what happens after Execute returns, not how the task runs.
type usageStubExecutor struct {
	result *agent.Result
	err    error
}

func (e *usageStubExecutor) Start(context.Context, agent.Config, subagent.Request) (*subagent.Run, error) {
	return nil, errors.New("usageStubExecutor does not start runs")
}

func (e *usageStubExecutor) Execute(context.Context, agent.Config, subagent.Request) (*agent.Result, error) {
	return e.result, e.err
}

func (e *usageStubExecutor) Catalog() []subagent.Subagent { return nil }

func observeEvents(bus *coreevents.Stream) *[]*aop.Event {
	events := &[]*aop.Event{}
	bus.Observe(func(event *aop.Event) { *events = append(*events, event) })
	return events
}

// TestScanWorkerReportsUsageUnderCallerTurn: a verify/sniper task runs without
// a Runtime session, so the subagent's own events carry a session id no
// control plane can route — its usage would vanish at the Hub. The worker
// therefore republishes the task's total usage as one canonical usage event
// under the calling turn's session and turn ids, with the worker name as the
// emitter; the control plane classifies it by that emitter alone.
func TestScanWorkerReportsUsageUnderCallerTurn(t *testing.T) {
	bus := coreevents.New()
	events := observeEvents(bus)
	executor := &usageStubExecutor{result: &agent.Result{
		Output:     "status: confirmed",
		TotalUsage: &aop.TokenUsage{InputTokens: 42, OutputTokens: 7, TotalTokens: 49},
	}}
	ctx := operation.ContextWithInvocation(t.Context(), operation.Invocation{
		SessionID: "run-session", TurnID: "run-turn", CallID: "scan-call",
	})
	worker := scanWorker(executor, func(context.Context) agent.Config {
		return agent.Config{Provider: &workerProvider{}}
	}, bus)

	out, err := worker(ctx, "verify", parsers.Loot{Target: "http://example.test"})
	if err != nil || out != "status: confirmed" {
		t.Fatalf("output=%q error=%v", out, err)
	}

	var usage *aop.Event
	for _, event := range *events {
		if event.GetUsage() == nil {
			continue
		}
		if usage != nil {
			t.Fatalf("worker published a second usage event: %+v", event)
		}
		usage = event
	}
	if usage == nil {
		t.Fatal("worker published no usage event; the subagent's tokens never reach the control plane")
	}
	if usage.SessionId != "run-session" || usage.TurnId != "run-turn" {
		t.Fatalf("usage identity session=%q turn=%q, want the caller's run-session/run-turn", usage.SessionId, usage.TurnId)
	}
	if usage.Emitter != "verify" {
		t.Fatalf("emitter=%q, want the worker name the control plane classifies", usage.Emitter)
	}
	if got := usage.GetUsage(); got.GetInputTokens() != 42 || got.GetTotalTokens() != 49 {
		t.Fatalf("usage counters = %+v, want the task's totals", got)
	}
}

// TestScanWorkerUsageStaysMissingWithoutRealCounters: missing usage stays
// missing — a task without counters, a failed task and a caller without a
// canonical stream publish nothing, never a fabricated zero.
func TestScanWorkerUsageStaysMissingWithoutRealCounters(t *testing.T) {
	bus := coreevents.New()
	events := observeEvents(bus)
	config := func(context.Context) agent.Config { return agent.Config{Provider: &workerProvider{}} }
	ctx := operation.ContextWithInvocation(t.Context(), operation.Invocation{SessionID: "run-session", TurnID: "run-turn"})

	t.Run("nil usage", func(t *testing.T) {
		worker := scanWorker(&usageStubExecutor{result: &agent.Result{Output: "status: confirmed"}}, config, bus)
		if _, err := worker(ctx, "verify", parsers.Loot{Target: "http://example.test"}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("executor error", func(t *testing.T) {
		worker := scanWorker(&usageStubExecutor{err: errors.New("provider unavailable")}, config, bus)
		if _, err := worker(ctx, "verify", parsers.Loot{Target: "http://example.test"}); err == nil {
			t.Fatal("worker swallowed the executor error")
		}
	})
	t.Run("nil stream", func(t *testing.T) {
		worker := scanWorker(&usageStubExecutor{result: &agent.Result{
			Output: "status: info", TotalUsage: &aop.TokenUsage{TotalTokens: 1},
		}}, config, nil)
		if _, err := worker(ctx, "sniper", parsers.Loot{Target: "http://example.test"}); err != nil {
			t.Fatal(err)
		}
	})

	for _, event := range *events {
		if event.GetUsage() != nil {
			t.Fatalf("usage published without real counters: %+v", event)
		}
	}
}
