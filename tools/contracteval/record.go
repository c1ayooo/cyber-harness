package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/cyber/tools/terminal"
)

var (
	secretsMu sync.Mutex
	secrets   []string
)

func setSecrets(values ...string) {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	secrets = secrets[:0]
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			secrets = append(secrets, v)
		}
	}
}

func redactString(s string) string {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
		}
	}
	return s
}

func redactJSON(data []byte) []byte {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	for _, secret := range secrets {
		if secret != "" {
			data = []byte(strings.ReplaceAll(string(data), secret, "[REDACTED]"))
		}
	}
	return data
}

func writeSanitizedFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, redactJSON(data), 0o644)
}

// wireMsg mirrors agent/provider/openai.go's openAIMessage JSON shape so byte
// counts describe what the provider adapter would put on the wire.
type wireToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type wireTool struct {
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireToolCall struct {
	ID       string               `json:"id"`
	Type     string               `json:"type"`
	Function wireToolCallFunction `json:"function"`
}

type wireChatMessage struct {
	Name             string         `json:"name,omitempty"`
	Role             string         `json:"role"`
	Content          any            `json:"content"`
	ReasoningContent *string        `json:"reasoning_content,omitempty"`
	ToolCalls        []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
}

func wireToolDefinition(def *aop.ToolDefinition) []byte {
	if def == nil {
		return nil
	}
	params := strings.TrimSpace(string(def.GetInputSchema().GetData()))
	if params == "" || !json.Valid([]byte(params)) {
		params = `{"type":"object","properties":{}}`
	}
	data, err := json.Marshal(wireTool{
		Type: "function",
		Function: wireToolFunction{
			Name:        def.GetName(),
			Description: def.GetDescription(),
			Parameters:  json.RawMessage(params),
		},
	})
	if err != nil {
		return nil
	}
	return data
}

func wireToolDefinitions(defs []*aop.ToolDefinition) []wireTool {
	out := make([]wireTool, 0, len(defs))
	for _, def := range defs {
		if def == nil {
			continue
		}
		params := strings.TrimSpace(string(def.GetInputSchema().GetData()))
		if params == "" || !json.Valid([]byte(params)) {
			params = `{"type":"object","properties":{}}`
		}
		out = append(out, wireTool{
			Type: "function",
			Function: wireToolFunction{
				Name:        def.GetName(),
				Description: def.GetDescription(),
				Parameters:  json.RawMessage(params),
			},
		})
	}
	return out
}

// toWireMessage reproduces aopToOpenAIMessages for the content kinds this
// experiment uses (text, reasoning, tool call, tool result; no media).
func toWireMessage(m *aop.Message) (wireChatMessage, bool) {
	if m == nil {
		return wireChatMessage{}, false
	}
	wire := wireChatMessage{Role: m.Role, Name: m.Name, Content: ""}
	var text strings.Builder
	for _, content := range m.Content {
		switch value := content.Value.(type) {
		case *aop.Content_Text:
			text.WriteString(value.Text.Text)
		case *aop.Content_Reasoning:
			reasoning := value.Reasoning.Text
			wire.ReasoningContent = &reasoning
		case *aop.Content_ToolCall:
			call := value.ToolCall
			args := ""
			if call.Arguments != nil {
				args = string(call.Arguments.Data)
			}
			wire.ToolCalls = append(wire.ToolCalls, wireToolCall{
				ID: call.Id, Type: "function",
				Function: wireToolCallFunction{Name: call.Name, Arguments: args},
			})
		case *aop.Content_ToolResult:
			result := value.ToolResult
			wire.Role = "tool"
			wire.ToolCallID = result.CallId
			for _, block := range result.Output {
				if t := block.GetText(); t != nil {
					text.WriteString(t.Text)
				}
			}
		}
	}
	if wire.ToolCallID == "" || text.Len() > 0 {
		wire.Content = text.String()
	}
	return wire, true
}

func jsonLen(v any) int {
	data, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(data)
}

type usageRecord struct {
	Present       bool              `json:"present"`
	InputTokens   uint64            `json:"input_tokens"`
	OutputTokens  uint64            `json:"output_tokens"`
	TotalTokens   uint64            `json:"total_tokens"`
	CacheRead     uint64            `json:"cache_read"`
	CacheWrite    uint64            `json:"cache_write"`
	Detail        map[string]uint64 `json:"detail,omitempty"`
	RequestsField uint64            `json:"requests_field,omitempty"`
}

func usageFromProto(u *aop.TokenUsage) *usageRecord {
	if u == nil {
		return &usageRecord{Present: false}
	}
	detail := make(map[string]uint64, len(u.Detail))
	for k, v := range u.Detail {
		detail[k] = v
	}
	return &usageRecord{
		Present:      true,
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.TotalTokens,
		CacheRead:    detail["cache_read"],
		CacheWrite:   detail["cache_write"],
		Detail:       detail,
	}
}

type providerToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type providerCallRecord struct {
	Index                 int                `json:"index"`
	StartedAt             string             `json:"started_at"`
	DurationMs            int64              `json:"duration_ms"`
	Model                 string             `json:"model"`
	SessionID             string             `json:"session_id"`
	MessageCount          int                `json:"message_count"`
	ToolCount             int                `json:"tool_count"`
	MessagesBytes         int                `json:"messages_bytes"`
	SystemBytes           int                `json:"system_bytes"`
	NonSystemWireBytes    int                `json:"non_system_wire_bytes"`
	ToolResultWireBytes   int                `json:"tool_result_wire_bytes"`
	OtherHistoryWireBytes int                `json:"other_history_wire_bytes"`
	ToolResultTextBytes   int                `json:"tool_result_text_bytes"`
	ToolResultCount       int                `json:"tool_result_count"`
	ToolDefsArrayBytes    int                `json:"tool_defs_array_bytes"`
	ToolDefsSumBytes      int                `json:"tool_defs_sum_bytes"`
	Usage                 *usageRecord       `json:"usage,omitempty"`
	FinishReason          string             `json:"finish_reason"`
	ResponseModel         string             `json:"response_model,omitempty"`
	ResponseID            string             `json:"response_id,omitempty"`
	ResponseText          string             `json:"response_text,omitempty"`
	ResponseReasoning     string             `json:"response_reasoning,omitempty"`
	ToolCalls             []providerToolCall `json:"tool_calls,omitempty"`
	Error                 string             `json:"error,omitempty"`
}

type toolCallRecord struct {
	Seq         int    `json:"seq"`
	Name        string `json:"name"`
	Arguments   string `json:"arguments"`
	StartedAt   string `json:"started_at"`
	DurationMs  int64  `json:"duration_ms"`
	IsError     bool   `json:"is_error"`
	ResultBytes int    `json:"result_bytes"`
	ResultText  string `json:"result_text"`
	ExecError   string `json:"exec_error,omitempty"`
	Entry       string `json:"entry"`
	IsNative    bool   `json:"is_native"`
}

type toolResultRecord struct {
	CallID  string `json:"call_id"`
	Name    string `json:"name"`
	IsError bool   `json:"is_error"`
	Bytes   int    `json:"bytes"`
	Text    string `json:"text"`
}

type messageRecord struct {
	Index      int                `json:"index"`
	ID         string             `json:"id,omitempty"`
	Role       string             `json:"role"`
	Text       string             `json:"text,omitempty"`
	Reasoning  string             `json:"reasoning,omitempty"`
	ToolCalls  []providerToolCall `json:"tool_calls,omitempty"`
	ToolResult *toolResultRecord  `json:"tool_result,omitempty"`
}

func messageRecords(messages []*aop.Message) []messageRecord {
	out := make([]messageRecord, 0, len(messages))
	for i, msg := range messages {
		if msg == nil {
			continue
		}
		rec := messageRecord{Index: i, ID: msg.Id, Role: msg.Role, Text: provider.MessageText(msg), Reasoning: provider.MessageReasoning(msg)}
		for _, call := range provider.MessageToolCalls(msg) {
			args := ""
			if call.Arguments != nil {
				args = string(call.Arguments.Data)
			}
			rec.ToolCalls = append(rec.ToolCalls, providerToolCall{ID: call.Id, Name: call.Name, Arguments: args})
		}
		if result := provider.MessageToolResult(msg); result != nil {
			text := coretool.ResultText(result)
			rec.ToolResult = &toolResultRecord{CallID: result.CallId, Name: result.Name, IsError: result.IsError, Bytes: len(text), Text: text}
			if rec.Text == "" {
				rec.Text = text
			}
		}
		out = append(out, rec)
	}
	return out
}

type usageSummary struct {
	Requests          int               `json:"requests"`
	RequestsWithUsage int               `json:"requests_with_usage"`
	InputTokens       uint64            `json:"input_tokens"`
	OutputTokens      uint64            `json:"output_tokens"`
	TotalTokens       uint64            `json:"total_tokens"`
	CacheRead         uint64            `json:"cache_read"`
	CacheWrite        uint64            `json:"cache_write"`
	Detail            map[string]uint64 `json:"detail,omitempty"`
}

type requestCostSummary struct {
	Requests                     int `json:"requests"`
	SystemBytesPerRequest        int `json:"system_bytes_per_request"`
	BasePromptBytes              int `json:"base_prompt_bytes"`
	SkillBytes                   int `json:"skill_bytes"`
	ToolDefsArrayBytesPerRequest int `json:"tool_defs_array_bytes_per_request"`
	ToolDefsSumBytesPerRequest   int `json:"tool_defs_sum_bytes_per_request"`
	SystemBytesTotal             int `json:"system_bytes_total"`
	ToolDefsArrayBytesTotal      int `json:"tool_defs_array_bytes_total"`
	ToolDefsSumBytesTotal        int `json:"tool_defs_sum_bytes_total"`
	ToolResultWireBytesTotal     int `json:"tool_result_wire_bytes_total"`
	ToolResultReplayedTextBytes  int `json:"tool_result_replayed_text_bytes"`
	ToolResultUniqueTextBytes    int `json:"tool_result_unique_text_bytes"`
	ToolResultCount              int `json:"tool_result_count"`
	OtherHistoryWireBytesTotal   int `json:"other_history_wire_bytes_total"`
	MessagesWireBytesTotal       int `json:"messages_wire_bytes_total"`
	MaxToolResultRawBytes        int `json:"max_tool_result_raw_bytes"`
	MaxResultSize                int `json:"max_result_size"`
}

type runRecord struct {
	RunID              string               `json:"run_id"`
	Phase              string               `json:"phase"`
	Group              string               `json:"group"`
	Question           string               `json:"question"`
	Repeat             int                  `json:"repeat"`
	Order              int                  `json:"order"`
	Model              string               `json:"model"`
	BaseURL            string               `json:"base_url"`
	KeySource          string               `json:"key_source"`
	SessionID          string               `json:"session_id"`
	StartedAt          string               `json:"started_at"`
	EndedAt            string               `json:"ended_at"`
	DurationMs         int64                `json:"duration_ms"`
	TimedOut           bool                 `json:"timed_out"`
	RunError           string               `json:"run_error,omitempty"`
	Stop               string               `json:"stop,omitempty"`
	Turns              int                  `json:"turns"`
	FinalAnswer        string               `json:"final_answer"`
	FinalAnswerBytes   int                  `json:"final_answer_bytes"`
	LastAssistantText  string               `json:"last_assistant_text"`
	BasePromptBytes    int                  `json:"base_prompt_bytes"`
	SkillName          string               `json:"skill_name"`
	SkillBytes         int                  `json:"skill_bytes"`
	SystemPromptBytes  int                  `json:"system_prompt_bytes"`
	SystemPromptSHA256 string               `json:"system_prompt_sha256"`
	ToolsEnabled       []string             `json:"tools_enabled"`
	ToolDefsArrayBytes int                  `json:"tool_defs_array_bytes"`
	ToolDefsSumBytes   int                  `json:"tool_defs_sum_bytes"`
	ToolDefs           []toolDefInfo        `json:"tool_defs"`
	ProviderCalls      []providerCallRecord `json:"provider_calls"`
	ToolCalls          []toolCallRecord     `json:"tool_calls"`
	Service            serviceInfo          `json:"service"`
	Messages           []messageRecord      `json:"messages"`
	Usage              usageSummary         `json:"usage"`
	Cost               requestCostSummary   `json:"cost"`
	AutoScore          any                  `json:"auto_score,omitempty"`
	ManualReview       any                  `json:"manual_review,omitempty"`
}

type toolDefInfo struct {
	Name        string `json:"name"`
	Bytes       int    `json:"bytes"`
	SHA256      string `json:"sha256"`
	Description string `json:"description"`
	Parameters  string `json:"parameters"`
}

type runRecorder struct {
	mu            sync.Mutex
	runID         string
	group         string
	question      string
	sessionID     string
	systemPrompt  string
	basePrompt    string
	skillName     string
	skillBytes    int
	toolDefs      []*aop.ToolDefinition
	providerCalls []providerCallRecord
	toolCalls     []toolCallRecord
}

func (r *runRecorder) addProviderCall(call providerCallRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	call.Index = len(r.providerCalls) + 1
	r.providerCalls = append(r.providerCalls, call)
}

func (r *runRecorder) addToolCall(call toolCallRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	call.Seq = len(r.toolCalls) + 1
	r.toolCalls = append(r.toolCalls, call)
}

type recordingProvider struct {
	inner provider.Provider
	rec   *runRecorder
}

func (p *recordingProvider) Name() string { return p.inner.Name() }

func (p *recordingProvider) ChatCompletion(ctx context.Context, req *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	started := time.Now()
	call := providerCallRecord{
		StartedAt:    started.Format(time.RFC3339Nano),
		Model:        req.Model,
		SessionID:    req.SessionID,
		MessageCount: len(req.Messages),
		ToolCount:    len(req.Tools),
	}
	wireAll := make([]wireChatMessage, 0, len(req.Messages))
	systemText := 0
	var nonSystem []wireChatMessage
	var toolMsgs []wireChatMessage
	var otherMsgs []wireChatMessage
	for _, msg := range req.Messages {
		wm, ok := toWireMessage(msg)
		if !ok {
			continue
		}
		wireAll = append(wireAll, wm)
		if msg.Role == "system" {
			if s, ok := wm.Content.(string); ok {
				systemText += len(s)
			}
			continue
		}
		nonSystem = append(nonSystem, wm)
		if wm.Role == "tool" {
			toolMsgs = append(toolMsgs, wm)
		} else {
			otherMsgs = append(otherMsgs, wm)
		}
		if result := provider.MessageToolResult(msg); result != nil {
			call.ToolResultCount++
			call.ToolResultTextBytes += len(coretool.ResultText(result))
		}
	}
	call.MessagesBytes = jsonLen(wireAll)
	call.SystemBytes = systemText
	call.NonSystemWireBytes = jsonLen(nonSystem)
	call.ToolResultWireBytes = jsonLen(toolMsgs)
	call.OtherHistoryWireBytes = jsonLen(otherMsgs)
	call.ToolDefsSumBytes = 0
	for _, def := range req.Tools {
		call.ToolDefsSumBytes += len(wireToolDefinition(def))
	}
	call.ToolDefsArrayBytes = jsonLen(wireToolDefinitions(req.Tools))

	resp, err := p.inner.ChatCompletion(ctx, req)
	call.DurationMs = time.Since(started).Milliseconds()
	if err != nil {
		call.Error = err.Error()
	} else if resp != nil {
		call.ResponseModel = resp.Model
		call.ResponseID = resp.ID
		call.Usage = usageFromProto(resp.Usage)
		if len(resp.Choices) > 0 {
			choice := resp.Choices[0]
			call.FinishReason = choice.FinishReason
			if choice.Message != nil {
				call.ResponseText = provider.MessageText(choice.Message)
				call.ResponseReasoning = provider.MessageReasoning(choice.Message)
				for _, tc := range provider.MessageToolCalls(choice.Message) {
					args := ""
					if tc.Arguments != nil {
						args = string(tc.Arguments.Data)
					}
					call.ToolCalls = append(call.ToolCalls, providerToolCall{ID: tc.Id, Name: tc.Name, Arguments: args})
				}
			}
		}
	}
	p.rec.addProviderCall(call)
	return resp, err
}

type recordingExecutor struct {
	rec    *runRecorder
	tools  []coretool.Tool
	byName map[string]coretool.Tool
}

func newRecordingExecutor(rec *runRecorder, tools ...coretool.Tool) *recordingExecutor {
	byName := make(map[string]coretool.Tool, len(tools))
	for _, tool := range tools {
		byName[tool.Name()] = tool
	}
	return &recordingExecutor{rec: rec, tools: tools, byName: byName}
}

func (e *recordingExecutor) ToolDefinitions() []*aop.ToolDefinition {
	out := make([]*aop.ToolDefinition, 0, len(e.tools))
	for _, tool := range e.tools {
		out = append(out, tool.Definition())
	}
	return out
}

var docsPathPattern = regexp.MustCompile(`/docs/(check|list)`)

func classifyEntry(name, arguments string) (entry string, native bool) {
	switch name {
	case checkToolName:
		return "native_check", true
	case listToolName:
		return "native_list", true
	case "bash":
		hasCheck := strings.Contains(arguments, "/docs/check")
		hasList := strings.Contains(arguments, "/docs/list")
		switch {
		case hasCheck && hasList:
			return "bash_http_mixed", false
		case hasCheck:
			return "bash_http_check", false
		case hasList:
			return "bash_http_list", false
		case strings.Contains(arguments, "curl"):
			return "bash_curl_other", false
		default:
			return "bash_other", false
		}
	default:
		return "unknown", false
	}
}

func (e *recordingExecutor) ExecuteTool(ctx context.Context, name, arguments string) (*aop.ToolResult, error) {
	started := time.Now()
	rec := toolCallRecord{
		Name:      name,
		Arguments: arguments,
		StartedAt: started.Format(time.RFC3339Nano),
		Entry:     func() string { entry, _ := classifyEntry(name, arguments); return entry }(),
	}
	entry, native := classifyEntry(name, arguments)
	rec.Entry = entry
	rec.IsNative = native
	tool, ok := e.byName[name]
	var (
		result *aop.ToolResult
		err    error
	)
	if !ok {
		err = fmt.Errorf("unknown tool: %s", name)
	} else {
		result, err = tool.Execute(ctx, arguments)
	}
	rec.DurationMs = time.Since(started).Milliseconds()
	if err != nil {
		rec.ExecError = err.Error()
	}
	if result != nil {
		rec.IsError = result.IsError
		rec.ResultText = coretool.ResultText(result)
		rec.ResultBytes = len(rec.ResultText)
	}
	e.rec.addToolCall(rec)
	return result, err
}

func (r *runRecorder) providerCallsSnapshot() []providerCallRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]providerCallRecord, len(r.providerCalls))
	copy(out, r.providerCalls)
	return out
}

