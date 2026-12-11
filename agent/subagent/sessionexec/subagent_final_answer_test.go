package sessionexec

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent"
	agenthooks "github.com/chainreactors/cyber/agent/hooks"
	"github.com/chainreactors/cyber/agent/inbox"
	"github.com/chainreactors/cyber/agent/provider"
	"github.com/chainreactors/cyber/agent/subagent"
	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/operation"
	coretool "github.com/chainreactors/cyber/core/tool"
)

// The marker sits past the start of the prompt, which the tool turns into the
// child's display name and quotes back to the parent in "Started subagent %q":
// at the front it would make the parent's own tool result look like a child
// request.
const (
	childTask   = "Analyze the captured frames offline and write up what holds. MARKER-child-task"
	childReport = "child report"
)

// A parent that delegated in the background and then gave a final answer is not
// finished while the child runs. The child is a producer on the parent's inbox,
// so the loop holds the answer, reads the report at the next turn and the model
// can use it. That is the contract the tool description states ("a final answer
// does not end the task"); before it was stated, a Saker executor wrapped up
// while its async child was still working and its supervisor took the open wait
// for idling (r_ubdgfto, 2026-12-11).
//
// Both background modes share the path (every non-sync child registers the
// producer), so each is run. The child is held in its first model call until
// the parent has actually started waiting at its final answer, so the order the
// promise depends on is forced rather than raced.
func TestFinalAnswerWaitsForBackgroundChildReport(t *testing.T) {
	for _, mode := range []subagent.Mode{subagent.Async, subagent.Fork} {
		t.Run(string(mode), func(t *testing.T) {
			const parentSession = "parent-session"
			mailbox := inbox.NewBuffered(agent.DefaultInboxCapacity)
			defer mailbox.Close()

			registry := hooks.New()
			parentWaiting := make(chan struct{})
			waitingOnce := sync.OnceFunc(func() { close(parentWaiting) })
			agenthooks.InboxWait.On(registry, "test.parent-waiting", func(_ context.Context, event agenthooks.InboxWaitEvent) (struct{}, error) {
				if event.Waiting && event.SessionID == parentSession {
					waitingOnce()
				}
				return struct{}{}, nil
			})

			releaseChild := make(chan struct{})
			release := sync.OnceFunc(func() { close(releaseChild) })
			var mu sync.Mutex
			var parentRequests []*provider.ChatCompletionRequest
			llm := &callbackProvider{fn: func(ctx context.Context, req *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
				// A child's first request ends with its task as a user message;
				// a parent request ends with its input, a tool result or the
				// child's report.
				last := req.Messages[len(req.Messages)-1]
				if last.Role == "user" && strings.Contains(provider.MessageText(last), "MARKER-child-task") {
					select {
					case <-releaseChild:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					return chatResponse(newTextMessage("assistant", childReport)), nil
				}
				mu.Lock()
				parentRequests = append(parentRequests, req)
				call := len(parentRequests)
				mu.Unlock()
				switch call {
				case 1:
					return chatResponse(spawnChildMessage(mode)), nil
				case 2:
					// The main line is done while the child is still working.
					return chatResponse(newTextMessage("assistant", "main line done")), nil
				case 3:
					return chatResponse(newTextMessage("assistant", "used the child report")), nil
				}
				return nil, fmt.Errorf("the parent made a fourth model call")
			}}

			cfg := agent.Config{Loop: agent.StandardLoop{}, Provider: llm, Model: "test-model",
				SessionID: parentSession, Inbox: mailbox, Hooks: registry}
			tool := newSubagentTestTool(t, cfg)
			// Runs before the tool's own cleanup (LIFO), so a parent that never
			// waits still lets its child finish instead of hanging Close.
			t.Cleanup(release)
			cfg.Tools = newTestTools(t, tool.Tool)

			go func() {
				// The parent is held at its final answer: only now may the
				// child finish.
				<-parentWaiting
				release()
			}()

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			result, err := agent.NewAgent(cfg).Run(ctx, agent.TextInput("start the main line"))
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if result.Output != "used the child report" {
				t.Fatalf("result = %q, want the answer written after the child's report", result.Output)
			}
			mu.Lock()
			if len(parentRequests) != 3 {
				requests := len(parentRequests)
				mu.Unlock()
				t.Fatalf("parent model calls = %d, want 3 (delegate, final answer, after the report)", requests)
			}
			third := parentRequests[2]
			mu.Unlock()
			if !requestCarriesText(third, "<subagent_completion") || !requestCarriesText(third, childReport) {
				t.Fatalf("the parent's third request does not carry the child's report: %#v", third.Messages)
			}
			if n := mailbox.ActiveProducers(); n != 0 {
				t.Fatalf("%d inbox producers left behind after the child reported", n)
			}
		})
	}
}

// sync is the foreground mode: the answer returns inside the call and nothing
// stays on the parent's inbox, so the background promise does not reach it.
// Pins the scope the description states.
func TestSyncChildReturnsInlineAndLeavesNoBackgroundReport(t *testing.T) {
	mailbox := inbox.NewBuffered(agent.DefaultInboxCapacity)
	defer mailbox.Close()
	parent := agent.NewAgent(agent.Config{Loop: agent.StandardLoop{},
		Provider:  &scriptedProvider{responses: []*provider.ChatCompletionResponse{chatResponse(newTextMessage("assistant", "child result"))}},
		Model:     "test-model",
		SessionID: "parent-session",
		Inbox:     mailbox,
	})
	tool := newSubagentTestTool(t, parent.Cfg)
	ctx := operation.ContextWithInvocation(agent.ContextWithToolAgentConfig(t.Context(), parent.Cfg), operation.Invocation{CallID: "spawn-sync"})
	result, err := tool.Execute(ctx, `{"mode":"sync","prompt":"do the work"}`)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got := coretool.ResultText(result); !strings.Contains(got, "<subagent_result") || !strings.Contains(got, "child result") {
		t.Fatalf("result = %q, want the child's answer in the call", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for mailbox.ActiveProducers() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := mailbox.ActiveProducers(); n != 0 {
		t.Fatalf("a sync child left %d inbox producers behind", n)
	}
	if mailbox.Len() != 0 {
		t.Fatalf("a sync child queued a background report: %#v", mailbox.Drain())
	}
}

func spawnChildMessage(mode subagent.Mode) *aop.Message {
	args := fmt.Sprintf(`{"mode":%q,"prompt":%q}`, mode, childTask)
	return &aop.Message{Role: "assistant", Content: []*aop.Content{
		aop.Text("delegating"),
		{Value: &aop.Content_ToolCall{ToolCall: &aop.ToolCall{
			Id:        "spawn",
			Name:      "subagent",
			Kind:      "function",
			Arguments: &aop.EncodedValue{Data: []byte(args), MediaType: aop.JSONMediaType},
		}}},
	}}
}

func requestCarriesText(req *provider.ChatCompletionRequest, want string) bool {
	for _, msg := range req.Messages {
		if strings.Contains(provider.MessageText(msg), want) {
			return true
		}
	}
	return false
}
