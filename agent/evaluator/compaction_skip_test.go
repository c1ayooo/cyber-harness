package evaluator

import (
	"context"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
)

// recordingAgentProvider answers every executor turn and keeps the requests so
// a test can see what the next round was given.
type recordingAgentProvider struct {
	requests []*provider.ChatCompletionRequest
}

func (p *recordingAgentProvider) Name() string { return "recording" }

func (p *recordingAgentProvider) ChatCompletion(_ context.Context, request *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.requests = append(p.requests, request)
	return &provider.ChatCompletionResponse{
		Choices: []provider.Choice{{Message: provider.TextMessage("assistant", "done")}},
	}, nil
}

// skipReasonProvider gives the first judgement inherit_context=false and ends
// the loop on the second; every non-judgement request (a compaction summary) is
// answered with summary.
type skipReasonProvider struct {
	judgements int
	summary    string
}

func (p *skipReasonProvider) Name() string { return "skip-reason" }

func (p *skipReasonProvider) ChatCompletion(_ context.Context, request *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	if hasTool(request, "verdict") {
		p.judgements++
		if p.judgements == 1 {
			return verdictWithInherit(false, true, "not yet", false), nil
		}
		return verdictWithInherit(true, false, "met", true), nil
	}
	return &provider.ChatCompletionResponse{
		Choices: []provider.Choice{{Message: provider.TextMessage("assistant", p.summary)}},
	}, nil
}

func requestCarriesUserText(request *provider.ChatCompletionRequest, want string) bool {
	for _, message := range request.Messages {
		if message.Role == "user" && strings.Contains(provider.MessageText(message), want) {
			return true
		}
	}
	return false
}

func messagesContainText(messages []*aop.Message, want string) bool {
	for _, message := range messages {
		if strings.Contains(provider.MessageText(message), want) {
			return true
		}
	}
	return false
}

// A compaction request that finds nothing to summarize is not a summarizer
// failure. The loop treated it as one and reset the agent, so a session whose
// history after the brief was under KeepRecentTokens lost the brief and the
// whole conversation on the first inherit_context=false verdict — worse than
// the pre-H2 behavior, which summarized the brief instead of discarding it.
func TestEvalLoopKeepsContextWhenCompactionHasNothingToDo(t *testing.T) {
	brief := strings.Repeat("x", 100000) // alone larger than KeepRecentTokens
	briefMessage := provider.TextMessage("user", brief)
	history := provider.TextMessage("assistant", "earlier answer")
	executor := &recordingAgentProvider{}
	judge := &skipReasonProvider{}
	ag := agent.NewAgent(agent.Config{
		Loop:     agent.StandardLoop{},
		Provider: executor,
		Model:    "test",
		Compaction: agent.CompactionSettings{
			KeepRecentTokens: 20000,
			ReserveTokens:    16384,
		},
	})
	ag.LoadMessages([]*aop.Message{briefMessage, history})

	_, verdict, err := RunWithEval(context.Background(), ag,
		NewLoopConfig(judge, "test", nil, evalCompactionPrompts{}, "finish the task", "finish the task", "2"))
	if err != nil {
		t.Fatalf("RunWithEval() error = %v", err)
	}
	if verdict == nil || !verdict.Pass {
		t.Fatalf("verdict = %+v", verdict)
	}
	if judge.judgements != 2 {
		t.Fatalf("judgements = %d, want the loop to continue past the skipped compaction", judge.judgements)
	}

	messages := ag.MessagesSnapshot()
	if len(messages) == 0 || messages[0] != briefMessage || provider.MessageText(messages[0]) != brief {
		t.Fatalf("compaction without work cleared the session brief: %d messages", len(messages))
	}
	if !messagesContainText(messages, "earlier answer") {
		t.Fatalf("compaction without work dropped history: %#v", messages)
	}
	if len(executor.requests) < 2 || !requestCarriesUserText(executor.requests[len(executor.requests)-1], "keep going") {
		t.Fatalf("feedback was not injected after the skipped compaction: %d requests", len(executor.requests))
	}
}

// A summary that is not smaller than the history it replaces leaves compaction
// with nothing to gain; the context must survive so the next round can work on
// it. This used to take the same reset path as a summarizer failure.
func TestEvalLoopKeepsContextWhenCompactionDoesNotReduce(t *testing.T) {
	briefMessage := provider.TextMessage("user", "task brief")
	executor := &recordingAgentProvider{}
	judge := &skipReasonProvider{summary: strings.Repeat("y", 400)}
	ag := agent.NewAgent(agent.Config{
		Loop:     agent.StandardLoop{},
		Provider: executor,
		Model:    "test",
		Compaction: agent.CompactionSettings{
			KeepRecentTokens: 5,
			ReserveTokens:    16384,
		},
	})
	ag.LoadMessages([]*aop.Message{
		briefMessage,
		provider.TextMessage("assistant", "short history"),
		provider.TextMessage("user", "older question"),
		provider.TextMessage("assistant", "recent answer"),
	})

	_, verdict, err := RunWithEval(context.Background(), ag,
		NewLoopConfig(judge, "test", nil, evalCompactionPrompts{}, "finish the task", "finish the task", "2"))
	if err != nil {
		t.Fatalf("RunWithEval() error = %v", err)
	}
	if verdict == nil || !verdict.Pass {
		t.Fatalf("verdict = %+v", verdict)
	}

	messages := ag.MessagesSnapshot()
	if len(messages) == 0 || messages[0] != briefMessage || provider.MessageText(messages[0]) != "task brief" {
		t.Fatalf("compaction that did not reduce the context cleared it: %d messages", len(messages))
	}
	if !messagesContainText(messages, "recent answer") {
		t.Fatalf("compaction that did not reduce the context dropped history: %#v", messages)
	}
	if len(executor.requests) < 2 || !requestCarriesUserText(executor.requests[len(executor.requests)-1], "keep going") {
		t.Fatalf("feedback was not injected after the ineffective compaction: %d requests", len(executor.requests))
	}
}
