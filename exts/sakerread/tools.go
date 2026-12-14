package sakerread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	coretool "github.com/chainreactors/cyber/core/tool"
)

const (
	sakerToolPrefix = "saker_"

	// The topic names are the CLI read verbs and the saker_help topic values;
	// each tool name is the prefix plus its topic so the two cannot drift.
	boardTopic     = "board"
	wakeTopic      = "wake"
	focusTopic     = "focus"
	factsTopic     = "facts"
	changesTopic   = "changes"
	readinessTopic = "readiness"

	boardToolName     = sakerToolPrefix + boardTopic
	wakeToolName      = sakerToolPrefix + wakeTopic
	focusToolName     = sakerToolPrefix + focusTopic
	factsToolName     = sakerToolPrefix + factsTopic
	changesToolName   = sakerToolPrefix + changesTopic
	readinessToolName = sakerToolPrefix + readinessTopic

	helpToolName = "saker_help"
)

// readToolNames lists the six Saker read-only CLI verbs in registration order.
// saker_help is deliberately not in this list: it is a local contract lookup
// that never runs the CLI or reads the ledger, and it is registered only in
// layered mode.
var readToolNames = []string{
	boardToolName, wakeToolName, focusToolName, factsToolName, changesToolName, readinessToolName,
}

// readToolTopics are the six saker_help topic values in fixed order; each is
// the read tool name without the saker_ prefix.
var readToolTopics = []string{
	boardTopic, wakeTopic, focusTopic, factsTopic, changesTopic, readinessTopic,
}

// The output guides are shared so every tool states the same trailer contract
// the CLI writes: the four lines are always present, and the two pairs answer
// different questions. The model must retry a clipped segment with a smaller
// page instead of following an empty cursor, and may continue a complete page
// with the opaque cursor.
const (
	paginatedOutputGuide = "返回 Saker 只读 CLI 的格式化文本：每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 表示本次输出被显示预算裁剪，has_more/next_cursor 是服务端分页，两者分开读：truncated=true 时 next_cursor 为空，不要续读，保持本次其他参数并改用更小的 limit 重试同一段；truncated=false 且 has_more=true 时，把 next_cursor 原样作为 cursor 续读下一页。"

	nonPagedOutputGuide = "返回 Saker 只读 CLI 的格式化文本：每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 表示本次输出被显示预算裁剪；本工具不分页，has_more=false、next_cursor 为空，不能续读。"

	wakeOutputGuide = "返回 Saker 只读 CLI 的格式化文本：各段内每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 表示本次输出被显示预算裁剪，各段有独立预算，某段被截断时该段内容不完整，下一段仍会继续输出。has_more/next_cursor 来自 focus 段的服务端分页（wake 本身没有 limit 参数）：truncated=true 时 next_cursor 为空，不要续读，按被截断的段落改用 saker_focus（更小 limit）、saker_board 或 saker_readiness 重读；truncated=false 且 has_more=true 时，把 next_cursor 原样作为 saker_focus 的 cursor 续读 focus 页。"

	factsOutputGuide = "返回 Saker 只读 CLI 格式化文本：每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 是显示预算裁剪；has_more/next_cursor 是服务端分页。列表模式：truncated=true 时 next_cursor 为空，保持其他参数改用更小 limit 重试；truncated=false 且 has_more=true 时把 next_cursor 原样作为 cursor 续读。ids 模式没有服务端分页（trailer 恒为 has_more=false、next_cursor 为空）：单个 id 的详情看 fact_doc/fact_evidence 行的 has_more、next_offset 与 notice 续读；未展示内容仍然存在，不要当成空事实、0 条或不存在。单条证据 ID 超过本页预算时该行 blocked=true、next_offset 为空，不要循环重试，改用 HTTP 或读原件。"

	errorGuide = "非 0 退出返回错误文本，包含退出码与 CLI 的 stderr 原因；缺少 Saker 环境、超时或取消也返回明确错误文本。不要把失败当成空结果。仅 Saker 会话可用。"
)

