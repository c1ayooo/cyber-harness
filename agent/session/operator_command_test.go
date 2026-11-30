package session

import (
	"context"
	"testing"

	aop "github.com/chainreactors/cyber/aop"
	coretool "github.com/chainreactors/cyber/core/tool"
	types "github.com/chainreactors/cyber/core/types"
)

// The direct command channel is the operator's path; the model's bash tool
// reaches the same command registry without that marker. The distinction must
// be structural: no session title or other caller-supplied string takes part.
func TestDirectCommandChannelMarksOperatorExecution(t *testing.T) {
	seen := make(chan bool, 2)
	probe := coretool.Command{
		Name: "operatorprobe",
		Run: func(ctx context.Context, _ *coretool.Execution) (any, error) {
			seen <- coretool.IsOperatorCommand(ctx)
			return "ok", nil
		},
	}
	runtime := newBareRuntime(t, []coretool.Command{probe}, nil)
	if _, err := runtime.OpenSession(t.Context(), SessionOptions{ID: "operator-marker"}); err != nil {
		t.Fatal(err)
	}

	request := &types.CommandProtocolMessage{Message: &types.CommandProtocolMessage_Request{
		Request: &types.CommandRequest{SessionId: "operator-marker", Line: "!operatorprobe"},
	}}
	if err := runtime.HandleCommandNamespace(t.Context(), &aop.Envelope{Id: "direct"}, request, func(*aop.Envelope) error { return nil }); err != nil {
		t.Fatalf("direct command failed: %v", err)
	}
	if !<-seen {
		t.Fatal("the direct command channel did not mark the execution as operator-issued")
	}

	session, err := runtime.session("operator-marker")
	if err != nil {
		t.Fatal(err)
	}
	// This is the same entry a model tool call takes: it calls the session
	// directly, never through the AOP command namespace.
	if _, err := session.Command(t.Context(), "!operatorprobe"); err != nil {
		t.Fatalf("session command failed: %v", err)
	}
	if <-seen {
		t.Fatal("a model-path command was marked as operator-issued")
	}
}
