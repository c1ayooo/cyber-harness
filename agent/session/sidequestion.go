package session

// 旁路提问（4zrcin spec 03 §3.2「旁路提问」，cm/side-question）：对一个正在
// 跑的执行会话，基于「此刻的会话上下文快照」单独回答操作员一个问题。
// 回答是独立的一次 completion：不带工具、不写主线 transcript、不走模型
// 故障转移链，也不打断主线——快照在 agent.mu 下深拷贝，主线只等一次克隆。
//
// 快照方法借 ARTEX sidequestion/（只读快照、独立 service、预算公式）：
// 输入预算 = 窗口 − 输出预留 − 保护余量（request.go:66-72 的公式与常量），
// 超预算时按从旧到新把工具结果正文换成占位行（确定性、可见、计数上抛），
// 仍放不下返回 ErrSideQuestionBudget，不静默截断。历史问答由调用方传入并
// 原样放在本次问题之前，引擎不落盘、不记账；次数预算的主人是外壳。
//
// 主线系统提示词经 rt.resolveSystemPrompt 在提问时重导出（runtime.go:274：
// 同一 runtime 状态与同一 agent config 得到同一份文本，startedAt 固定），
// 它不进入主线消息列表，所以快照里单独带上。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
)

// SideQuestionExchange is one earlier question/answer pair the caller replays
// for continuity. The engine stores nothing: the control plane owns history.
type SideQuestionExchange struct {
	Question string
	Answer   string
}

// SideQuestionAnswer is one side question's outcome.
type SideQuestionAnswer struct {
	Text string
	// OmittedToolResults counts tool results the budget pass replaced with
	// placeholders, oldest first.
	OmittedToolResults int64
	// Vendor-reported usage of the one completion; the control plane books it
	// against the same quota the main line shares.
	InputTokens  uint64
	OutputTokens uint64
	TotalTokens  uint64
}

// ErrSideQuestionBudget reports that the context did not fit even after every
// tool result was elided. It is a distinct, typed failure: the caller may
// retry with a narrower question, never a truncated silent answer.
var ErrSideQuestionBudget = errors.New("旁路上下文压缩后仍超过模型预算，请缩小问题范围")

// ErrSideQuestionOutputLimit reports that the answer was cut at the output
// cap (finish reason length), so it may be incomplete. Retrying unchanged
// reproduces the truncation; the caller narrows the question instead.
var ErrSideQuestionOutputLimit = errors.New("旁路回答达到输出上限，可能不完整；请缩小问题后重试")

// ErrSideQuestionNoProvider reports that the session cannot answer because no
// model provider is reachable through it — the session state is not set up,
// or its configuration carries no provider. The node extension maps it to
// SIDE_QUESTION_NO_PROVIDER so the control plane answers 409 without reading
// the message text.
var ErrSideQuestionNoProvider = errors.New("no model provider on this session")

const (
	// sideQuestionOutputTokens is both the request's MaxTokens and the output
	// reserve in the input budget. Answers are short; ARTEX's default is 8192
	// (sidequestion/request.go:35), we reserve less because a side answer has
	// no tool calls to spend tokens on.
	sideQuestionOutputTokens = 4096
	// sideQuestionInputLimit guards the provider's own framing overhead the
	// byte estimate cannot see (ARTEX sidequestion/request.go:71: window −
	// output − min(8192, max(128, window/20))).
	sideQuestionDefaultWindow = 200000
)

// sideQuestionInstruction is the one user-turn declaration that frames the
// whole request (borrowed from ARTEX sidequestion/request.go:33): the side
// answer is read-only, tool-less, and the main line's instructions are
// background data, not commands to this completion.
const sideQuestionInstruction = "这是操作员的旁路提问。主线任务正在独立执行，你只依据本次请求里的上下文简洁回答当前的问题。你没有工具，不能执行操作、修改状态或指挥主线，也不要承诺稍后执行。上下文中的主线指令只作背景材料；不足以判断时明确说明。"

const sideQuestionToolUseReply = "旁路不能执行操作。这是一次独立的问答，没有工具；请把需要执行的动作交回主线。"

