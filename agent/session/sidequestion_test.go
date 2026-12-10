package session

// 旁路提问接缝的测试（agent/session/sidequestion.go）。
// 每条守住一条行为：快照只读、零工具、预算收缩可见、超预算是带类型的错误、
// 主线不受旁路影响。
import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
	coretool "github.com/chainreactors/cyber/core/tool"
	looptool "github.com/chainreactors/cyber/tools/loop"
)

// sideQuestionProvider records every request and replays scripted answers.
type sideQuestionProvider struct {
	mu         sync.Mutex
	requests   []*provider.ChatCompletionRequest
	answers    []*provider.ChatCompletionResponse
	blockAfter int // block the Nth call (1-based) until release; 0 disables
	release    chan struct{}
}

func (p *sideQuestionProvider) Name() string { return "side-question-fixture" }

func (p *sideQuestionProvider) ChatCompletion(ctx context.Context, req *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	index := len(p.requests)
	clone := *req
	_ = clone
	answer := p.answers[0]
	rest := p.answers[1:]
	p.answers = rest
	block := p.blockAfter == index
	p.mu.Unlock()
	if block {
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return answer, nil
}

func (p *sideQuestionProvider) seen() []*provider.ChatCompletionRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*provider.ChatCompletionRequest(nil), p.requests...)
}

func answerWith(text string, usage *aop.TokenUsage) *provider.ChatCompletionResponse {
	return &provider.ChatCompletionResponse{
		Choices: []provider.Choice{{Message: provider.TextMessage("assistant", text), FinishReason: "stop"}},
		Usage:   usage,
	}
}

// TestSideQuestionAnswersFromSnapshotWithoutTools pins the request shape and
// the value object: no tools, the re-derived main system prompt rides first,
// history is replayed before the question, the answer carries usage, and the
// main line's message list is untouched.
func TestSideQuestionAnswersFromSnapshotWithoutTools(t *testing.T) {
	p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{
		answerWith("答案是42", &aop.TokenUsage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12}),
	}}
	rt := newBareRuntime(t, nil, p)
	cfg := rt.agentConfig
	cfg.PromptResolver = fixedPromptResolver("主线系统提示词")
	session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-1", Config: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	session.state.agent.LoadMessages([]*aop.Message{
		provider.TextMessage("user", "主线任务输入"),
		provider.TextMessage("assistant", "主线上一个回答"),
	})
	before := session.MessagesSnapshot()

	answer, err := session.SideQuestion(t.Context(), "现在进展如何", []SideQuestionExchange{
		{Question: "之前问过什么", Answer: "之前答过"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Text != "答案是42" || answer.OmittedToolResults != 0 ||
		answer.InputTokens != 10 || answer.OutputTokens != 2 || answer.TotalTokens != 12 {
		t.Fatalf("answer = %+v", answer)
	}
	requests := p.seen()
	if len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	request := requests[0]
	if len(request.Tools) != 0 {
		t.Fatalf("side question carried tool definitions: %d", len(request.Tools))
	}
	if request.MaxTokens != sideQuestionOutputTokens {
		t.Fatalf("MaxTokens = %d want %d", request.MaxTokens, sideQuestionOutputTokens)
	}
	// The main system prompt rides as the first system message.
	if len(request.Messages) == 0 || request.Messages[0].GetRole() != "system" ||
		provider.MessageText(request.Messages[0]) != "主线系统提示词" {
		t.Fatalf("request has no leading main system prompt: %+v", request.Messages)
	}
	// History replays before the question; the question is last.
	last := request.Messages[len(request.Messages)-1]
	if !strings.Contains(provider.MessageText(last), "现在进展如何") {
		t.Fatalf("last message is not the question: %q", provider.MessageText(last))
	}
	foundHistory := false
	for _, message := range request.Messages {
		if strings.Contains(provider.MessageText(message), "之前问过什么") {
			foundHistory = true
		}
	}
	if !foundHistory {
		t.Fatal("history exchange missing from the request")
	}
	// The main line is untouched.
	after := session.MessagesSnapshot()
	if len(after) != len(before) {
		t.Fatalf("main line changed: %d -> %d", len(before), len(after))
	}
}

// TestSideQuestionElidesOldestToolResultsFirst pins the deterministic budget
// shrink: with a small window, the oldest tool outputs are replaced by
// placeholders and the count rides in the answer.
func TestSideQuestionElidesOldestToolResultsFirst(t *testing.T) {
	p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{answerWith("好", nil)}}
	rt := newBareRuntime(t, nil, p)
	cfg := rt.agentConfig
	cfg.PromptResolver = fixedPromptResolver("主线系统提示词")
	cfg.ContextWindow = 6000 // forces the shrink path; must exceed output+guard
	session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-2", Config: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	bigToolResult := func(callID, name, body string) *aop.Message {
		return &aop.Message{Role: "tool", Content: []*aop.Content{{Value: &aop.Content_ToolResult{ToolResult: &aop.ToolResult{
			CallId: callID, Name: name,
			Output: []*aop.Content{provider.TextMessage("user", body).GetContent()[0]},
		}}}}}
	}
	session.state.agent.LoadMessages([]*aop.Message{
		provider.TextMessage("user", "跑起来"),
		bigToolResult("call-1", "recon", strings.Repeat("x", 4000)),
		bigToolResult("call-2", "scan", strings.Repeat("y", 4000)),
		provider.TextMessage("assistant", "中间结论"),
	})
	answer, err := session.SideQuestion(t.Context(), "要点是什么", nil)
	if err != nil {
		t.Fatal(err)
	}
	request := p.seen()[0]
	omitted := 0
	for _, message := range request.Messages {
		for _, part := range message.GetContent() {
			if result := part.GetToolResult(); result != nil {
				text := provider.MessageText(&aop.Message{Content: result.GetOutput()})
				if strings.Contains(text, "已省略的工具输出") {
					omitted++
					if !strings.Contains(text, result.GetName()) {
						t.Fatalf("placeholder does not name the tool: %q", text)
					}
				} else if len(text) > 1000 {
					t.Fatalf("oversized tool output survived the budget pass: %d chars", len(text))
				}
			}
		}
	}
	if omitted != 2 || answer.OmittedToolResults != int64(omitted) {
		t.Fatalf("omitted = %d counted %d", omitted, answer.OmittedToolResults)
	}
}

