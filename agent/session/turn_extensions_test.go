package session

import (
	"context"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	corehooks "github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/operation"
	coretool "github.com/chainreactors/cyber/core/tool"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	"google.golang.org/protobuf/types/known/anypb"
)

// The hand-off of a turn's control-plane extensions (4zrcin patch 36): the
// request's extensions ride on the run context, so a node extension reads
// per-turn state at tool.before — the boundary the WAF outbound slowdown
// paces at — and a turn that sent none carries nothing forward.

func TestTurnExtensionsRideTheContextAndEmptyIsNoOp(t *testing.T) {
	extensions := []*anypb.Any{{TypeUrl: "type.googleapis.com/example.Payload", Value: []byte(`{}`)}}
	ctx := operation.ContextWithTurnExtensions(context.Background(), extensions)
	if got := operation.TurnExtensionsFromContext(ctx); len(got) != 1 || got[0].GetTypeUrl() != extensions[0].GetTypeUrl() {
		t.Fatalf("TurnExtensionsFromContext = %v, want the attached extension", got)
	}
	if got := operation.TurnExtensionsFromContext(context.Background()); got != nil {
		t.Fatalf("a bare context carries %v", got)
	}
	// Like the tool environment, an empty attach is a no-op: every run starts
	// from its session's own context, so there is no earlier turn's value on it.
	if operation.ContextWithTurnExtensions(context.Background(), nil) != context.Background() {
		t.Fatal("an empty attach must hand back the same context")
	}
	// A nil parent is the case under test; staticcheck flags the nil literal.
	var nilContext context.Context
	if operation.ContextWithTurnExtensions(nilContext, extensions) != nil || operation.TurnExtensionsFromContext(nilContext) != nil {
		t.Fatal("a nil context must stay nil")
	}
}

type probeTool struct{ name string }

func (p *probeTool) Name() string        { return p.name }
func (p *probeTool) Description() string { return "reports the turn extensions it is called under" }
func (p *probeTool) Definition() *aop.ToolDefinition {
	return coretool.Def(p.name, p.Description(), struct{}{})
}
func (p *probeTool) Execute(context.Context, string) (*aop.ToolResult, error) {
	return coretool.TextResult("ok"), nil
}

func TestRunAOPTurnHandsRequestExtensionsToToolCalls(t *testing.T) {
	pacing := &anypb.Any{TypeUrl: "type.googleapis.com/4zrcin.WafSlowdown", Value: []byte(`{"min_interval_ms":1500}`)}
	for _, test := range []struct {
		name       string
		extensions []*anypb.Any
		want       int
	}{
		{name: "the request's extensions reach tool.before", extensions: []*anypb.Any{pacing}, want: 1},
		{name: "a turn without extensions carries none", want: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			seen := make(chan []*anypb.Any, 4)
			var registry *corehooks.Registry
			capture := extension.Func{LoadFunc: func(scope *extension.Scope) error {
				var err error
				if registry, err = extension.Use[*corehooks.Registry](scope); err != nil {
					return err
				}
				toolhooks.Before.On(registry, "test", func(ctx context.Context, _ toolhooks.CallEvent) (toolhooks.Admission, error) {
					select {
					case seen <- operation.TurnExtensionsFromContext(ctx):
					default:
					}
					return toolhooks.Admission{}, nil
				})
				return nil
			}}
			addProbe := func(tools *coretool.ToolRegistry) extension.Extension {
				return extension.Func{LoadFunc: func(*extension.Scope) error {
					_, err := tools.Add(&probeTool{name: "probe"})
					return err
				}}
			}
			scripted := &scriptedProvider{responses: []*provider.ChatCompletionResponse{
				{Choices: []provider.Choice{{Message: &aop.Message{
					Role: "assistant",
					Content: []*aop.Content{{Value: &aop.Content_ToolCall{ToolCall: &aop.ToolCall{
						Id: "call-probe", Name: "probe", Kind: "function",
						Arguments: &aop.EncodedValue{Data: []byte(`{}`), MediaType: aop.JSONMediaType},
					}}}},
				}}}},
				{Choices: []provider.Choice{{Message: provider.TextMessage("assistant", "done")}}},
			}}
			rt := newBareRuntime(t, nil, scripted, addProbe, func(*coretool.ToolRegistry) extension.Extension { return capture })
			// The bare runtime's agent has no hook registry of its own; the one
			// the test host provides is what the handler was subscribed on.
			rt.agentConfig = rt.agentConfig.WithHooks(registry)
			if opened := rt.OpenAOPSession(&aop.OpenSessionRequest{SessionId: "session-1"}); opened.GetAccepted() == nil {
				t.Fatalf("OpenAOPSession = %v", opened)
			}
			ended := make(chan struct{}, 1)
			unsubscribe := rt.Observe(func(event *aop.Event) {
				if event.GetTurnId() == "turn-1" && event.GetTurnEnded() != nil {
					select {
					case ended <- struct{}{}:
					default:
					}
				}
			})
			defer unsubscribe.Cancel()
			response := rt.RunAOPTurn(context.Background(), &aop.RunTurnRequest{
				SessionId: "session-1", TurnId: "turn-1",
				Input:      &aop.Message{Id: "m-1", Role: "user", Content: []*aop.Content{aop.Text("call the probe")}},
				Extensions: test.extensions,
			})
			if response.GetAccepted() == nil {
				t.Fatalf("RunAOPTurn = %v", response)
			}
			select {
			case <-ended:
			case <-time.After(5 * time.Second):
				t.Fatal("the turn did not finish")
			}
			select {
			case got := <-seen:
				if len(got) != test.want {
					t.Fatalf("tool.before saw %d extensions, want %d", len(got), test.want)
				}
				if test.want == 1 && (got[0].GetTypeUrl() != pacing.GetTypeUrl() || string(got[0].GetValue()) != string(pacing.GetValue())) {
					t.Fatalf("tool.before saw %v, want the request's pacing payload verbatim", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the probe tool was never called")
			}
		})
	}
}