const (
	boardToolDescription = "读取 Saker 账本 board：项目暂停状态、各实体计数、目标、意图、前沿以及最近事实/笔记。只读，无参数，不分页。" +
		nonPagedOutputGuide +
		"若 truncated=true 则本次显示被裁剪、内容不完整；board 不支持 cursor，需要完整列表时改用 saker_focus、saker_facts 或 saker_changes 分页读取。" +
		errorGuide

	wakeToolDescription = "读取 Saker 唤醒摘要：一次返回 board、当前意图的 focus 与 readiness 三段（以 ## board、## focus、## readiness 分隔）。只读，本身不分页（没有 limit 或 cursor 参数）；参数 intent 可选：意图 id，省略时用当前会话意图（SAKER_SELF），未提供且无 SAKER_SELF 时 focus/readiness 段给出跳过提示。" +
		wakeOutputGuide +
		errorGuide

	focusToolDescription = "读取 Saker 当前意图的焦点页：事实按 hot/warm/cold 分层并给出各层计数与分页游标。只读，分页。参数均为可选：intent（意图 id，省略时用当前会话意图 SAKER_SELF）；layer（hot/warm/cold 之一，省略表示全部层）；limit（正整数，每页条数，省略或 0 用 CLI 默认页大小）；cursor（上一页的 next_cursor，原样传回以续读下一页）。" +
		paginatedOutputGuide +
		errorGuide

	factsToolDescription = "读取 Saker 事实。不带 ids 时列出事实，可按关键词、类型、来源意图过滤并分页；带 ids 时按 id 读取详情（正文 fact_doc、证据 id fact_evidence），只读。可选参数：ids（事实 id 数组）；列表模式用 q、kind、intent、limit、cursor；单个 id 详情用 doc_offset/doc_limit（正文字节窗口：起点、上限）与 evidence_offset/evidence_limit（证据 id 窗口：起点、个数）。ids 模式忽略 q/kind/intent/limit/cursor，trailer 的 has_more=false、next_cursor 为空。单个 id 默认自动分页到预算内：按 fact_doc/fact_evidence 的 next_offset 传 doc_offset 或 evidence_offset 续读；带任一 doc 参数只返回正文窗口，带任一 evidence 参数只返回证据窗口（元数据始终返回）。limit 是上限，实际可能因预算更小；offset/next_offset 分别是正文（输出中已归一换行/制表符的文本）的字节偏移和证据 id 的条数偏移。每次读取取当前版本，续读要核对 fact 行的 claim_version，变化时从 offset=0 重读，不拼接跨版本窗口。withheld=true 的 fact 行只给身份、撤回状态与原因，正文/证据未展示，不是空事实或不存在，也没有字段窗口。多个 id 只返回每个事实的有界预览；要读完某事实请单独传该 id；仅多 id 导致整页 truncated=true 时才拆批或逐个读取。单个 id 的单条记录本身超预算时不会建议拆 ids：用字段窗口续读、改用 HTTP 读该事实或读原件。" +
		factsOutputGuide +
		errorGuide

	changesToolDescription = "读取 Saker 变更页：先给出当前窗口，再给出 watermark 之后的变更记录。只读，分页。参数均为可选：since（非负整数 watermark，只看该 seq 之后的变更，省略表示从头读取）；limit（正整数，每页条数，省略或 0 用 CLI 默认页大小）；cursor（上一页的 next_cursor，原样传回以续读下一页）。" +
		paginatedOutputGuide +
		errorGuide

	readinessToolDescription = "读取 Saker 当前意图的前提就绪情况：每个 premise 的状态、完整性、版本与原因。只读，不分页；参数 intent 可选：意图 id，省略时用当前会话意图（SAKER_SELF）。" +
		nonPagedOutputGuide +
		"若 truncated=true 则本次显示被裁剪、内容不完整，不要据此断言全部前提；readiness 不支持 cursor 续读。" +
		errorGuide
)