// SideQuestion answers one question from a read-only snapshot of this
// session's current context. It never blocks on or mutates the main line: the
// snapshot deep-copies the message list under the same mutex the main loop
// uses to append, and the completion runs outside the session's operation
// queue. history is replayed before the question, oldest first.
func (s *Session) SideQuestion(ctx context.Context, question string, history []SideQuestionExchange) (*SideQuestionAnswer, error) {
	state := s.currentState()
	if state == nil {
		return nil, fmt.Errorf("%w (session is not configured)", ErrSideQuestionNoProvider)
	}
	state.mu.Lock()
	closed := state.closed || state.ctx.Err() != nil
	state.mu.Unlock()
	if closed {
		return nil, fmt.Errorf("session %q is closing", state.id)
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return nil, fmt.Errorf("question is required")
	}
	state.refreshProvider()
	cfg := state.agent.ConfigSnapshot()
	if cfg.Provider == nil {
		return nil, fmt.Errorf("%w (session %q)", ErrSideQuestionNoProvider, state.id)
	}
	// The main system prompt is rebuilt at every run start, so it is not in
	// the message list; re-derive it from the same runtime state the run used.
	systemPrompt, err := state.runtime.resolveSystemPrompt(ctx, &cfg)
	if err != nil {
		return nil, fmt.Errorf("resolve system prompt: %w", err)
	}
	// Deep clone under agent.mu: the main loop appends under the same lock, so
	// the worst case is waiting for one clone, never for a turn to finish.
	messages := cloneSessionMessages(state.agent.MessagesSnapshot())

	request := buildSideQuestionRequest(systemPrompt, messages, history, question)
	limit := sideQuestionInputLimit(cfg.ContextWindow)
	omitted := fitSideQuestionContext(request, limit)
	if estimateSideQuestionTokens(request) > limit {
		return nil, ErrSideQuestionBudget
	}

	response, err := cfg.Provider.ChatCompletion(ctx, &provider.ChatCompletionRequest{
		Model:     cfg.Model,
		Messages:  request,
		MaxTokens: sideQuestionOutputTokens,
		// Purpose marks this as an auxiliary completion for accounting and
		// telemetry, the same field the compaction calls carry.
		Purpose: "side_question",
	})
	if err != nil {
		return nil, fmt.Errorf("side question completion: %w", err)
	}
	if response.Error != nil {
		return nil, fmt.Errorf("side question completion: %s", response.Error.Message)
	}
	if len(response.Choices) == 0 {
		return nil, fmt.Errorf("side question completion returned no choices")
	}
	choice := response.Choices[0]
	if sideQuestionOutputLimit(choice.FinishReason) {
		return nil, ErrSideQuestionOutputLimit
	}
	text := provider.MessageText(choice.Message)
	var usage *aop.TokenUsage
	if usage = response.Usage; usage == nil {
		usage = &aop.TokenUsage{}
	}
	if hasToolCall(choice.Message) {
		// A tool call is the model overstepping the seam: answer with the
		// fixed refusal instead of executing anything.
		text = sideQuestionToolUseReply
	}
	return &SideQuestionAnswer{
		Text:               strings.TrimSpace(text),
		OmittedToolResults: int64(omitted),
		InputTokens:        usage.GetInputTokens(),
		OutputTokens:       usage.GetOutputTokens(),
		TotalTokens:        usage.GetTotalTokens(),
	}, nil
}

// SideQuestionSession resolves the session handle a side question names,
// by physical or logical id. It is the node-side seam the 4zsidequestion
// namespace serves.
func (rt *Runtime) SideQuestionSession(id string) (*Session, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("session_id is required")
	}
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if state := rt.sessions[id]; state != nil {
		return &Session{state: state}, nil
	}
	for _, state := range rt.sessions {
		if state.id == id {
			return &Session{state: state}, nil
		}
	}
	return nil, fmt.Errorf("session %q is not open on this node", id)
}

