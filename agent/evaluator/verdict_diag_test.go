package evaluator

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/telemetry"
)

// countingProvider answers every call with the same response, so a test can
// assert how many attempts a failure costs and which request each attempt sent.
type countingProvider struct {
	response *provider.ChatCompletionResponse
	calls    int
	requests []*provider.ChatCompletionRequest
}

func (p *countingProvider) Name() string { return "counting" }

func (p *countingProvider) ChatCompletion(_ context.Context, request *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.calls++
	p.requests = append(p.requests, request)
	return p.response, nil
}

// sequenceProvider answers with one scripted response per call, for the
// recovery path where the first verdict is truncated and the escalated retry
// succeeds.
type sequenceProvider struct {
	responses []*provider.ChatCompletionResponse
	requests  []*provider.ChatCompletionRequest
	calls     int
}

func (p *sequenceProvider) Name() string { return "sequence" }

func (p *sequenceProvider) ChatCompletion(_ context.Context, request *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.calls++
	p.requests = append(p.requests, request)
	if p.calls > len(p.responses) {
		return p.responses[len(p.responses)-1], nil
	}
	return p.responses[p.calls-1], nil
}

// failingThenVerdictProvider returns the scripted error for the first call and
// the verdict for the second, so the recovery path for an endpoint that reports
// an empty reply as an API error (rather than as a truncated response) is
// pinned.
type failingThenVerdictProvider struct {
	fail     error
	response *provider.ChatCompletionResponse
	requests []*provider.ChatCompletionRequest
	calls    int
}

func (p *failingThenVerdictProvider) Name() string { return "failing-then-verdict" }

func (p *failingThenVerdictProvider) ChatCompletion(_ context.Context, request *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.calls++
	p.requests = append(p.requests, request)
	if p.calls == 1 {
		return nil, p.fail
	}
	return p.response, nil
}

func toolCallMessage(name string, args []byte) *aop.Message {
	return &aop.Message{
		Role: "assistant",
		Content: []*aop.Content{{Value: &aop.Content_ToolCall{ToolCall: &aop.ToolCall{
			Id: name + "-1", Name: name, Kind: "function",
			Arguments: &aop.EncodedValue{Data: args, MediaType: aop.JSONMediaType},
		}}}},
	}
}

// Production saw runs end as "evaluate failed after 3 attempts: unmarshal
// verdict: unexpected end of JSON", with the executor's work already in the
// ledger and 1.5M-6.2M tokens spent per run. A 2048-token MaxTokens was cutting
// reasoning-heavy answers mid-arguments; retrying the identical request three
// times reproduced the truncation and paid for the whole context each time.
// The warning still names finish_reason, the argument bytes, the output tokens
// and the answering model without dumping the body (the trace can contain
// target data), and the truncation now costs one budget escalation, not three
// identical attempts.
func TestTruncatedVerdictWarningNamesTheResponseShape(t *testing.T) {
	var buf bytes.Buffer
	args := []byte(`{"pass":`) // truncated JSON: the historical error
	p := &countingProvider{response: &provider.ChatCompletionResponse{
		Model:   "routed-model",
		Choices: []provider.Choice{{Message: toolCallMessage("verdict", args), FinishReason: "length"}},
		Usage:   &aop.TokenUsage{OutputTokens: 2048},
	}}
	e := New(Config{
		Provider: p, Model: "asked-model", MaxRetries: 3,
		Logger:  telemetry.NewLogger(telemetry.LogConfig{Output: &buf}),
		Prompts: evaluatorTestPrompts{},
	})

	_, _, err := e.Evaluate(context.Background(), Request{Goal: "finish the task"})
	if err == nil || !strings.Contains(err.Error(), "evaluate failed after 2 attempts: verdict answer truncated by the output limit") ||
		!strings.Contains(err.Error(), "unmarshal verdict: unexpected end of JSON") {
		t.Fatalf("evaluation error = %v", err)
	}
	if p.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (one normal, one escalated)", p.calls)
	}
	if p.requests[0].MaxTokens != verdictMaxTokens || p.requests[1].MaxTokens != verdictEscalatedMaxTokens {
		t.Fatalf("output budgets = %d, %d; want %d then %d", p.requests[0].MaxTokens, p.requests[1].MaxTokens, verdictMaxTokens, verdictEscalatedMaxTokens)
	}
	if !strings.Contains(provider.MessageText(p.requests[1].Messages[len(p.requests[1].Messages)-1]), "keep `reason` and `feedback` to one short sentence") {
		t.Fatalf("escalated retry did not ask for a compact verdict: %+v", p.requests[1].Messages)
	}
	got := buf.String()
	for _, want := range []string{
		"finish_reason=length",
		"tool_args_bytes=8",
		"output_tokens=2048",
		"model=routed-model",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("warning lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `{"pass":`) {
		t.Fatalf("warning printed the response body:\n%s", got)
	}
}