func (r *runRecorder) toolCallsSnapshot() []toolCallRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]toolCallRecord, len(r.toolCalls))
	copy(out, r.toolCalls)
	return out
}

func summarizeUsage(calls []providerCallRecord) usageSummary {
	sum := usageSummary{Requests: len(calls), Detail: map[string]uint64{}}
	for _, call := range calls {
		if call.Usage == nil || !call.Usage.Present {
			continue
		}
		sum.RequestsWithUsage++
		sum.InputTokens += call.Usage.InputTokens
		sum.OutputTokens += call.Usage.OutputTokens
		sum.TotalTokens += call.Usage.TotalTokens
		sum.CacheRead += call.Usage.CacheRead
		sum.CacheWrite += call.Usage.CacheWrite
		for k, v := range call.Usage.Detail {
			sum.Detail[k] += v
		}
	}
	if len(sum.Detail) == 0 {
		sum.Detail = nil
	}
	return sum
}

func summarizeCost(calls []providerCallRecord, toolCalls []toolCallRecord, basePromptBytes, skillBytes, maxResultSize int, systemBytes, toolDefsArrayBytes, toolDefsSumBytes int) requestCostSummary {
	cost := requestCostSummary{
		Requests:                     len(calls),
		SystemBytesPerRequest:        systemBytes,
		BasePromptBytes:              basePromptBytes,
		SkillBytes:                   skillBytes,
		ToolDefsArrayBytesPerRequest: toolDefsArrayBytes,
		ToolDefsSumBytesPerRequest:   toolDefsSumBytes,
		MaxResultSize:                maxResultSize,
	}
	for _, call := range calls {
		cost.SystemBytesTotal += call.SystemBytes
		cost.ToolDefsArrayBytesTotal += call.ToolDefsArrayBytes
		cost.ToolDefsSumBytesTotal += call.ToolDefsSumBytes
		cost.ToolResultWireBytesTotal += call.ToolResultWireBytes
		cost.ToolResultReplayedTextBytes += call.ToolResultTextBytes
		cost.OtherHistoryWireBytesTotal += call.OtherHistoryWireBytes
		cost.MessagesWireBytesTotal += call.MessagesBytes
	}
	cost.ToolResultCount = len(toolCalls)
	for _, tc := range toolCalls {
		cost.ToolResultUniqueTextBytes += tc.ResultBytes
		if tc.ResultBytes > cost.MaxToolResultRawBytes {
			cost.MaxToolResultRawBytes = tc.ResultBytes
		}
	}
	return cost
}

func lastAssistantText(messages []*aop.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg == nil || msg.Role != "assistant" {
			continue
		}
		if text := provider.MessageText(msg); strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

// buildBashTool constructs the A-group shell tool with the run's read-only
// environment injected. The synthetic lab token is not a secret.
func buildBashTool(workDir, baseURL string) *terminal.BashTool {
	bash := terminal.NewBashTool(workDir, 60, nil)
	bash.WithEnvironment(map[string]string{
		"DOC_BASE": strings.TrimRight(baseURL, "/"),
		"DOC_AUTH": "Authorization: Bearer " + labToken,
	})
	return bash
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeSanitizedFile(path, data)
}
