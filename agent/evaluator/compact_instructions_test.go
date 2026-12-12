package evaluator

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/prompt"
	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
)

// evalCompactionPrompts renders a compact request that echoes the additional
// instructions, so a captured provider request shows whether the loop supplied
// any.
type evalCompactionPrompts struct{}

func (evalCompactionPrompts) Build(_ context.Context, input prompt.Context) prompt.Result {
	switch input.Target {
	case prompt.EvaluatorSystem:
		return prompt.Result{Prompt: "evaluate the run"}
	case prompt.EvaluatorRequest:
		return prompt.Result{Prompt: input.Evaluation.Goal}
	case prompt.CompactSystem:
		return prompt.Result{Prompt: "summarize the conversation"}
	case prompt.CompactRequest:
		return prompt.Result{Prompt: "checkpoint. Additional focus: " + input.Compaction.CustomInstructions}
	case prompt.CompactPrefix:
		return prompt.Result{Prompt: "turn prefix checkpoint"}
	default:
		return prompt.Result{}
	}
}

type compactionProbeProvider struct {
	judgements int
	requests   []*provider.ChatCompletionRequest
}

func (p *compactionProbeProvider) Name() string { return "compaction-probe" }

func (p *compactionProbeProvider) ChatCompletion(_ context.Context, request *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.requests = append(p.requests, request)
	for _, tool := range request.Tools {
		if tool.Name == "verdict" {
			p.judgements++
			if p.judgements == 1 {
				return verdictWithInherit(false, true, "not yet", false), nil
			}
			return verdictWithInherit(true, false, "met", true), nil
		}
	}
	return &provider.ChatCompletionResponse{Choices: []provider.Choice{{Message: provider.TextMessage("assistant", "checkpoint")}}}, nil
}

func verdictWithInherit(pass, cont bool, reason string, inherit bool) *provider.ChatCompletionResponse {
	args := fmt.Sprintf(`{"pass":%v,"continue":%v,"reason":%q,"feedback":"keep going","inherit_context":%v}`, pass, cont, reason, inherit)
	return &provider.ChatCompletionResponse{Choices: []provider.Choice{{Message: &aop.Message{
		Role: "assistant",
		Content: []*aop.Content{{Value: &aop.Content_ToolCall{ToolCall: &aop.ToolCall{
			Id:        "verdict",
			Name:      "verdict",
			Kind:      "function",
			Arguments: &aop.EncodedValue{Data: []byte(args), MediaType: aop.JSONMediaType},
		}}}},
	}}}}
}

// inherit_context=false throws the conversation away and keeps a summary. The
// loop used to compact with no additional instructions, so the checkpoint kept
// the goal and progress but dropped the operator's rules and acceptance
// criteria. The summary request must carry them.
func TestEvalLoopCompactionAsksTheSummarizerToKeepConstraints(t *testing.T) {
	long := strings.Repeat("x", 25000)
	agentProvider := &fixedProvider{response: executorReply(nil)}
	probe := &compactionProbeProvider{}
	ag := agent.NewAgent(agent.Config{
		Loop:           agent.StandardLoop{},
		Provider:       agentProvider,
		Model:          "test",
		PromptResolver: evalCompactionPrompts{},
		Compaction: agent.CompactionSettings{
			KeepRecentTokens: 20,
			ReserveTokens:    40,
		},
	})
	ag.LoadMessages([]*aop.Message{
		provider.TextMessage("user", long),
		provider.TextMessage("assistant", long),
		provider.TextMessage("user", long),
		provider.TextMessage("assistant", long),
	})

	_, verdict, err := RunWithEval(context.Background(), ag,
		NewLoopConfig(probe, "test", nil, evalCompactionPrompts{}, "finish the task", "finish the task", "2"))
	if err != nil {
		t.Fatalf("RunWithEval() error = %v", err)
	}
	if verdict == nil || !verdict.Pass {
		t.Fatalf("verdict = %+v", verdict)
	}

	summarized := false
	for _, request := range probe.requests {
		if hasTool(request, "verdict") {
			continue
		}
		text := evaluatorPromptText(request)
		if !strings.Contains(text, "Additional focus: ") {
			continue
		}
		summarized = true
		if !strings.Contains(text, "constraints") {
			t.Fatalf("compaction instructions dropped the constraints wording:\n%s", text)
		}
	}
	if !summarized {
		t.Fatalf("no compaction request carried additional instructions: %d requests", len(probe.requests))
	}
}

func hasTool(request *provider.ChatCompletionRequest, name string) bool {
	for _, tool := range request.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}