// A truncated verdict is recoverable when the escalation succeeds: the run keeps
// its verdict and pays for two calls, not three.
func TestTruncatedVerdictSucceedsAfterTheEscalatedRetry(t *testing.T) {
	var buf bytes.Buffer
	p := &sequenceProvider{responses: []*provider.ChatCompletionResponse{
		{
			Choices: []provider.Choice{{Message: toolCallMessage("verdict", []byte(`{"pass":`)), FinishReason: "length"}},
			Usage:   &aop.TokenUsage{OutputTokens: 2048, TotalTokens: 2048},
		},
		{
			Choices: []provider.Choice{{Message: toolCallMessage("verdict", []byte(`{"pass":true,"continue":false,"reason":"done","feedback":"","inherit_context":false}`)), FinishReason: "tool_calls"}},
			Usage:   &aop.TokenUsage{OutputTokens: 64, TotalTokens: 64},
		},
	}}
	e := New(Config{
		Provider: p, Model: "asked-model", MaxRetries: 3,
		Logger:  telemetry.NewLogger(telemetry.LogConfig{Output: &buf}),
		Prompts: evaluatorTestPrompts{},
	})

	verdict, usage, err := e.Evaluate(context.Background(), Request{Goal: "finish the task"})
	if err != nil {
		t.Fatalf("evaluation error = %v", err)
	}
	if verdict == nil || !verdict.Pass || verdict.Reason != "done" {
		t.Fatalf("verdict = %+v", verdict)
	}
	if p.calls != 2 || p.requests[1].MaxTokens != verdictEscalatedMaxTokens {
		t.Fatalf("calls = %d, escalated budget = %d", p.calls, p.requests[1].MaxTokens)
	}
	if usage == nil || usage.OutputTokens != 2048+64 || usage.TotalTokens != 2048+64 {
		t.Fatalf("usage = %+v, want both attempts counted", usage)
	}
}

// An answer with no verdict call is diagnosed too: the byte count covers the
// tool calls it did make, and a provider that reports no usage stays "unknown"
// rather than a fabricated zero.
func TestMissingVerdictWarningCountsToolArguments(t *testing.T) {
	var buf bytes.Buffer
	otherArgs := []byte(`{"q":"x"}`) // 9 bytes
	p := &countingProvider{response: &provider.ChatCompletionResponse{
		Choices: []provider.Choice{{Message: toolCallMessage("search", otherArgs), FinishReason: "tool_calls"}},
	}}
	e := New(Config{
		Provider: p, Model: "asked-model", MaxRetries: 1,
		Logger:  telemetry.NewLogger(telemetry.LogConfig{Output: &buf}),
		Prompts: evaluatorTestPrompts{},
	})

	_, _, err := e.Evaluate(context.Background(), Request{Goal: "finish the task"})
	if err == nil || !strings.Contains(err.Error(), "evaluate failed after 1 attempts: model did not call verdict tool") {
		t.Fatalf("evaluation error = %v", err)
	}
	got := buf.String()
	for _, want := range []string{
		"finish_reason=tool_calls",
		"tool_args_bytes=9",
		"output_tokens=unknown",
		"model=asked-model",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("warning lacks %q:\n%s", want, got)
		}
	}
}

// A syntactically valid fragment can silently decode into Go zero values.
func TestVerdictRequiredFields(t *testing.T) {
	for _, raw := range []string{"null", "{}", `{"pass":true}`, `{"pass":false,"continue":null,"reason":"","feedback":"","inherit_context":false}`} {
		p := &countingProvider{response: &provider.ChatCompletionResponse{Choices: []provider.Choice{{Message: toolCallMessage("verdict", []byte(raw)), FinishReason: "tool_calls"}}}}
		e := New(Config{Provider: p, Model: "test", MaxRetries: 1, Prompts: evaluatorTestPrompts{}})
		if v, _, err := e.Evaluate(context.Background(), Request{Goal: "check"}); err == nil || v != nil {
			t.Errorf("accepted incomplete verdict %s: %+v", raw, v)
		}
	}
}

