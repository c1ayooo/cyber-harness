package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/chainreactors/cyber/aop"
)

// scanUsageHarness wires a store, the session service and one fake node agent
// — the in-memory shape of the node → Hub event forwarding the scan workers'
// usage rides.
func scanUsageHarness(t *testing.T) (*SQLiteStore, *Service, *AgentPool, *remoteAgent) {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "scan-usage.db"), ScanSchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	service := NewService(ServiceConfig{Store: store})
	t.Cleanup(func() { service.Close(context.Background()) })
	pool := NewAgentPool(service.Hub(), nil)
	service.SetAgentPool(pool)
	agent, _ := newFakeAgent("node-a", 4)
	pool.register(agent)
	return store, service, pool, agent
}

// TestScanWorkerUsageRoutesByCallerTurn: the usage event the scan worker
// publishes — the calling turn's session and turn ids, the worker name as
// emitter — resolves through the run's task-turn registration and lands in the
// run session's event log, where the control plane classifies it by emitter.
// This is the routing contract the engine's publication shape relies on.
func TestScanWorkerUsageRoutesByCallerTurn(t *testing.T) {
	store, service, pool, agent := scanUsageHarness(t)
	createStoredSession(t, store, "session-run")
	service.registerSessionTask("run-turn", "session-run")

	pool.forwardAOPFrame(agent, "corr-1", &aop.Event{
		SessionId: "session-run", TurnId: "run-turn", Emitter: "verify",
		Payload: &aop.Event_Usage{Usage: &aop.TokenUsage{InputTokens: 42, OutputTokens: 7, TotalTokens: 49}},
	})

	events, err := store.ListAOPEvents(context.Background(), "session-run", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("run session events = %d, want the worker's usage event", len(events))
	}
	if events[0].GetEmitter() != "verify" || events[0].GetUsage().GetTotalTokens() != 49 {
		t.Fatalf("stored event = emitter %q usage %+v", events[0].GetEmitter(), events[0].GetUsage())
	}
}

// TestSubagentSessionUsageStaysOutOfChatHistory: a verify/sniper task runs
// without a Runtime session, so its own events carry a random session id no
// turn or open session resolves. Those frames stay dropped — the worker's
// republished usage event is how the tokens travel, never the subagent's own
// stream leaking into chat history.
func TestSubagentSessionUsageStaysOutOfChatHistory(t *testing.T) {
	store, service, pool, agent := scanUsageHarness(t)
	createStoredSession(t, store, "session-run")
	service.registerSessionTask("run-turn", "session-run")

	pool.forwardAOPFrame(agent, "corr-1", &aop.Event{
		SessionId: "d03eddcf-random", TurnId: "9f2a-random", Emitter: "verify",
		Payload: &aop.Event_Usage{Usage: &aop.TokenUsage{TotalTokens: 49}},
	})

	for _, session := range []string{"session-run", "d03eddcf-random"} {
		events, err := store.ListAOPEvents(context.Background(), session, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 0 {
			t.Fatalf("session %q events = %d, want the unroutable frame dropped", session, len(events))
		}
	}
}