// factsLayeredDescription is the short always-resident contract used when
// SAKER_READ_HELP=layered. It keeps the honesty-critical semantics: what the
// tool reads, how list mode differs from ids mode, how one id's detail windows
// continue with next_offset, that several ids only get bounded previews, that
// every read is the current version and claim_version must be checked across
// pages, what withheld rows mean, that undisplayed content is not absent, and
// that errors are not empty results. It also states that a single id is
// auto-paged to the page budget, so the model does not have to guess a small
// window, and puts the saker_help pointer (with the edge cases that call for
// it) before the details. Do not cut these safety clauses to shorten it.
const factsLayeredDescription = "读取 Saker 事实（只读）。遇到 blocked 单条证据、跨页版本变化、多 id 预览、错误边界或需要完整契约时，查 saker_help({topic:\"facts\"})。不带 ids 时列表（q/kind/intent 过滤，limit/cursor 分页）；带 ids 时读详情（fact_doc 正文、fact_evidence 证据 id），忽略列表参数，无服务端分页。" +
	"单个 id 默认自动装页到预算内，无需自行猜小窗口；doc_offset/doc_limit 读正文窗口，evidence_offset/evidence_limit 读证据 id 窗口；带任一 doc 参数只返回正文，带任一 evidence 参数只返回证据，元数据始终返回；按 fact_doc/fact_evidence 的 next_offset 续读。" +
	"每次读取取当前版本，跨页核对 claim_version，变化时从 offset=0 重读，不拼接跨版本窗口。" +
	"多个 id 只给有界预览，读完某事实须单独传该 id；仅多 id 导致整页 truncated=true 时才拆批或逐个读取。" +
	"withheld=true 的 fact 行只给身份、撤回状态与原因，不是空事实或不存在，也没有字段窗口。" +
	"未展示内容仍然存在，不要当成空事实、0 条或不存在；错误返回错误文本，不是空结果；仅 Saker 会话可用。" +
	"输出为 type=… 行与末尾 truncated/dropped/has_more/next_cursor trailer。"

type boardArgs struct{}

type wakeArgs struct {
	Intent string `json:"intent,omitempty" jsonschema:"description=意图 id；省略时用当前会话意图（SAKER_SELF）"`
}

type focusArgs struct {
	Intent string `json:"intent,omitempty" jsonschema:"description=意图 id；省略时用当前会话意图（SAKER_SELF）"`
	Layer  string `json:"layer,omitempty" jsonschema:"description=焦点分层，可选 hot、warm、cold；省略表示全部层,enum=hot,enum=warm,enum=cold"`
	Limit  int    `json:"limit,omitempty" jsonschema:"description=每页条数（正整数）；省略或 0 用 CLI 默认页大小"`
	Cursor string `json:"cursor,omitempty" jsonschema:"description=上一页的 next_cursor，原样传回以续读下一页"`
}

type factsArgs struct {
	IDs            []string `json:"ids,omitempty" jsonschema:"description=事实 id 的字符串数组；传入时按 id 逐个读取详情，此时忽略 q/kind/intent/limit/cursor"`
	Q              string   `json:"q,omitempty" jsonschema:"description=关键词过滤"`
	Kind           string   `json:"kind,omitempty" jsonschema:"description=事实类型过滤"`
	Intent         string   `json:"intent,omitempty" jsonschema:"description=来源意图 id"`
	Limit          int      `json:"limit,omitempty" jsonschema:"description=每页条数（正整数）；省略或 0 用 CLI 默认页大小"`
	Cursor         string   `json:"cursor,omitempty" jsonschema:"description=上一页的 next_cursor，原样传回以续读下一页"`
	DocOffset      *int     `json:"doc_offset,omitempty" jsonschema:"description=单个 id 的正文起始字节偏移（非负整数；仅与恰好一个 ids 元素一起用；带任一 doc 参数只返回正文窗口）"`
	DocLimit       *int     `json:"doc_limit,omitempty" jsonschema:"description=单个 id 本次返回正文字节上限（非负整数；0 表示按页面预算自动；实际可能更小）"`
	EvidenceOffset *int     `json:"evidence_offset,omitempty" jsonschema:"description=单个 id 的证据 id 列表起始下标（非负整数；仅与恰好一个 ids 元素一起用；带任一 evidence 参数只返回证据窗口）"`
	EvidenceLimit  *int     `json:"evidence_limit,omitempty" jsonschema:"description=单个 id 本次返回证据 id 个数上限（非负整数；0 表示按页面预算自动；实际可能更小）"`
}

type changesArgs struct {
	Since  *uint64 `json:"since,omitempty" jsonschema:"description=非负整数 watermark（seq）；只看该 watermark 之后的变更，省略表示从头读取"`
	Limit  int     `json:"limit,omitempty" jsonschema:"description=每页条数（正整数）；省略或 0 用 CLI 默认页大小"`
	Cursor string  `json:"cursor,omitempty" jsonschema:"description=上一页的 next_cursor，原样传回以续读下一页"`
}

type readinessArgs struct {
	Intent string `json:"intent,omitempty" jsonschema:"description=意图 id；省略时用当前会话意图（SAKER_SELF）"`
}

// cliTool is one Saker read verb exposed as a model tool. Arguments are decoded
// strictly into the verb's own struct, then mapped to flags; execution happens
// at the shared executor boundary.
type cliTool struct {
	name        string
	description string
	verb        string
	args        any
	flags       func(string) ([]string, error)
	exec        *executor
}

