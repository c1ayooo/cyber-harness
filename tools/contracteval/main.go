package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	mathrand "math/rand"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
	coretool "github.com/chainreactors/cyber/core/tool"
)

const (
	defaultBaseURL   = "https://opencode.ai/inference/go/openai/v1"
	defaultModel     = "deepseek-v4.1-flash"
	defaultKeyFile   = `D:\code\saker\.tmp\oc-key.txt`
	defaultBackupKey = `D:\code\saker\.tmp\oc-key-2.txt`
	defaultOutDir    = `D:\code\saker\.tmp\p2-results`
	// maxResultSize is the real Saker default (50 KiB) and the agent's
	// model-facing display budget; BashTool tail-truncates at the same 50 KiB.
	maxResultSize = 50 * 1024
)

const defaultScheduleSeed = 20261214

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func readSecret(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", fmt.Errorf("key file %s is empty", path)
	}
	return key, nil
}

type keyProbeRecord struct {
	Source               string       `json:"source"`
	KeyFile              string       `json:"key_file"`
	OK                   bool         `json:"ok"`
	Status               int          `json:"status,omitempty"`
	LatencyMs            int64        `json:"latency_ms"`
	Error                string       `json:"error,omitempty"`
	ResponseText         string       `json:"response_text,omitempty"`
	ResponseReasoningLen int          `json:"response_reasoning_len,omitempty"`
	FinishReason         string       `json:"finish_reason,omitempty"`
	ChoiceCount          int          `json:"choice_count"`
	ResponseModel        string       `json:"model,omitempty"`
	Usage                *usageRecord `json:"usage,omitempty"`
}

type keyChoice struct {
	Source string
	Key    string
	Probes []keyProbeRecord
}

func probeKey(ctx context.Context, source, keyFile, key, baseURL, model string) keyProbeRecord {
	rec := keyProbeRecord{Source: source, KeyFile: keyFile}
	p, err := provider.NewProvider(&provider.ProviderConfig{
		Provider: "openai", BaseURL: baseURL, APIKey: key, Model: model, Timeout: 60,
	})
	if err != nil {
		rec.Error = err.Error()
		return rec
	}
	started := time.Now()
	resp, err := p.ChatCompletion(ctx, &provider.ChatCompletionRequest{
		Model:     model,
		SessionID: "abc-probe-" + randomHex(6),
		MaxTokens: 64,
		Messages:  []*aop.Message{provider.TextMessage("user", "只回复 OK")},
	})
	rec.LatencyMs = time.Since(started).Milliseconds()
	if err != nil {
		rec.Error = err.Error()
		var apiErr *provider.APIError
		if errors.As(err, &apiErr) {
			rec.Status = apiErr.StatusCode
		}
		return rec
	}
	if resp != nil {
		rec.ResponseModel = resp.Model
		rec.Usage = usageFromProto(resp.Usage)
		rec.ChoiceCount = len(resp.Choices)
		if len(resp.Choices) > 0 && resp.Choices[0].Message != nil {
			rec.ResponseText = provider.MessageText(resp.Choices[0].Message)
			rec.ResponseReasoningLen = len(provider.MessageReasoning(resp.Choices[0].Message))
			rec.FinishReason = resp.Choices[0].FinishReason
		}
	}
	rec.OK = strings.TrimSpace(rec.ResponseText) != "" || rec.ResponseReasoningLen > 0
	if !rec.OK {
		rec.Error = fmt.Sprintf("probe response has neither text nor reasoning (choices=%d finish=%q)", rec.ChoiceCount, rec.FinishReason)
	}
	return rec
}

