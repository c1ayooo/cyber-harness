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
	boardToolName     = "saker_board"
	wakeToolName      = "saker_wake"
	focusToolName     = "saker_focus"
	factsToolName     = "saker_facts"
	changesToolName   = "saker_changes"
	readinessToolName = "saker_readiness"
)

// The output guides are shared so every tool states the same trailer contract
// the CLI writes: the four lines are always present, and the two pairs answer
// different questions. The model must retry a clipped segment with a smaller
// page instead of following an empty cursor, and may continue a complete page
// with the opaque cursor.
const (
	paginatedOutputGuide = "返回 Saker 只读 CLI 的格式化文本：每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 表示本次输出被显示预算裁剪，has_more/next_cursor 是服务端分页，两者分开读：truncated=true 时 next_cursor 为空，不要续读，保持本次其他参数并改用更小的 limit 重试同一段；truncated=false 且 has_more=true 时，把 next_cursor 原样作为 cursor 续读下一页。"

	nonPagedOutputGuide = "返回 Saker 只读 CLI 的格式化文本：每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 表示本次输出被显示预算裁剪；本工具不分页，has_more=false、next_cursor 为空，不能续读。"

	wakeOutputGuide = "返回 Saker 只读 CLI 的格式化文本：各段内每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 表示本次输出被显示预算裁剪，各段有独立预算，某段被截断时该段内容不完整，下一段仍会继续输出。has_more/next_cursor 来自 focus 段的服务端分页（wake 本身没有 limit 参数）：truncated=true 时 next_cursor 为空，不要续读，按被截断的段落改用 saker_focus（更小 limit）、saker_board 或 saker_readiness 重读；truncated=false 且 has_more=true 时，把 next_cursor 原样作为 saker_focus 的 cursor 续读 focus 页。"

	factsOutputGuide = "返回 Saker 只读 CLI 的格式化文本：每行一条 type=… 记录，末尾固定四行 trailer：truncated=…、dropped=…、has_more=…、next_cursor=…。truncated/dropped 表示本次输出被显示预算裁剪，has_more/next_cursor 是服务端分页，两者分开读：列表模式下 truncated=true 时 next_cursor 为空，不要续读，保持本次其他参数并改用更小的 limit 重试同一段；truncated=false 且 has_more=true 时，把 next_cursor 原样作为 cursor 续读下一页。ids 模式不分页（has_more=false、next_cursor 为空），此时 limit 不生效；若 ids 模式 truncated=true，请把 ids 拆成更小的批次重读。"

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

	factsToolDescription = "读取 Saker 事实。不带 ids 时列出事实，可按关键词、类型、来源意图过滤并分页；带 ids 时按 id 逐个读取详情（含正文 fact_doc 与证据 id fact_evidence），按 CLI 语义不分页，trailer 的 has_more=false 且 next_cursor 为空，此时忽略 q/kind/intent/limit/cursor。只读。参数均为可选：ids（事实 id 的字符串数组；传入时按 id 逐个读取详情，不分页）；q（关键词）；kind（事实类型）；intent（来源意图 id）；limit（正整数，每页条数，省略或 0 用 CLI 默认页大小）；cursor（上一页的 next_cursor，原样传回以续读下一页）。" +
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
	IDs    []string `json:"ids,omitempty" jsonschema:"description=事实 id 的字符串数组；传入时按 id 逐个读取详情，此时不分页且忽略 q/kind/intent/limit/cursor"`
	Q      string   `json:"q,omitempty" jsonschema:"description=关键词过滤"`
	Kind   string   `json:"kind,omitempty" jsonschema:"description=事实类型过滤"`
	Intent string   `json:"intent,omitempty" jsonschema:"description=来源意图 id"`
	Limit  int      `json:"limit,omitempty" jsonschema:"description=每页条数（正整数）；省略或 0 用 CLI 默认页大小"`
	Cursor string   `json:"cursor,omitempty" jsonschema:"description=上一页的 next_cursor，原样传回以续读下一页"`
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
		return coretool.ErrorResult(fmt.Sprintf("%s 参数无效：%v。本次未读取任何数据。\n", t.name, err)), nil
	}
	return t.exec.execute(ctx, t.name, t.verb, flags), nil
}

func newTools(run commandRunner, timeout time.Duration) []coretool.Tool {
	exec := newExecutor(run, timeout)
	return []coretool.Tool{
		newTool(boardToolName, boardToolDescription, "board", boardArgs{}, boardFlags, exec),
		newTool(wakeToolName, wakeToolDescription, "wake", wakeArgs{}, wakeFlags, exec),
		newTool(focusToolName, focusToolDescription, "focus", focusArgs{}, focusFlags, exec),
		newTool(factsToolName, factsToolDescription, "facts", factsArgs{}, factsFlags, exec),
		newTool(changesToolName, changesToolDescription, "changes", changesArgs{}, changesFlags, exec),
		newTool(readinessToolName, readinessToolDescription, "readiness", readinessArgs{}, readinessFlags, exec),
	}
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