// The evaluator prompt only requires continue/reason for a failed verdict and
// feedback only when it asks for another round. A pass verdict that omits those
// fields is complete and must not be retried three times and recorded as an
// eval failure. Case variants are accepted like encoding/json accepts them, but
// a duplicate after case folding is ambiguous and must be refused.
func TestVerdictPassOmitsRoundFieldsAndRejectsCaseDuplicates(t *testing.T) {
	accept := []string{
		`{"pass":true,"reason":"done","inherit_context":true}`,
		`{"Pass":true,"Reason":"done","Inherit_Context":true}`,
	}
	for _, raw := range accept {
		p := &countingProvider{response: &provider.ChatCompletionResponse{Choices: []provider.Choice{{Message: toolCallMessage("verdict", []byte(raw)), FinishReason: "tool_calls"}}}}
		e := New(Config{Provider: p, Model: "test", MaxRetries: 1, Prompts: evaluatorTestPrompts{}})
		v, _, err := e.Evaluate(context.Background(), Request{Goal: "check"})
		if err != nil || v == nil || !v.Pass {
			t.Errorf("pass verdict %s rejected: %+v, %v", raw, v, err)
		}
	}
	reject := []string{
		`{"pass":true,"Pass":false,"reason":"done","inherit_context":true}`,
		`{"pass":false,"continue":true,"reason":"more","feedback":"next","inherit_context":true,"Feedback":"other"}`,
	}
	for _, raw := range reject {
		p := &countingProvider{response: &provider.ChatCompletionResponse{Choices: []provider.Choice{{Message: toolCallMessage("verdict", []byte(raw)), FinishReason: "tool_calls"}}}}
		e := New(Config{Provider: p, Model: "test", MaxRetries: 1, Prompts: evaluatorTestPrompts{}})
		if v, _, err := e.Evaluate(context.Background(), Request{Goal: "check"}); err == nil || v != nil {
			t.Errorf("ambiguous verdict %s accepted: %+v", raw, v)
		}
	}
}

// A different error on the escalated request must not spend another large request.
func TestVerdictMixedFailureStopsAfterEscalation(t *testing.T) {
	p := &sequenceProvider{responses: []*provider.ChatCompletionResponse{
		{Choices: []provider.Choice{{Message: toolCallMessage("verdict", []byte("{}")), FinishReason: "length"}}, Usage: &aop.TokenUsage{TotalTokens: 10}},
		{Choices: []provider.Choice{{Message: toolCallMessage("other", []byte("{}")), FinishReason: "stop"}}, Usage: &aop.TokenUsage{TotalTokens: 20}},
	}}
	e := New(Config{Provider: p, Model: "test", MaxRetries: 3, Prompts: evaluatorTestPrompts{}})
	v, u, err := e.Evaluate(context.Background(), Request{Goal: "check"})
	if err == nil || v != nil || p.calls != 2 || p.requests[1].MaxTokens != verdictEscalatedMaxTokens || u.GetTotalTokens() != 30 {
		t.Fatalf("calls=%d verdict=%v usage=%v err=%v", p.calls, v, u, err)
	}
}

// Production saw the GLM endpoint report the empty reply as "API error (502)":
// the model spent the whole output budget on reasoning and returned no content,
// so the gateway could not return a normal finish_reason=length response. The
// evaluator used to treat that as an ordinary transient failure and repeat the
// identical 2048-token request three times. The failure is deterministic, so
// the single escalation must also cover this error shape; the escalated attempt
// asks for the compact verdict and uses the larger budget.
func TestEmptyReplyReportedAsAPIErrorRecoversAfterTheEscalatedRetry(t *testing.T) {
	p := &failingThenVerdictProvider{
		fail: &provider.APIError{
			StatusCode: 502,
			Message:    "Zhipu GLM: an empty reply (the model answered nothing) — cut at its length, the whole output spent on reasoning (the request's limit was 2048 tokens)",
		},
		response: &provider.ChatCompletionResponse{
			Choices: []provider.Choice{{Message: toolCallMessage("verdict", []byte(`{"pass":true,"continue":false,"reason":"done","feedback":"","inherit_context":false}`)), FinishReason: "tool_calls"}},
			Usage:   &aop.TokenUsage{OutputTokens: 64, TotalTokens: 64},
		},
	}
	e := New(Config{
		Provider: p, Model: "asked-model", MaxRetries: 3,
		Prompts: evaluatorTestPrompts{},
	})

	verdict, usage, err := e.Evaluate(context.Background(), Request{Goal: "finish the task"})
	if err != nil {
		t.Fatalf("evaluation error = %v", err)
	}
	if verdict == nil || !verdict.Pass || verdict.Reason != "done" {
		t.Fatalf("verdict = %+v", verdict)
	}
	if p.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (one failed, one escalated)", p.calls)
	}
	if p.requests[0].MaxTokens != verdictMaxTokens || p.requests[1].MaxTokens != verdictEscalatedMaxTokens {
		t.Fatalf("output budgets = %d, %d; want %d then %d", p.requests[0].MaxTokens, p.requests[1].MaxTokens, verdictMaxTokens, verdictEscalatedMaxTokens)
	}
	last := p.requests[1].Messages[len(p.requests[1].Messages)-1]
	if !strings.Contains(provider.MessageText(last), "keep `reason` and `feedback` to one short sentence") {
		t.Fatalf("escalated retry did not ask for a compact verdict: %+v", p.requests[1].Messages)
	}
	if usage == nil || usage.TotalTokens != 64 {
		t.Fatalf("usage = %+v, want the successful attempt counted", usage)
	}
}