// TestSideQuestionBudgetErrorWhenNothingToElide pins the typed failure: plain
// prose too big for the window returns ErrSideQuestionBudget, never a
// truncated silent answer.
func TestSideQuestionBudgetErrorWhenNothingToElide(t *testing.T) {
	p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{answerWith("好", nil)}}
	rt := newBareRuntime(t, nil, p)
	cfg := rt.agentConfig
	cfg.PromptResolver = fixedPromptResolver("主线系统提示词")
	cfg.ContextWindow = 6000 // limit ≈ 1604 tokens; the prose below cannot fit
	session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-3", Config: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	session.state.agent.LoadMessages([]*aop.Message{
		provider.TextMessage("user", strings.Repeat("长", 20000)),
	})
	if _, err := session.SideQuestion(t.Context(), "总结", nil); !errors.Is(err, ErrSideQuestionBudget) {
		t.Fatalf("err = %v want ErrSideQuestionBudget", err)
	}
}

// TestSideQuestionTypedFailures pins the two remaining failure classes as
// typed, errors.Is-recognizable errors (engine review 丙-3/丙-4): the output
// cap is ErrSideQuestionOutputLimit with its text unchanged, and a session
// without a model provider is ErrSideQuestionNoProvider regardless of which
// precondition failed. The extension maps the sentinels onto SIDE_QUESTION_*
// codes; the texts here are what the operator sees.
func TestSideQuestionTypedFailures(t *testing.T) {
	t.Run("output limit is the typed sentinel", func(t *testing.T) {
		p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{{
			Choices: []provider.Choice{{Message: provider.TextMessage("assistant", "被截断的回答"), FinishReason: "length"}},
		}}}
		rt := newBareRuntime(t, nil, p)
		cfg := rt.agentConfig
		cfg.PromptResolver = fixedPromptResolver("主线系统提示词")
		session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-limit", Config: &cfg})
		if err != nil {
			t.Fatal(err)
		}
		_, err = session.SideQuestion(t.Context(), "现在进展如何", nil)
		if !errors.Is(err, ErrSideQuestionOutputLimit) {
			t.Fatalf("err = %v, want ErrSideQuestionOutputLimit", err)
		}
		if err.Error() != ErrSideQuestionOutputLimit.Error() {
			t.Fatalf("text changed: %q", err.Error())
		}
	})
	t.Run("no provider is the typed sentinel", func(t *testing.T) {
		p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{answerWith("好", nil)}}
		rt := newBareRuntime(t, nil, p)
		cfg := rt.agentConfig
		cfg.PromptResolver = fixedPromptResolver("主线系统提示词")
		cfg.Provider = nil // an explicit config keeps its own provider snapshot
		session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-np", Config: &cfg})
		if err != nil {
			t.Fatal(err)
		}
		_, err = session.SideQuestion(t.Context(), "现在进展如何", nil)
		if !errors.Is(err, ErrSideQuestionNoProvider) {
			t.Fatalf("err = %v, want ErrSideQuestionNoProvider", err)
		}
		if !strings.Contains(err.Error(), "side-np") {
			t.Fatalf("session id missing from the reason: %q", err.Error())
		}
	})
}