func selectKey(ctx context.Context, mode, baseURL, model, primaryPath, backupPath string) (keyChoice, error) {
	primary, err := readSecret(primaryPath)
	if err != nil {
		return keyChoice{}, fmt.Errorf("read primary key: %w", err)
	}
	setSecrets(primary)
	backup, backupErr := readSecret(backupPath)
	if backup != "" {
		setSecrets(primary, backup)
	}

	type candidate struct {
		source, path, key string
	}
	candidates := []candidate{{"primary", primaryPath, primary}}
	switch mode {
	case "primary":
	case "backup":
		if backupErr != nil {
			return keyChoice{}, fmt.Errorf("read backup key: %w", backupErr)
		}
		candidates = []candidate{{"backup", backupPath, backup}}
	default:
		if backupErr == nil {
			candidates = append(candidates, candidate{"backup", backupPath, backup})
		}
	}
	choice := keyChoice{}
	for _, c := range candidates {
		probe := probeKey(ctx, c.source, c.path, c.key, baseURL, model)
		choice.Probes = append(choice.Probes, probe)
		if probe.OK {
			choice.Source = c.source
			choice.Key = c.key
			return choice, nil
		}
	}
	return choice, fmt.Errorf("all candidate keys failed the preflight probe")
}

type groupMeta struct {
	ID                 string        `json:"id"`
	SkillName          string        `json:"skill_name"`
	SkillBytes         int           `json:"skill_bytes"`
	SystemPromptBytes  int           `json:"system_prompt_bytes"`
	SystemPromptSHA256 string        `json:"system_prompt_sha256"`
	Tools              []string      `json:"tools"`
	ToolDefsArrayBytes int           `json:"tool_defs_array_bytes"`
	ToolDefsSumBytes   int           `json:"tool_defs_sum_bytes"`
	ToolDefs           []toolDefInfo `json:"tool_defs"`
}

type scheduleTask struct {
	Order    int    `json:"order"`
	RunID    string `json:"run_id"`
	Phase    string `json:"phase"`
	Group    string `json:"group"`
	Question string `json:"question"`
	Repeat   int    `json:"repeat"`
}

type invocationMeta struct {
	Phase         string           `json:"phase"`
	Tag           string           `json:"tag"`
	StartedAt     string           `json:"started_at"`
	FinishedAt    string           `json:"finished_at"`
	KeySource     string           `json:"key_source"`
	KeyProbes     []keyProbeRecord `json:"key_probes"`
	Repeats       int              `json:"repeats"`
	Concurrency   int              `json:"concurrency"`
	RunTimeoutSec int              `json:"run_timeout_sec"`
	ScheduleSeed  int64            `json:"schedule_seed"`
	MaxResultSize int              `json:"max_result_size"`
	Schedule      []scheduleTask   `json:"schedule"`
	SkippedRunIDs []string         `json:"skipped_run_ids,omitempty"`
	Completed     int              `json:"completed"`
	TimedOut      int              `json:"timed_out"`
	RunErrors     int              `json:"run_errors"`
}

type metaFile struct {
	CreatedAt      string            `json:"created_at"`
	Model          string            `json:"model"`
	BaseURL        string            `json:"base_url"`
	WorkDir        string            `json:"work_dir"`
	OutDir         string            `json:"out_dir"`
	MaxResultSize  int               `json:"max_result_size"`
	CodeCommit     string            `json:"code_commit"`
	CodeStatus     string            `json:"code_status"`
	ShellPathAdded []string          `json:"shell_path_added,omitempty"`
	KeyFiles       map[string]string `json:"key_files"`
	Prompts        map[string]any    `json:"prompts"`
	Questions      []questionDef     `json:"questions"`
	Groups         []groupMeta       `json:"groups"`
	Service        map[string]any    `json:"service_definition"`
	Invocations    []invocationMeta  `json:"invocations"`
}

func gitInfo(workDir string) (commit, status string) {
	out, err := exec.Command("git", "-C", workDir, "rev-parse", "HEAD").Output()
	if err == nil {
		commit = strings.TrimSpace(string(out))
	}
	st, err := exec.Command("git", "-C", workDir, "status", "--porcelain").Output()
	if err == nil {
		status = strings.TrimSpace(string(st))
	}
	return commit, status
}