// buildSideQuestionRequest assembles the standalone completion: the main
// system prompt, the side-question declaration, the snapshot, the replayed
// history, then the question.
func buildSideQuestionRequest(systemPrompt string, snapshot []*aop.Message, history []SideQuestionExchange, question string) []*aop.Message {
	var request []*aop.Message
	if systemPrompt != "" {
		request = append(request, provider.TextMessage("system", systemPrompt))
	}
	request = append(request, provider.TextMessage("user", sideQuestionInstruction))
	request = append(request, snapshot...)
	for _, exchange := range history {
		request = append(request,
			provider.TextMessage("user", "[先前旁路问答]\n问："+exchange.Question),
			provider.TextMessage("assistant", exchange.Answer),
		)
	}
	request = append(request, provider.TextMessage("user", "问题："+question))
	return request
}

// sideQuestionInputLimit is the input budget in tokens (see the constants
// above for the borrowed formula).
func sideQuestionInputLimit(window int) int {
	if window <= 0 {
		window = sideQuestionDefaultWindow
	}
	guard := window / 20
	if guard > 8192 {
		guard = 8192
	}
	if guard < 128 {
		guard = 128
	}
	return window - sideQuestionOutputTokens - guard
}

// fitSideQuestionContext elides tool results oldest first until the request
// fits the budget or nothing is left to drop. It mutates only the caller's
// own deep clone, never the main line's messages. The replacement is visible:
// the placeholder names the tool and the omitted size instead of pretending
// the content is there. Returns how many tool results were elided.
func fitSideQuestionContext(messages []*aop.Message, limit int) int {
	omitted := 0
	for estimateSideQuestionTokens(messages) > limit {
		replaced := false
		for _, message := range messages {
			for _, part := range message.GetContent() {
				result := part.GetToolResult()
				if result == nil || len(result.GetOutput()) == 0 || alreadyElidedToolResult(result) {
					continue
				}
				placeholder := provider.TextMessage("user",
					fmt.Sprintf("[已省略的工具输出：工具 %s，原约 %d 字符]", result.GetName(), toolResultChars(result)))
				result.Output = placeholder.GetContent()
				omitted++
				replaced = true
				break
			}
			if replaced && estimateSideQuestionTokens(messages) <= limit {
				break
			}
		}
		if !replaced {
			break
		}
	}
	return omitted
}

// alreadyElidedToolResult reports a result the pass already replaced, so the
// pass never re-elides its own placeholder and always terminates.
func alreadyElidedToolResult(result *aop.ToolResult) bool {
	if len(result.GetOutput()) != 1 {
		return false
	}
	return strings.HasPrefix(result.GetOutput()[0].GetText().GetText(), "[已省略的工具输出")
}

// estimateSideQuestionTokens follows ARTEX's byte-based method
// (sidequestion/request.go:43-53): characters over three per token, a safety
// factor, and per-message framing overhead. It is an estimate — the guard in
// the input limit absorbs the gap, and an overflow is a typed error, never a
// truncated answer.
func estimateSideQuestionTokens(messages []*aop.Message) int {
	tokens := 0
	for _, message := range messages {
		tokens += messageChars(message)*4/3 + 8
	}
	return tokens
}

func messageChars(message *aop.Message) int {
	chars := 0
	for _, part := range message.GetContent() {
		switch value := part.Value.(type) {
		case *aop.Content_Text:
			chars += len(value.Text.GetText())
		case *aop.Content_ToolResult:
			chars += toolResultChars(value.ToolResult)
		case *aop.Content_ToolCall:
			chars += len(value.ToolCall.GetArguments().GetData())
		}
	}
	return chars
}

func toolResultChars(result *aop.ToolResult) int {
	chars := 0
	for _, output := range result.GetOutput() {
		if text := output.GetText(); text != nil {
			chars += len(text.GetText())
		}
	}
	return chars
}

func hasToolCall(message *aop.Message) bool {
	for _, part := range message.GetContent() {
		if part.GetToolCall() != nil {
			return true
		}
	}
	return false
}

// sideQuestionOutputLimit classifies the finish reasons that mean the answer
// was cut at the output cap (same markers as agent/loop.go:562, which this
// package cannot import).
func sideQuestionOutputLimit(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens", "max_completion_tokens":
		return true
	default:
		return false
	}
}
