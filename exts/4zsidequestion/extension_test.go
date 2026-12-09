package sidequestion

// protocolHandler 的表驱动测试（engine 评审丙-1）：六个拒绝分支各断言 code
// 与文案。会话接缝的行为本身在 agent/session 测试里；这里守住的是命名空间
// 这一层——错误类别用 code 表达（SIDE_QUESTION_*），文案只给人读、原样透传。

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/provider"
	agentsession "github.com/chainreactors/cyber/agent/session"
	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	loopext "github.com/chainreactors/cyber/exts/agent"
	promptext "github.com/chainreactors/cyber/exts/prompt"
	sessionext "github.com/chainreactors/cyber/exts/session"
	"github.com/chainreactors/cyber/pkg/testutil/apptest"
)

// loopFunc satisfies agent.Loop without running anything: a side question
// never enters the loop, so a call here means the seam leaked into the main
// line and the test must fail loudly.
type loopFunc func(context.Context, agent.Config) (*agent.Result, error)

func (f loopFunc) Run(ctx context.Context, config agent.Config) (*agent.Result, error) {
	return f(ctx, config)
}

// inertProvider fails the test's premise if the seam ever dials a model: the
// budget branch must refuse before any completion.
type inertProvider struct{}

func (inertProvider) Name() string { return "inert" }

func (inertProvider) ChatCompletion(context.Context, *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	return nil, errors.New("unexpected model request in this test")
}

// scriptedProvider replays scripted answers, then fails.
type scriptedProvider struct {
	mu        sync.Mutex
	responses []*provider.ChatCompletionResponse
	err       error
	index     int
}

func (p *scriptedProvider) Name() string { return "scripted" }

func (p *scriptedProvider) ChatCompletion(context.Context, *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return nil, p.err
	}
	if p.index >= len(p.responses) {
		return nil, errors.New("script exhausted")
	}
	out := p.responses[p.index]
	p.index++
	return out, nil
}

// newRuntime assembles the session graph the same way the node does (apptest
// fixtures + the session extension) and returns the live runtime. p nil means
// no provider is registered.
func newRuntime(t *testing.T, p provider.Provider, pcfg provider.ProviderConfig) *agentsession.Runtime {
	t.Helper()
	fixture := apptest.NewFixture(t, nil, nil)
	if p != nil {
		fixture.Providers.Set(p, pcfg)
	}
	sessions := sessionext.New(agentsession.Config{})
	neverLoop := loopFunc(func(context.Context, agent.Config) (*agent.Result, error) {
		return nil, errors.New("side question must not enter the loop")
	})
	set, err := extension.New(append(apptest.Entries(t, fixture), promptext.New(), loopext.New(neverLoop), sessions)...)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := set.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return sessions.Runtime()
}

// askOnce drives the handler once and returns the refusal it sent back.
func askOnce(t *testing.T, handler aop.NamespaceHandler, ask *AskRequest) *aop.ProtocolMessage {
	t.Helper()
	var reply *aop.Envelope
	send := func(env *aop.Envelope) error { reply = env; return nil }
	message := &ProtocolMessage{}
	if ask != nil {
		message.Message = &ProtocolMessage_Ask{Ask: ask}
	}
	if err := handler(t.Context(), &aop.Envelope{Id: "req-1"}, message, send); err != nil {
		t.Fatalf("handler returned a transport error: %v", err)
	}
	if reply == nil {
		t.Fatal("handler sent no reply")
	}
	unwrapped, err := aop.Unwrap(reply)
	if err != nil {
		t.Fatal(err)
	}
	refusal, ok := unwrapped.(*aop.ProtocolMessage)
	if !ok || refusal.GetProtocolError() == nil {
		t.Fatalf("reply is not a refusal: %T %v", unwrapped, unwrapped)
	}
	return refusal
}

