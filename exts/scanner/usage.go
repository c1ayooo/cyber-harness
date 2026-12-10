package scanner

import (
	"context"
	"fmt"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/subagent"
	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/operation"
	"github.com/chainreactors/cyber/tools/scan"
	"github.com/chainreactors/utils/parsers"
	"google.golang.org/protobuf/proto"
)

// scanWorker adapts the subagent registry to the scan pipeline's Worker seam.
// A verify/sniper task runs without a Runtime session: the subagent's own
// events carry a session id no control plane can route, and its usage would
// be dropped at the Hub. The caller's invocation is the routing truth, so the
// worker republishes the task's total usage as one canonical usage event under
// the calling turn's session and turn ids — the same contract the guardrail's
// UsageReporter uses — with the worker name as the emitter. The control plane
// classifies the event by that emitter alone and never counts it as run usage.
func scanWorker(executor subagent.Executor, config func(context.Context) agent.Config, stream *events.Stream) scan.Worker {
	return func(ctx context.Context, name string, loot parsers.Loot) (string, error) {
		cfg := config(ctx)
		if cfg.Provider == nil {
			return "", fmt.Errorf("scanner subagent %q requires a model provider", name)
		}
		result, err := executor.Execute(ctx, cfg, subagent.Request{Name: name, Input: subagent.Input{Payload: loot}})
		if err != nil {
			return "", err
		}
		if result == nil {
			return "", nil
		}
		reportWorkerUsage(ctx, stream, name, result)
		return result.Output, nil
	}
}

// reportWorkerUsage publishes the worker's token usage under the caller's
// invocation. Missing usage stays missing: nothing is published without real
// counters, and a nil stream has no canonical place to publish.
func reportWorkerUsage(ctx context.Context, stream *events.Stream, worker string, result *agent.Result) {
	if stream == nil || result == nil || result.TotalUsage == nil {
		return
	}
	invocation := operation.InvocationFromContext(ctx)
	stream.Publish(&aop.Event{
		SessionId: invocation.SessionID, TurnId: invocation.TurnID, Emitter: worker,
		Payload: &aop.Event_Usage{Usage: proto.CloneOf(result.TotalUsage)},
	})
}
