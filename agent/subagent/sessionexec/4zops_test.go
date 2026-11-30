package sessionexec

// The control-plane ops face reads the tool's live registry: Instances is the
// structured projection the 4zsubagentops namespace serves, StopForSession is
// its kill. These tests pin the operator-visible contract — parent-session
// scoping, the fields a console shows, and that a kill from the wrong parent
// or of an unknown id is refused — because the model-facing list/kill actions
// do not carry a session scope to enforce.

import (
	"context"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/provider"
	"github.com/chainreactors/cyber/agent/subagent"
	"github.com/chainreactors/cyber/core/operation"
)

// holdProvider keeps a spawned child mid-flight until the test releases it, so
// the registry snapshot is deterministic instead of racing the model round.
type holdProvider struct {
	release chan struct{}
}

func (p *holdProvider) Name() string { return "hold" }
func (p *holdProvider) ChatCompletion(ctx context.Context, _ *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	select {
	case <-p.release:
		return chatResponse(newTextMessage("assistant", "done")), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func holdParent() (*agent.Agent, chan struct{}) {
	release := make(chan struct{})
	return agent.NewAgent(agent.Config{Loop: agent.StandardLoop{}, Provider: &holdProvider{release: release}, Model: "test", SessionID: "parent-session"}), release
}

func spawnAndWait(t *testing.T, tool *Tool, parent *agent.Agent, arguments string) {
	t.Helper()
	ctx := operation.ContextWithInvocation(agent.ContextWithToolAgentConfig(context.Background(), parent.Cfg), operation.Invocation{CallID: "spawn"})
	if _, err := tool.Execute(ctx, arguments); err != nil {
		t.Fatalf("Execute(%s) error = %v", arguments, err)
	}
}

func waitForInstances(t *testing.T, tool *Tool, parent string, want int) []InstanceSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := tool.Instances(parent); len(got) == want {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("Instances(%q) never reached %d entries: %v", parent, want, tool.Instances(parent))
	return nil
}

func TestInstancesScopesByParentSession(t *testing.T) {
	parent, release := holdParent()
	tool := newSubagentTestTool(t, parent.Cfg)
	defer tool.closeRuntime(context.Background())

	spawnAndWait(t, tool.Tool, parent, `{"mode":"async","label":"worker","prompt":"do work"}`)
	instances := waitForInstances(t, tool.Tool, "parent-session", 1)
	got := instances[0]
	if got.Label != "worker" || got.Type != "" || got.Mode != "async" || got.Status != "running" {
		t.Fatalf("instance = %+v, want label=worker anonymous async running", got)
	}
	if got.SessionID == "" || got.StartedAt.IsZero() {
		t.Fatalf("instance = %+v, want session id and start time", got)
	}
	if other := tool.Instances("other-session"); len(other) != 0 {
		t.Fatalf("another parent saw %v, want nothing", other)
	}
	if all := tool.Instances(""); len(all) != 1 {
		t.Fatalf("unscoped Instances = %v, want the one live child", all)
	}

	close(release)
	waitForInstances(t, tool.Tool, "parent-session", 0)
}

func TestInstancesReportsNamedType(t *testing.T) {
	parent, release := holdParent()
	tool := newSubagentTestTool(t, parent.Cfg)
	defer tool.closeRuntime(context.Background())
	if _, err := tool.registry.Add(subagent.Subagent{
		Name: "verify", Description: "verify a finding", DefaultMode: subagent.Async,
		Prepare: func(_ context.Context, cfg agent.Config, input subagent.Input) (agent.Config, string, error) {
			return cfg, input.Prompt, nil
		},
	}); err != nil {
		t.Fatalf("register verify: %v", err)
	}

	spawnAndWait(t, tool.Tool, parent, `{"mode":"async","name":"verify","prompt":"verify it"}`)
	named := waitForInstances(t, tool.Tool, "parent-session", 1)
	if named[0].Type != "verify" {
		t.Fatalf("named instance type = %q, want verify", named[0].Type)
	}
	close(release)
	waitForInstances(t, tool.Tool, "parent-session", 0)
}

func TestStopForSessionCancelsAndRejects(t *testing.T) {
	parent, _ := holdParent()
	tool := newSubagentTestTool(t, parent.Cfg)
	defer tool.closeRuntime(context.Background())

	spawnAndWait(t, tool.Tool, parent, `{"mode":"async","label":"victim","prompt":"do work"}`)
	instances := waitForInstances(t, tool.Tool, "parent-session", 1)
	id := instances[0].SessionID

	if err := tool.StopForSession("wrong-parent", id); err == nil {
		t.Fatal("kill from another parent must be refused")
	}
	if err := tool.StopForSession("parent-session", "no-such-session"); err == nil {
		t.Fatal("kill of an unknown id must be refused")
	}
	if err := tool.StopForSession("parent-session", id); err != nil {
		t.Fatalf("StopForSession() error = %v", err)
	}
	waitForInstances(t, tool.Tool, "parent-session", 0)
}

// The ticket's contract: 终止后该子代理停止，父回合继续. The child binds the
// parent's lifetime when it spawns, so the test pins exactly that binding's
// direction — the kill cancels the child, not the parent whose context it
// borrowed. An async child already returned its tool result, so the parent
// turn is running its next work while this kill lands.
func TestStopForSessionLeavesParentAlive(t *testing.T) {
	parentCtx, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	parent := agent.NewAgent(agent.Config{Loop: agent.StandardLoop{}, Provider: &holdProvider{release: make(chan struct{})}, Model: "test", SessionID: "parent-session", Lifetime: parentCtx})
	tool := newSubagentTestTool(t, parent.Cfg)
	defer tool.closeRuntime(context.Background())

	spawnAndWait(t, tool.Tool, parent, `{"mode":"async","label":"victim","prompt":"do work"}`)
	id := waitForInstances(t, tool.Tool, "parent-session", 1)[0].SessionID
	if err := tool.StopForSession("parent-session", id); err != nil {
		t.Fatalf("StopForSession() error = %v", err)
	}
	waitForInstances(t, tool.Tool, "parent-session", 0)
	if err := parentCtx.Err(); err != nil {
		t.Fatalf("parent context canceled by the child's kill: %v", err)
	}
}