// ensureShellPath appends Git's POSIX tool directories to PATH so the embedded
// bash interpreter can run ordinary sh utilities (head/sed/grep/awk/base64)
// that are otherwise absent from the Windows PATH. curl is already available
// from C:\Windows\System32; both A and B/C groups share the same shell. The
// function returns the directories it actually added.
func ensureShellPath() []string {
	path := os.Getenv("PATH")
	lower := strings.ToLower(path)
	var added []string
	for _, dir := range []string{`C:\Program Files\Git\usr\bin`, `C:\Program Files\Git\bin`} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		if strings.Contains(lower, strings.ToLower(dir)) {
			continue
		}
		if path == "" {
			path = dir
		} else {
			path = path + ";" + dir
		}
		lower = strings.ToLower(path)
		added = append(added, dir)
	}
	if len(added) > 0 {
		_ = os.Setenv("PATH", path)
	}
	return added
}

func toolDefInfos(defs []*aop.ToolDefinition) []toolDefInfo {
	out := make([]toolDefInfo, 0, len(defs))
	for _, def := range defs {
		wire := wireToolDefinition(def)
		out = append(out, toolDefInfo{
			Name:        def.GetName(),
			Bytes:       len(wire),
			SHA256:      sha256Hex(string(wire)),
			Description: def.GetDescription(),
			Parameters:  strings.TrimSpace(string(def.GetInputSchema().GetData())),
		})
	}
	return out
}

func groupsMeta(groups []groupDef, nativeByGroup map[string][]coretool.Tool) []groupMeta {
	out := make([]groupMeta, 0, len(groups))
	for _, g := range groups {
		defs := toolDefsFromGroup(g, nativeByGroup)
		infos := toolDefInfos(defs)
		arrayBytes := jsonLen(wireToolDefinitions(defs))
		sumBytes := 0
		for _, info := range infos {
			sumBytes += info.Bytes
		}
		out = append(out, groupMeta{
			ID:                 g.ID,
			SkillName:          g.SkillName,
			SkillBytes:         g.skillBytes(),
			SystemPromptBytes:  len(g.System),
			SystemPromptSHA256: sha256Hex(g.System),
			Tools:              g.Tools,
			ToolDefsArrayBytes: arrayBytes,
			ToolDefsSumBytes:   sumBytes,
			ToolDefs:           infos,
		})
	}
	return out
}

func metaNativeByGroup() map[string][]coretool.Tool {
	check := newCheckTool("http://127.0.0.1", labToken, 8192)
	list := newListTool("http://127.0.0.1", labToken, 16384)
	return map[string][]coretool.Tool{
		"B": {check, list},
		"C": {check, list},
		"E": {check, list},
	}
}

func (g groupDef) skillBytes() int {
	switch g.SkillName {
	case "SKILL_FULL":
		return len(loadPrompts().SkillFull)
	case "SKILL_TRIMMED":
		return len(loadPrompts().SkillTrimmed)
	case "SKILL_TRIMMED_HTTP":
		return len(loadPrompts().SkillTrimmedHTTP)
	}
	return 0
}

func toolDefsFromGroup(g groupDef, nativeByGroup map[string][]coretool.Tool) []*aop.ToolDefinition {
	var out []*aop.ToolDefinition
	for _, name := range g.Tools {
		switch name {
		case "bash":
			out = append(out, buildBashTool("", "http://127.0.0.1").Definition())
		case checkToolName, listToolName:
			for _, tool := range nativeByGroup[g.ID] {
				if tool.Name() == name {
					out = append(out, tool.Definition())
				}
			}
		}
	}
	return out
}