// TestProtocolHandlerRefusals walks every refusal branch at the namespace
// level: the code names the class, the message carries the node's own reason
// verbatim. Budget and output-limit texts are pinned exactly — they are the
// typed sentinels and the operator reads them as-is.
func TestProtocolHandlerRefusals(t *testing.T) {
	// 空运行时（没有任何会话）覆盖两个不入会话的分支。
	empty := newRuntime(t, nil, provider.ProviderConfig{})

	// 预算分支：窗口压到 6000（限 ≈1604 token），超宽问题必超预算；
	// inertProvider 保证预算拒绝发生在任何模型调用之前。
	budget := newRuntime(t, inertProvider{}, provider.ProviderConfig{Model: "t", ContextWindow: 6000})
	if _, err := budget.OpenSession(t.Context(), agentsession.SessionOptions{ID: "s"}); err != nil {
		t.Fatal(err)
	}

	// 输出上限分支：脚本化 provider 回 finish reason=length。
	cut := newRuntime(t, &scriptedProvider{responses: []*provider.ChatCompletionResponse{{
		Choices: []provider.Choice{{Message: provider.TextMessage("assistant", "被截断"), FinishReason: "length"}},
	}}}, provider.ProviderConfig{Model: "t"})
	if _, err := cut.OpenSession(t.Context(), agentsession.SessionOptions{ID: "s"}); err != nil {
		t.Fatal(err)
	}

	// FAILED 分支：provider 直接报错。
	failing := newRuntime(t, &scriptedProvider{err: errors.New("provider 炸了")}, provider.ProviderConfig{Model: "t"})
	if _, err := failing.OpenSession(t.Context(), agentsession.SessionOptions{ID: "s"}); err != nil {
		t.Fatal(err)
	}

	// NO_PROVIDER 分支：显式 Config 不继承注册表，会话没有 provider。
	providerless := newRuntime(t, inertProvider{}, provider.ProviderConfig{Model: "t"})
	if _, err := providerless.OpenSession(t.Context(), agentsession.SessionOptions{ID: "s", Config: &agent.Config{}}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		handler aop.NamespaceHandler
		ask     *AskRequest
		code    string
		text    string
		exact   bool
	}{
		{
			name:    "missing ask is INVALID_ARGUMENT",
			handler: protocolHandler(empty),
			ask:     nil,
			code:    "INVALID_ARGUMENT",
			text:    "a side question request names ask",
			exact:   true,
		},
		{
			name:    "unknown session is NOT_FOUND",
			handler: protocolHandler(empty),
			ask:     &AskRequest{SessionId: "missing", Question: "在吗"},
			code:    "SIDE_QUESTION_NOT_FOUND",
			text:    "is not open on this node",
		},
		{
			name:    "over budget is BUDGET before any model call",
			handler: protocolHandler(budget),
			ask:     &AskRequest{SessionId: "s", Question: strings.Repeat("宽", 5000)},
			code:    "SIDE_QUESTION_BUDGET",
			text:    agentsession.ErrSideQuestionBudget.Error(),
			exact:   true,
		},
		{
			name:    "cut at the output cap is OUTPUT_LIMIT",
			handler: protocolHandler(cut),
			ask:     &AskRequest{SessionId: "s", Question: "现在进展如何"},
			code:    "SIDE_QUESTION_OUTPUT_LIMIT",
			text:    agentsession.ErrSideQuestionOutputLimit.Error(),
			exact:   true,
		},
		{
			name:    "session without provider is NO_PROVIDER",
			handler: protocolHandler(providerless),
			ask:     &AskRequest{SessionId: "s", Question: "现在进展如何"},
			code:    "SIDE_QUESTION_NO_PROVIDER",
			text:    "no model provider on this session",
		},
		{
			name:    "provider failure is FAILED with the reason",
			handler: protocolHandler(failing),
			ask:     &AskRequest{SessionId: "s", Question: "现在进展如何"},
			code:    "SIDE_QUESTION_FAILED",
			text:    "side question completion",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			refusal := askOnce(t, tc.handler, tc.ask)
			if got := refusal.GetProtocolError().GetCode(); got != tc.code {
				t.Fatalf("code = %q want %q", got, tc.code)
			}
			message := refusal.GetProtocolError().GetMessage()
			if tc.exact {
				if message != tc.text {
					t.Fatalf("message = %q want exactly %q", message, tc.text)
				}
				return
			}
			if !strings.Contains(message, tc.text) {
				t.Fatalf("message %q does not carry %q", message, tc.text)
			}
		})
	}
}