func (t *cliTool) Name() string        { return t.name }
func (t *cliTool) Description() string { return t.description }

func (t *cliTool) Definition() *aop.ToolDefinition {
	return coretool.Def(t.name, t.description, t.args)
}

func (t *cliTool) Execute(ctx context.Context, arguments string) (*aop.ToolResult, error) {
	flags, err := t.flags(arguments)
	if err != nil {
		return invalidArgumentsResult(t.name, err), nil
	}
	return t.exec.execute(ctx, t.name, t.verb, flags), nil
}

func newTools(run commandRunner, timeout time.Duration) []coretool.Tool {
	return newToolsForMode(run, timeout, readHelpModeFull)
}

// newToolsForMode builds the model-facing read surface for one help mode. Full
// keeps the six long descriptions unchanged; layered swaps only saker_facts to
// the short resident contract and appends the local saker_help lookup. The
// other five tools describe the same contract in both modes so an A/B run
// isolates how the facts contract is delivered.
func newToolsForMode(run commandRunner, timeout time.Duration, mode readHelpMode) []coretool.Tool {
	exec := newExecutor(run, timeout)
	layered := mode == readHelpModeLayered
	factsDescription := factsToolDescription
	if layered {
		factsDescription = factsLayeredDescription
	}
	tools := []coretool.Tool{
		newTool(boardToolName, boardToolDescription, boardTopic, boardArgs{}, boardFlags, exec),
		newTool(wakeToolName, wakeToolDescription, wakeTopic, wakeArgs{}, wakeFlags, exec),
		newTool(focusToolName, focusToolDescription, focusTopic, focusArgs{}, focusFlags, exec),
		newTool(factsToolName, factsDescription, factsTopic, factsArgs{}, factsFlags, exec),
		newTool(changesToolName, changesToolDescription, changesTopic, changesArgs{}, changesFlags, exec),
		newTool(readinessToolName, readinessToolDescription, readinessTopic, readinessArgs{}, readinessFlags, exec),
	}
	if layered {
		tools = append(tools, newHelpTool())
	}
	return tools
}

func newTool(name, description, verb string, args any, flags func(string) ([]string, error), exec *executor) *cliTool {
	return &cliTool{name: name, description: description, verb: verb, args: args, flags: flags, exec: exec}
}