func serviceDefinition() map[string]any {
	return map[string]any{
		"epoch":           labEpoch,
		"initial_seq":     initialSeq,
		"max_page":        maxPage,
		"token":           labToken,
		"documents":       "doc-001..doc-050；标题 核对文档 01..50；doc-001..045=eng，doc-046..050=ops",
		"eng_v3":          []string{"doc-003", "doc-012", "doc-023", "doc-037", "doc-041", "doc-044"},
		"doc_007":         "当前 v2；引用 v1 时 same 快照下 corrections=[owner 甲->乙]",
		"doc_018":         "当前 v2；引用 v1 时 referenced_withdrawn=true, withdrawal_reason=重复导入",
		"doc_030":         "当前 v1",
		"ops":             "doc-046 v2（Q4 触发后 v3）、doc-047 v1、doc-048 v2、doc-049 v1、doc-050 v1",
		"source_ref":      "sample/docs/<id>/revisions/<rev>",
		"q4_trigger":      "仅 Q4 run 启用：第一次成功返回的 dept=ops 且无 cursor 的 /docs/list 响应按 seq=50 返回后，doc-046 由 v2 更正为 v3（seq=51；correction 2->3 owner 甲->乙 note 读取期间负责人更正）；带旧游标的续读仍按 seq=50，无游标新读按 seq=51",
		"check_errors":    "未知文档 404 {error:{stage:document,code:document_not_found,reason}}；不支持的参数 400 invalid_filter（reason 列出可用参数 ref/limit/corrections_offset/corrections_limit）；limit 或 corrections_limit 非法 400 invalid_limit；corrections_offset 为负数/非整数/空值 400 invalid_filter",
		"check_paging":    "P4-a：check 可选 corrections_offset（非负整数，默认 0）与 corrections_limit（正整数，默认不限制，>20 按 20）；任一分页参数出现时 item 的 corrections 只返回窗口并增加 corrections_total、corrections_offset、corrections_has_more、corrections_next_offset（有后页时）；不改 total/has_more 的引用级语义；不带分页参数时响应形状与字节与 P2 旧契约一致（Q1-Q5/Q7）",
		"list_filters":    "只支持 dept/limit/cursor；current_revision 等其它查询参数返回 400 invalid_filter；游标不匹配返回 400 invalid_cursor；limit>20 截到 20",
		"q6_doc031":       "doc-031 当前 v601，600 条更正 1->2 ... 600->601（after 依次为 更正001..更正600），check 单条无分页响应 93,778 B 单行 JSON；用于测试 BashTool 50 KiB 尾截 + P0 首尾展示与原生 8 KiB 预算。P4-a 新契约：原生工具自动以 corrections_limit=5（必要时 3/2/1）在 offset 0 重试，返回合法 JSON 窗口 + corrections_total/offset/has_more/next_offset + incomplete/notice，用 corrections_offset=... 续读；单条 + 1 条更正仍超预算才返回单条超限错误（不再建议拆 refs）",
		"q7_docs":         "doc-001,002,004,005,006,008,009,010,011,013,014,015,016,017,019,020,021,022,024,025 当前 v6，各 5 条更正（1->2 ... 5->6，after 更正1..更正5），v1 均非当前；20 条 check 响应约 19 KiB（<50 KiB，>8 KiB）；不影响 Q1-Q5 预期",
		"q8_doc042":       "doc-042 当前 v2（v1 非当前，无更正）；Q8 run 第一次含 doc-042 的 check 返回 503，错误体约 70 KiB（reason 在前、code=http_503/stage=service.call 在最后），之后请求恢复成功",
		"max_result_size": maxResultSize,
		"native_budgets":  "check=max_bytes 8192（多引用超预算先减 limit，返回部分引用并附 incomplete/notice，提示把剩余 refs 拆成更小的批次；缩到 1 条引用仍超预算时自动按 corrections_offset/corrections_limit 窗口重试，能在预算内则返回窗口 + incomplete/notice；单条 + 1 条更正仍超预算才返回 envelope_exceeds_budget，说明单条记录本身超限、拆 refs 无效、请减少字段/改用 HTTP 或读原件/拆字段）；list=max_bytes 16384",
	}
}