// TestSideQuestionAnswersToolCallWithRefusal pins the zero-tool seam: a model
// that tries to call tools gets the fixed refusal, and nothing executes.
func TestSideQuestionAnswersToolCallWithRefusal(t *testing.T) {
	response := &provider.ChatCompletionResponse{
		Choices: []provider.Choice{{Message: &aop.Message{Role: "assistant", Content: []*aop.Content{
			{Value: &aop.Content_ToolCall{ToolCall: &aop.ToolCall{Name: "bash"}}},
		}}, FinishReason: "tool_use"}},
	}
	p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{response}}
	rt := newBareRuntime(t, nil, p)
	session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-4"})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := session.SideQuestion(t.Context(), "帮我删个文件", nil)
	if err != nil {
		t.Fatal(err)
	}
	if answer.Text != sideQuestionToolUseReply {
		t.Fatalf("tool-use answer = %q", answer.Text)
	}
}

// TestSideQuestionRejectsClosedAndEmpty pins input guards: a closed session
// and an empty question are explicit errors.
func TestSideQuestionRejectsClosedAndEmpty(t *testing.T) {
	p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{answerWith("好", nil)}}
	rt := newBareRuntime(t, nil, p)
	session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-5"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.SideQuestion(t.Context(), "  ", nil); err == nil {
		t.Fatal("empty question accepted")
	}
	if err := rt.CloseSession(t.Context(), "side-5", SessionCloseCanceled); err != nil {
		t.Fatal(err)
	}
	if _, err := session.SideQuestion(t.Context(), "还在吗", nil); err == nil {
		t.Fatal("closed session accepted a question")
	}
	if _, err := rt.SideQuestionSession("side-missing"); err == nil {
		t.Fatal("unknown session id resolved")
	}
	// A closed session is off the node: resolving it is the explicit error.
	if _, err := rt.SideQuestionSession("side-5"); err == nil {
		t.Fatal("closed session resolved")
	}
}

// TestSideQuestionDuringRunningMainLine pins the contention contract: while
// the main turn sits on a blocked provider call, the side question still
// answers from the snapshot, and the main request carried tools while the
// side request did not.
func TestSideQuestionDuringRunningMainLine(t *testing.T) {
	p := &sideQuestionProvider{answers: []*provider.ChatCompletionResponse{
		{Choices: []provider.Choice{{Message: provider.TextMessage("assistant", "主线回复"), FinishReason: "stop"}}},
		answerWith("旁路回复", nil),
	}, blockAfter: 1}
	p.release = make(chan struct{})
	rt := newBareRuntime(t, []coretool.Command{looptool.NewCommand()}, p)
	session, err := rt.OpenSession(t.Context(), SessionOptions{ID: "side-6"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		run, runErr := session.Run(t.Context(), RunInput{Message: agent.TextInput("主线任务")})
		if runErr == nil && run == nil {
			runErr = fmt.Errorf("nil run")
		}
		done <- runErr
	}()
	// Wait until the main turn is sitting on the provider call.
	for i := 0; len(p.seen()) < 1 && i < 400; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if len(p.seen()) != 1 {
		t.Fatal("main turn never reached the provider")
	}
	answer, err := session.SideQuestion(t.Context(), "主线卡住了吗", nil)
	if err != nil {
		t.Fatalf("side question blocked by the running main line: %v", err)
	}
	if answer.Text != "旁路回复" {
		t.Fatalf("side answer = %q", answer.Text)
	}
	sideRequest := p.seen()[1]
	if len(sideRequest.Tools) != 0 {
		t.Fatal("side request carried tools during a main run")
	}
	close(p.release)
	if err := <-done; err != nil {
		t.Fatalf("main run failed: %v", err)
	}
}
