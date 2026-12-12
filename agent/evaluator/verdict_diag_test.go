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

// countingProvider answers every call with the same response, so the test can
// assert the retry count did not change with the new diagnostics.
type countingProvider struct {
	response *provider.ChatCompletionResponse
	calls    int
}

func (p *countingProvider) Name() string { return "counting" }

func (p *countingProvider) ChatCompletion(_ context.Context, _ *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.calls++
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
// ledger. The likely cause (a 2048-token MaxTokens cutting the tool arguments)
// is a hypothesis until the answer's shape is recorded; the warning must name
// finish_reason, the argument bytes, the output tokens and the answering model
// without dumping the body (the trace can contain target data). Retries stay at
// 3 and the final error is unchanged.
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
	if err == nil || !strings.Contains(err.Error(), "evaluate failed after 3 attempts: unmarshal verdict: unexpected end of JSON") {
		t.Fatalf("evaluation error = %v", err)
	}
	if p.calls != 3 {
		t.Fatalf("provider calls = %d, want 3", p.calls)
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
