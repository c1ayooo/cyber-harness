package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/pkg/testutil/hosttest"
)

// A close must stop the work the session owns, not wait for it.
//
// Saker parks a run by closing the agent session. Before the cancellation
// cascade, a long turn and its background delegation kept running for minutes
// after the park (Saker r_ubdgfto: child-session events continued 541s after
// the settlement), because runSession only observes the session context between
// operations while a Run carries its dispatcher's context. Closing now cancels
// the session's active runs and those of its attached descendants, so the
// following child close and the inbox release run immediately.
func TestCloseSessionCancelsActiveRunsAndAttachedChildren(t *testing.T) {
	runtime := newBareRuntime(t, nil, &runtimeSemanticProvider{})
	started := make(chan string, 2)
	owner := newLoopExtension(lifecycleLoop(func(ctx context.Context, cfg agent.Config) (*agent.Result, error) {
		started <- cfg.SessionID
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	set := hosttest.Set(t, owner)
	if err := set.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close(context.Background()) })
	runtime.agentConfig.Loop = owner.Loop()

	parent, err := runtime.OpenSession(t.Context(), SessionOptions{ID: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	parentID := parent.ID()
	child, err := runtime.OpenSession(t.Context(), SessionOptions{ID: "child", ParentSessionID: parentID, Attached: true})
	if err != nil {
		t.Fatal(err)
	}
	childID := child.ID()
	parentRun, err := parent.Run(t.Context(), RunInput{Message: agent.TextInput("parent task")})
	if err != nil {
		t.Fatal(err)
	}
	childRun, err := child.Run(t.Context(), RunInput{Message: agent.TextInput("child task")})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("runs did not start")
		}
	}

	closeCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	closed := make(chan error, 1)
	go func() { closed <- runtime.CloseSession(closeCtx, parentID, SessionCloseCanceled) }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close waited for the in-flight runs instead of cancelling them: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close did not return while the runs were active")
	}
	if _, err := parentRun.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("parent run = %v, want canceled", err)
	}
	if _, err := childRun.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("child run = %v, want canceled", err)
	}
	// Both identities are released, so a restart may reuse them.
	for _, id := range []string{parentID, childID} {
		reopened, err := runtime.OpenSession(t.Context(), SessionOptions{ID: id})
		if err != nil {
			t.Fatalf("session %q was not released: %v", id, err)
		}
		if err := runtime.CloseSession(t.Context(), reopened.ID(), SessionCloseCompleted); err != nil {
			t.Fatal(err)
		}
	}
}