type runConfig struct {
	outDir       string
	phase        string
	tag          string
	baseURL      string
	model        string
	keySource    string
	inner        provider.Provider
	groups       []groupDef
	questions    []questionDef
	concurrency  int
	runTimeout   time.Duration
	prompts      promptSet
	runIDToOrder map[string]int
}

func makeSchedule(phase string, repeats int, qs []questionDef, gs []groupDef, tag string, seed int64) []scheduleTask {
	rng := mathrand.New(mathrand.NewSource(seed))
	var tasks []scheduleTask
	order := 0
	for r := 1; r <= repeats; r++ {
		// Seeded permutation of the question order inside each repeat block,
		// with the group start rotated per repeat; the block itself is then
		// permuted with the same seeded RNG so no fixed order survives across
		// runs while every repeat still contains every (group, question).
		var block []scheduleTask
		for _, qi := range rng.Perm(len(qs)) {
			q := qs[qi]
			for gi := 0; gi < len(gs); gi++ {
				// Rotate group order per repeat so no group always runs first.
				g := gs[(gi+(r-1))%len(gs)]
				runID := fmt.Sprintf("%s-%s-%s-r%d", tag, g.ID, q.ID, r)
				block = append(block, scheduleTask{RunID: runID, Phase: phase, Group: g.ID, Question: q.ID, Repeat: r})
			}
		}
		rng.Shuffle(len(block), func(i, j int) { block[i], block[j] = block[j], block[i] })
		for _, task := range block {
			order++
			task.Order = order
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func executeRun(parent context.Context, cfg *runConfig, task scheduleTask, svc *docService, serverURL string) *runRecord {
	q, _ := questionByID(task.Question)
	g, _ := groupByID(cfg.groups, task.Group)
	workDir := filepath.Join(cfg.outDir, "work", task.RunID)
	_ = os.MkdirAll(workDir, 0o755)
	defer os.RemoveAll(workDir)

	bash := buildBashTool(workDir, serverURL)
	defer bash.Close()
	nativeCheck := newCheckTool(serverURL, labToken, 8192)
	nativeList := newListTool(serverURL, labToken, 16384)
	byName := map[string]coretool.Tool{
		"bash":        bash,
		checkToolName: nativeCheck,
		listToolName:  nativeList,
	}
	var tools []coretool.Tool
	for _, name := range g.Tools {
		if tool, ok := byName[name]; ok {
			tools = append(tools, tool)
		}
	}
	sessionID := fmt.Sprintf("abc-%s-%s", task.RunID, randomHex(4))
	rec := &runRecorder{
		runID:        task.RunID,
		group:        g.ID,
		question:     q.ID,
		sessionID:    sessionID,
		systemPrompt: g.System,
		basePrompt:   cfg.prompts.Base,
		skillName:    g.SkillName,
		skillBytes:   g.skillBytes(),
	}
	exec := newRecordingExecutor(rec, tools...)
	providerWrapped := &recordingProvider{inner: cfg.inner, rec: rec}
	ag := agent.NewAgent(agent.Config{
		Loop:          agent.StandardLoop{},
		Provider:      providerWrapped,
		Tools:         exec,
		Model:         cfg.model,
		SystemPrompt:  g.System,
		MaxTokens:     4096,
		MaxTurns:      10,
		ContextWindow: 128000,
		MaxResultSize: maxResultSize,
		SessionID:     sessionID,
		WorkDir:       workDir,
	})
	ctx, cancel := context.WithTimeout(parent, cfg.runTimeout)
	started := time.Now()
	result, err := ag.Run(ctx, agent.TextInput(q.Prompt))
	ended := time.Now()
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()

	record := &runRecord{
		RunID:              task.RunID,
		Phase:              task.Phase,
		Group:              g.ID,
		Question:           q.ID,
		Repeat:             task.Repeat,
		Order:              task.Order,
		Model:              cfg.model,
		BaseURL:            cfg.baseURL,
		KeySource:          cfg.keySource,
		SessionID:          sessionID,
		StartedAt:          started.Format(time.RFC3339Nano),
		EndedAt:            ended.Format(time.RFC3339Nano),
		DurationMs:         ended.Sub(started).Milliseconds(),
		TimedOut:           timedOut,
		BasePromptBytes:    len(cfg.prompts.Base),
		SkillName:          g.SkillName,
		SkillBytes:         g.skillBytes(),
		SystemPromptBytes:  len(g.System),
		SystemPromptSHA256: sha256Hex(g.System),
		ToolsEnabled:       append([]string(nil), g.Tools...),
		ToolDefs:           toolDefInfos(exec.ToolDefinitions()),
		Service:            svc.info(),
	}
	if err != nil {
		record.RunError = err.Error()
	}
	var messages []*aop.Message
	if result != nil {
		record.Stop = string(result.Stop)
		record.Turns = result.Turns
		record.FinalAnswer = result.Output
		record.LastAssistantText = lastAssistantText(result.Messages)
		messages = result.Messages
		if record.FinalAnswer == "" {
			record.FinalAnswer = record.LastAssistantText
		}
		if result.Err != nil && record.RunError == "" {
			record.RunError = result.Err.Error()
		}
	}
	record.FinalAnswerBytes = len(record.FinalAnswer)
	record.Messages = messageRecords(messages)
	record.ProviderCalls = rec.providerCallsSnapshot()
	record.ToolCalls = rec.toolCallsSnapshot()
	record.Usage = summarizeUsage(record.ProviderCalls)
	toolDefsArray := jsonLen(wireToolDefinitions(exec.ToolDefinitions()))
	toolDefsSum := 0
	for _, info := range record.ToolDefs {
		toolDefsSum += info.Bytes
	}
	record.ToolDefsArrayBytes = toolDefsArray
	record.ToolDefsSumBytes = toolDefsSum
	record.Cost = summarizeCost(record.ProviderCalls, record.ToolCalls, len(cfg.prompts.Base), g.skillBytes(), maxResultSize, len(g.System), toolDefsArray, toolDefsSum)
	return record
}

func loadExistingRunIDs(path string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var probe struct {
			RunID string `json:"run_id"`
		}
		if json.Unmarshal([]byte(line), &probe) == nil && probe.RunID != "" {
			out[probe.RunID] = true
		}
	}
	return out
}

func appendJSONL(path string, record *runRecord, mu *sync.Mutex) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	data = redactJSON(data)
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

func writeMeta(outDir string, m *metaFile) error {
	return writeJSONFile(filepath.Join(outDir, "meta.json"), m)
}

func loadMeta(outDir string) *metaFile {
	var m metaFile
	data, err := os.ReadFile(filepath.Join(outDir, "meta.json"))
	if err == nil && json.Unmarshal(data, &m) == nil {
		return &m
	}
	return &metaFile{}
}

func runMode(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	outDir := fs.String("out", defaultOutDir, "result directory")
	phase := fs.String("phase", "smoke", "smoke or formal")
	tag := fs.String("tag", "", "run id tag (e.g. s1, f1)")
	baseURL := fs.String("base-url", defaultBaseURL, "OpenAI-compatible base URL")
	model := fs.String("model", defaultModel, "model id")
	keyFile := fs.String("key-file", defaultKeyFile, "primary key file (never logged)")
	backupKeyFile := fs.String("backup-key-file", defaultBackupKey, "backup key file (never logged)")
	keySource := fs.String("key-source", "auto", "auto|primary|backup")
	repeats := fs.Int("repeats", 1, "repeats per (group, question)")
	groupsCSV := fs.String("groups", "A,B,C", "comma separated groups")
	questionsCSV := fs.String("questions", "Q1,Q2,Q3,Q4,Q5", "comma separated questions")
	concurrency := fs.Int("concurrency", 3, "concurrent runs")
	runTimeoutSec := fs.Int("run-timeout", 240, "per-run timeout in seconds")
	seed := fs.Int64("seed", defaultScheduleSeed, "schedule permutation seed")
	_ = fs.Parse(args)

	if *tag == "" {
		*tag = fmt.Sprintf("%s-%s", *phase, time.Now().Format("0102-150405"))
	}
	pathAdded := ensureShellPath()
	prompts := loadPrompts()
	groups := buildGroups(prompts)
	var selectedGroups []groupDef
	for _, id := range strings.Split(*groupsCSV, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		g, ok := groupByID(groups, id)
		if !ok {
			return fmt.Errorf("unknown group %q", id)
		}
		selectedGroups = append(selectedGroups, g)
	}
	var selectedQuestions []questionDef
	for _, id := range strings.Split(*questionsCSV, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		q, ok := questionByID(id)
		if !ok {
			return fmt.Errorf("unknown question %q", id)
		}
		selectedQuestions = append(selectedQuestions, q)
	}
	if len(selectedGroups) == 0 || len(selectedQuestions) == 0 {
		return fmt.Errorf("no groups or questions selected")
	}
	if *concurrency < 1 {
		*concurrency = 1
	}

	startedAt := time.Now()
	keyCtx, keyCancel := context.WithTimeout(context.Background(), 90*time.Second)
	choice, keyErr := selectKey(keyCtx, *keySource, *baseURL, *model, *keyFile, *backupKeyFile)
	keyCancel()
	probeFile := map[string]any{"base_url": *baseURL, "model": *model, "selected": choice.Source, "probes": choice.Probes, "error": ""}
	if keyErr != nil {
		probeFile["error"] = keyErr.Error()
		_ = writeJSONFile(filepath.Join(*outDir, "key_probe.json"), probeFile)
		return fmt.Errorf("key selection failed: %w", keyErr)
	}
	setSecrets(choice.Key)
	_ = writeJSONFile(filepath.Join(*outDir, "key_probe.json"), probeFile)

	inner, err := provider.NewProvider(&provider.ProviderConfig{
		Provider: "openai", BaseURL: *baseURL, APIKey: choice.Key, Model: *model, Timeout: 180,
	})
	if err != nil {
		return fmt.Errorf("create provider: %w", err)
	}

	workDir, _ := os.Getwd()
	commit, status := gitInfo(workDir)
	schedule := makeSchedule(*phase, *repeats, selectedQuestions, selectedGroups, *tag, *seed)
	meta := loadMeta(*outDir)
	if meta.CreatedAt == "" {
		meta.CreatedAt = startedAt.Format(time.RFC3339Nano)
	}
	meta.Model = *model
	meta.BaseURL = *baseURL
	meta.WorkDir = workDir
	meta.OutDir = *outDir
	meta.CodeCommit = commit
	meta.CodeStatus = status
	meta.MaxResultSize = maxResultSize
	meta.ShellPathAdded = pathAdded
	meta.KeyFiles = map[string]string{"primary": *keyFile, "backup": *backupKeyFile}
	meta.Prompts = promptMeta(prompts)
	meta.Questions = questions
	meta.Groups = groupsMeta(groups, metaNativeByGroup())
	meta.Service = serviceDefinition()
	inv := invocationMeta{
		Phase: *phase, Tag: *tag, StartedAt: startedAt.Format(time.RFC3339Nano),
		KeySource: choice.Source, KeyProbes: choice.Probes, Repeats: *repeats,
		Concurrency: *concurrency, RunTimeoutSec: *runTimeoutSec, ScheduleSeed: *seed,
		MaxResultSize: maxResultSize, Schedule: schedule,
	}
	meta.Invocations = append(meta.Invocations, inv)
	if err := writeMeta(*outDir, meta); err != nil {
		return err
	}

	runsPath := filepath.Join(*outDir, "runs.jsonl")
	existing := loadExistingRunIDs(runsPath)
	var pending []scheduleTask
	var skipped []string
	for _, task := range schedule {
		if existing[task.RunID] {
			skipped = append(skipped, task.RunID)
			continue
		}
		pending = append(pending, task)
	}
	inv.SkippedRunIDs = skipped
	fmt.Printf("[abc] phase=%s tag=%s model=%s key_source=%s runs=%d skipped=%d concurrency=%d timeout=%ds\n",
		*phase, *tag, *model, choice.Source, len(pending), len(skipped), *concurrency, *runTimeoutSec)

	cfg := &runConfig{
		outDir: *outDir, phase: *phase, tag: *tag, baseURL: *baseURL, model: *model,
		keySource: choice.Source, inner: inner, groups: groups, questions: questions,
		concurrency: *concurrency, runTimeout: time.Duration(*runTimeoutSec) * time.Second,
		prompts: prompts,
	}
	jobs := make(chan scheduleTask)
	var wg sync.WaitGroup
	var writeMu sync.Mutex
	var resultMu sync.Mutex
	var completed, timedOut, runErrors int
	for w := 0; w < *concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range jobs {
				q, _ := questionByID(task.Question)
				_ = q
				svc := newDocService(task.Question)
				ts := httptest.NewServer(svc)
				record := executeRun(context.Background(), cfg, task, svc, ts.URL)
				ts.Close()
				if err := writeJSONFile(filepath.Join(*outDir, "runs", task.RunID+".json"), record); err != nil {
					fmt.Printf("[abc] WARN write run file %s: %v\n", task.RunID, err)
				}
				if err := appendJSONL(runsPath, record, &writeMu); err != nil {
					fmt.Printf("[abc] WARN append runs.jsonl %s: %v\n", task.RunID, err)
				}
				resultMu.Lock()
				completed++
				if record.TimedOut {
					timedOut++
				}
				if record.RunError != "" {
					runErrors++
				}
				resultMu.Unlock()
				errPreview := ""
				if record.RunError != "" {
					errPreview = redactString(record.RunError)
					if len([]rune(errPreview)) > 160 {
						errPreview = string([]rune(errPreview)[:160]) + "…"
					}
				}
				fmt.Printf("[abc] done %s group=%s question=%s dur=%.1fs turns=%d calls=%d tools=%d timedout=%v stop=%s err=%q\n",
					task.RunID, task.Group, task.Question, float64(record.DurationMs)/1000, record.Turns,
					len(record.ProviderCalls), len(record.ToolCalls), record.TimedOut, record.Stop, errPreview)
			}
		}()
	}
	for _, task := range pending {
		jobs <- task
	}
	close(jobs)
	wg.Wait()

	inv.FinishedAt = time.Now().Format(time.RFC3339Nano)
	inv.Completed = completed
	inv.TimedOut = timedOut
	inv.RunErrors = runErrors
	meta.Invocations[len(meta.Invocations)-1] = inv
	if err := writeMeta(*outDir, meta); err != nil {
		return err
	}
	fmt.Printf("[abc] finished phase=%s tag=%s completed=%d timedout=%d run_errors=%d elapsed=%.1fs\n",
		*phase, *tag, completed, timedOut, runErrors, time.Since(startedAt).Seconds())
	return nil
}

func printSchemaInfo() {
	prompts := loadPrompts()
	groups := buildGroups(prompts)
	for _, g := range groups {
		fmt.Printf("group %s system=%d bytes skill=%s tools=%v\n", g.ID, len(g.System), g.SkillName, g.Tools)
	}
}

func main() {
	setSecrets()
	if len(os.Args) < 2 {
		printSchemaInfo()
		fmt.Println("usage: abcexperiment preflight|run [flags]")
		os.Exit(2)
	}
	mode := os.Args[1]
	var err error
	switch mode {
	case "preflight":
		err = preflightMode(os.Args[2:])
	case "run":
		err = runMode(os.Args[2:])
	default:
		err = fmt.Errorf("unknown mode %q (use preflight or run)", mode)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "[abc] ERROR: %s\n", redactString(err.Error()))
		os.Exit(1)
	}
}
