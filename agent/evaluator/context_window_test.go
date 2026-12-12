package evaluator

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/provider"
)

// glm-5.2[1m] is not in agent's model table, so the evaluator's fallback window
// is DefaultContextWindow (128000) while the session runs with 1000000. The
// evaluator used the fallback: it judged a context at 5-17% occupancy as if it
// were at 40-130%, returned inherit_context=false, and every compaction in the
// production logs followed an evaluation round.
func TestRunWithEvalUsesTheSessionContextWindow(t *testing.T) {
	agentProvider := &fixedProvider{response: executorReply(nil)}
	verdictProvider := &fixedProvider{response: verdictResponse(true, false, "met")}
	ag := agent.NewAgent(agent.Config{
		Loop:          agent.StandardLoop{},
		Provider:      agentProvider,
		Model:         "glm-5.2[1m]",
		ContextWindow: 1000000,
	})

	result, verdict, err := RunWithEval(context.Background(), ag,
		NewLoopConfigWithInput(verdictProvider, "glm-5.2[1m]", nil, evaluatorTestPrompts{}, agent.TextInput("scan it"), "finish the task", "1"))
	if err != nil {
		t.Fatalf("RunWithEval() error = %v", err)
	}
	if verdict == nil || !verdict.Pass {
		t.Fatalf("verdict = %+v", verdict)
	}
	if verdictProvider.request == nil {
		t.Fatal("evaluator provider received no request")
	}
	prompt := evaluatorPromptText(verdictProvider.request)
	want := fmt.Sprintf("Context tokens: %d/1000000", result.ContextTokens)
	if !strings.Contains(prompt, want) {
		t.Fatalf("evaluation trace did not use the session window %q:\n%s", want, prompt)
	}
}

// A caller that supplied the evaluator's window made a deliberate choice (a
// metered or otherwise different judge window); the session window must not
// replace it.
func TestRunWithEvalKeepsAnEvaluatorContextWindow(t *testing.T) {
	agentProvider := &fixedProvider{response: executorReply(nil)}
	verdictProvider := &fixedProvider{response: verdictResponse(true, false, "met")}
	ag := agent.NewAgent(agent.Config{
		Loop:          agent.StandardLoop{},
		Provider:      agentProvider,
		Model:         "glm-5.2[1m]",
		ContextWindow: 1000000,
	})
	cfg := NewLoopConfigWithInput(verdictProvider, "glm-5.2[1m]", nil, evaluatorTestPrompts{}, agent.TextInput("scan it"), "finish the task", "1")
	cfg.Evaluator = New(Config{
		Provider:      verdictProvider,
		Model:         "glm-5.2[1m]",
		ContextWindow: 64000,
		Prompts:       evaluatorTestPrompts{},
	})

	result, verdict, err := RunWithEval(context.Background(), ag, cfg)
	if err != nil {
		t.Fatalf("RunWithEval() error = %v", err)
	}
	if verdict == nil || !verdict.Pass {
		t.Fatalf("verdict = %+v", verdict)
	}
	prompt := evaluatorPromptText(verdictProvider.request)
	want := fmt.Sprintf("Context tokens: %d/64000", result.ContextTokens)
	if !strings.Contains(prompt, want) {
		t.Fatalf("evaluation trace did not keep the evaluator window %q:\n%s", want, prompt)
	}
}

// The occupancy figure is what the inherit_context rule acts on, so each round
// records the three numbers behind it. Without this line the request is absent
// from the run log and the window can only be inferred after the fact.
func TestEvaluateLogsContextUsageNumbers(t *testing.T) {
	logger := &recordingLogger{}
	agentProvider := &fixedProvider{response: executorReply(nil)}
	verdictProvider := &fixedProvider{response: verdictResponse(true, false, "met")}
	ag := agent.NewAgent(agent.Config{
		Loop:          agent.StandardLoop{},
		Provider:      agentProvider,
		Model:         "glm-5.2[1m]",
		ContextWindow: 1000000,
	})

	result, _, err := RunWithEval(context.Background(), ag,
		NewLoopConfigWithInput(verdictProvider, "glm-5.2[1m]", logger, evaluatorTestPrompts{}, agent.TextInput("scan it"), "finish the task", "1"))
	if err != nil {
		t.Fatalf("RunWithEval() error = %v", err)
	}
	line := logger.lineContaining("context_window=1000000")
	if line == "" {
		t.Fatalf("no evaluator context log line with the session window:\n%s", strings.Join(logger.lines, "\n"))
	}
	for _, want := range []string{
		fmt.Sprintf("context_tokens=%d", result.ContextTokens),
		fmt.Sprintf("usage_pct=%.0f%%", float64(result.ContextTokens)/float64(1000000)*100),
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("evaluator context line %q missing %q", line, want)
		}
	}
}

func evaluatorPromptText(request *provider.ChatCompletionRequest) string {
	if request == nil {
		return ""
	}
	var parts []string
	for _, message := range request.Messages {
		if message.Role == "user" {
			parts = append(parts, provider.MessageText(message))
		}
	}
	return strings.Join(parts, "\n")
}

// recordingLogger captures every line so a test can assert what an operator
// would find in the run log.
type recordingLogger struct {
	lines []string
}

func (*recordingLogger) SetOutput(io.Writer) {}

func (l *recordingLogger) add(format string, args ...any) {
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *recordingLogger) Debugf(format string, args ...any)     { l.add(format, args...) }
func (l *recordingLogger) Infof(format string, args ...any)      { l.add(format, args...) }
func (l *recordingLogger) Warnf(format string, args ...any)      { l.add(format, args...) }
func (l *recordingLogger) Errorf(format string, args ...any)     { l.add(format, args...) }
func (l *recordingLogger) Importantf(format string, args ...any) { l.add(format, args...) }

func (l *recordingLogger) lineContaining(sub string) string {
	for _, line := range l.lines {
		if strings.Contains(line, sub) {
			return line
		}
	}
	return ""
}