// decodeArgs decodes the model's JSON arguments strictly: unknown fields are
// rejected because an ignored filter (for example a misspelled "layers") would
// silently return unfiltered ledger data. Empty arguments mean "all defaults",
// which is how a no-argument call can arrive from some transports.
func decodeArgs[T any](arguments string) (T, error) {
	var args T
	if strings.TrimSpace(arguments) == "" {
		return args, nil
	}
	decoder := json.NewDecoder(strings.NewReader(arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil {
		return args, argumentError(err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return args, errors.New("参数 JSON 之后有多余内容")
	}
	return args, nil
}

func argumentError(err error) error {
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return fmt.Errorf("未知参数 %s", field)
	}
	return fmt.Errorf("参数 JSON 无效：%v", err)
}

// invalidArgumentsResult gives every tool the same argument-error shape: the
// tool name, the cause, and the fact that no data was read. saker_help uses it
// too, so a missing or unknown topic cannot look like an empty contract.
func invalidArgumentsResult(tool string, err error) *aop.ToolResult {
	return coretool.ErrorResult(fmt.Sprintf("%s 参数无效：%v。本次未读取任何数据。\n", tool, err))
}

func boardFlags(arguments string) ([]string, error) {
	if _, err := decodeArgs[boardArgs](arguments); err != nil {
		return nil, err
	}
	return nil, nil
}

func wakeFlags(arguments string) ([]string, error) {
	args, err := decodeArgs[wakeArgs](arguments)
	if err != nil {
		return nil, err
	}
	var flags []string
	if intent := strings.TrimSpace(args.Intent); intent != "" {
		flags = append(flags, "--intent", intent)
	}
	return flags, nil
}

func focusFlags(arguments string) ([]string, error) {
	args, err := decodeArgs[focusArgs](arguments)
	if err != nil {
		return nil, err
	}
	var flags []string
	if intent := strings.TrimSpace(args.Intent); intent != "" {
		flags = append(flags, "--intent", intent)
	}
	if layer := strings.TrimSpace(args.Layer); layer != "" {
		switch layer {
		case "hot", "warm", "cold":
			flags = append(flags, "--layer", layer)
		default:
			return nil, fmt.Errorf("layer 只能是 hot/warm/cold，收到 %q", args.Layer)
		}
	}
	flags, err = appendLimit(flags, args.Limit)
	if err != nil {
		return nil, err
	}
	if args.Cursor != "" {
		flags = append(flags, "--cursor", args.Cursor)
	}
	return flags, nil
}

// appendFactDetailFlags maps the single-id detail windows. The flags are only
// valid with exactly one id: one record has its own offsets, so applying them
// to several ids would silently give every id the same window. A caller with
// several ids reads them one at a time (or pages the list) instead.
func appendFactDetailFlags(flags []string, args factsArgs) ([]string, error) {
	if args.DocOffset == nil && args.DocLimit == nil && args.EvidenceOffset == nil && args.EvidenceLimit == nil {
		return flags, nil
	}
	if len(args.IDs) != 1 {
		return nil, fmt.Errorf("doc_offset/doc_limit/evidence_offset/evidence_limit 只能与恰好一个 ids 元素一起使用；多个 id 请逐个读取")
	}
	appendValue := func(name, flag string, value *int) error {
		if value == nil {
			return nil
		}
		if *value < 0 {
			return fmt.Errorf("%s 必须是非负整数，收到 %d", name, *value)
		}
		flags = append(flags, flag, strconv.Itoa(*value))
		return nil
	}
	if err := appendValue("doc_offset", "--doc-offset", args.DocOffset); err != nil {
		return nil, err
	}
	if err := appendValue("doc_limit", "--doc-limit", args.DocLimit); err != nil {
		return nil, err
	}
	if err := appendValue("evidence_offset", "--evidence-offset", args.EvidenceOffset); err != nil {
		return nil, err
	}
	if err := appendValue("evidence_limit", "--evidence-limit", args.EvidenceLimit); err != nil {
		return nil, err
	}
	return flags, nil
}

func factsFlags(arguments string) ([]string, error) {
	args, err := decodeArgs[factsArgs](arguments)
	if err != nil {
		return nil, err
	}
	var flags []string
	if len(args.IDs) > 0 {
		ids := make([]string, 0, len(args.IDs))
		for index, id := range args.IDs {
			id = strings.TrimSpace(id)
			if id == "" {
				return nil, fmt.Errorf("ids[%d] 不能为空", index)
			}
			ids = append(ids, id)
		}
		flags = append(flags, "--ids", strings.Join(ids, ","))
	}
	if q := strings.TrimSpace(args.Q); q != "" {
		flags = append(flags, "--q", q)
	}
	if kind := strings.TrimSpace(args.Kind); kind != "" {
		flags = append(flags, "--kind", kind)
	}
	if intent := strings.TrimSpace(args.Intent); intent != "" {
		flags = append(flags, "--intent", intent)
	}
	flags, err = appendLimit(flags, args.Limit)
	if err != nil {
		return nil, err
	}
	if args.Cursor != "" {
		flags = append(flags, "--cursor", args.Cursor)
	}
	flags, err = appendFactDetailFlags(flags, args)
	if err != nil {
		return nil, err
	}
	return flags, nil
}

func changesFlags(arguments string) ([]string, error) {
	args, err := decodeArgs[changesArgs](arguments)
	if err != nil {
		return nil, err
	}
	var flags []string
	if args.Since != nil {
		flags = append(flags, "--since", strconv.FormatUint(*args.Since, 10))
	}
	flags, err = appendLimit(flags, args.Limit)
	if err != nil {
		return nil, err
	}
	if args.Cursor != "" {
		flags = append(flags, "--cursor", args.Cursor)
	}
	return flags, nil
}

func readinessFlags(arguments string) ([]string, error) {
	args, err := decodeArgs[readinessArgs](arguments)
	if err != nil {
		return nil, err
	}
	var flags []string
	if intent := strings.TrimSpace(args.Intent); intent != "" {
		flags = append(flags, "--intent", intent)
	}
	return flags, nil
}

// appendLimit maps limit to --limit when positive; 0 means the CLI default page
// size, and negative values are rejected before spawning the CLI.
func appendLimit(flags []string, limit int) ([]string, error) {
	if limit < 0 {
		return nil, fmt.Errorf("limit 必须是非负整数，收到 %d", limit)
	}
	if limit > 0 {
		flags = append(flags, "--limit", strconv.Itoa(limit))
	}
	return flags, nil
}
