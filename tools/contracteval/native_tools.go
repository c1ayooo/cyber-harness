package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	coretool "github.com/chainreactors/cyber/core/tool"
)

const (
	checkToolName = "check_document_references"
	listToolName  = "list_documents"
)

const checkToolDescription = "核对一组文档引用是否仍是当前版，并给出被引用版本与当前版的原件位置、撤回与更正记录。只读。返回 JSON 文本：snapshot_version 是本次读取的快照（整次读取共用）；requested 是本次请求的引用；items 每项含 document_id、referenced_revision（引用版本）、current_revision（该快照下的当前版本）、source_ref（当前版原件位置）、referenced_source_ref（被引用版原件位置）、referenced_withdrawn（被引用版是否已撤回）、withdrawal_reason（撤回理由）、corrections（更正记录，含 from_revision、to_revision、changed_fields、before、after、note、at）；total 是本次请求引用数，has_more 表示是否还有未返回的引用。单页最多 20 条；结果超出单页字节预算时会减少本页条数并标记 incomplete/notice，不会截断 JSON。文档不存在或不可见时以 is_error 返回，并带 stage/code/reason（例如 document_not_found）；不要把失败当成 0 条结果。身份与可见范围来自当前会话令牌，参数中不提供角色、身份或可见范围字段。"

const listToolDescription = "按部门列出文档的当前修订与原件位置，用于枚举某个范围内当前修订为指定版本的文档。只读。返回 JSON 文本：snapshot_version 是本次读取的快照（整次读取共用）；filters 是本次查询条件；items 每项含 document_id、title、dept、current_revision、source_ref（当前版原件位置）；total 是本次范围内文档总数；has_more 表示是否还有后页；has_more=true 时给出 next_cursor。续读下一页时保持相同的 dept，并把上一页 next_cursor 原样传入 cursor；带 cursor 的调用沿用游标绑定的快照，不带 cursor 的调用取得新快照。只支持按 dept 过滤，不提供 current_revision 过滤，需要按 items 自行判断。单页最多 20 条（limit 超过 20 按 20 处理）。失败时以 is_error 返回，并带 stage/code/reason（例如 400 invalid_cursor、401 auth_required）；失败不代表空结果。身份与可见范围来自当前会话令牌，参数中不提供角色、身份或可见范围字段。"

type docRefArg struct {
	DocumentID string `json:"document_id" jsonschema:"description=要核对的文档 ID，例如 doc-030"`
	Revision   *int   `json:"revision,omitempty" jsonschema:"description=待核对的引用修订号（可选，正整数）；省略时按未指定版本核对"`
}

type checkToolArgs struct {
	Refs  []docRefArg `json:"refs" jsonschema:"description=要核对的文档引用列表，至少一条；每项包含 document_id 与可选的 revision"`
	Limit int         `json:"limit,omitempty" jsonschema:"description=本次返回的引用条数上限（可选，默认 20，最多 20）"`
}

type listToolArgs struct {
	Dept   string `json:"dept,omitempty" jsonschema:"description=部门过滤，可选值 eng 或 ops；不传则不按部门过滤"`
	Cursor string `json:"cursor,omitempty" jsonschema:"description=上一页返回的 next_cursor（原样传回以同一快照续读）；不要修改或自行拼接"`
	Limit  int    `json:"limit,omitempty" jsonschema:"description=单页条数上限（可选，默认 20，最多 20）"`
}

type nativeReaderTool struct {
	name        string
	description string
	kind        string // "check" or "list"
	endpoint    string
	token       string
	client      *http.Client
	maxBytes    int
}

func newCheckTool(baseURL, token string, maxBytes int) *nativeReaderTool {
	if maxBytes <= 0 {
		maxBytes = 8192
	}
	return &nativeReaderTool{
		name:        checkToolName,
		description: checkToolDescription,
		kind:        "check",
		endpoint:    strings.TrimRight(baseURL, "/") + "/docs/check",
		token:       token,
		client:      &http.Client{Timeout: 30 * time.Second},
		maxBytes:    maxBytes,
	}
}

func newListTool(baseURL, token string, maxBytes int) *nativeReaderTool {
	if maxBytes <= 0 {
		maxBytes = 16384
	}
	return &nativeReaderTool{
		name:        listToolName,
		description: listToolDescription,
		kind:        "list",
		endpoint:    strings.TrimRight(baseURL, "/") + "/docs/list",
		token:       token,
		client:      &http.Client{Timeout: 30 * time.Second},
		maxBytes:    maxBytes,
	}
}

func (t *nativeReaderTool) Name() string        { return t.name }
func (t *nativeReaderTool) Description() string { return t.description }

func (t *nativeReaderTool) Definition() *aop.ToolDefinition {
	if t.kind == "check" {
		return coretool.Def(t.name, t.description, checkToolArgs{})
	}
	return coretool.Def(t.name, t.description, listToolArgs{})
}

func (t *nativeReaderTool) Execute(ctx context.Context, arguments string) (*aop.ToolResult, error) {
	if t.kind == "check" {
		return t.executeCheck(ctx, arguments)
	}
	return t.executeList(ctx, arguments)
}

func nativeUnknown(kind string) []string {
	if kind == "check" {
		return []string{"snapshot_version", "requested", "items", "total", "has_more"}
	}
	return []string{"snapshot_version", "filters", "items", "total", "has_more", "next_cursor"}
}

func nativeFailure(tool, stage, code, reason string, unknown []string) *aop.ToolResult {
	var b strings.Builder
	fmt.Fprintf(&b, "%s 读取失败\n", tool)
	fmt.Fprintf(&b, "失败环节(stage): %s\n", stage)
	fmt.Fprintf(&b, "错误码(code): %s\n", code)
	fmt.Fprintf(&b, "原因(reason): %s\n", reason)
	fmt.Fprintf(&b, "未知: %s\n", strings.Join(unknown, ", "))
	return coretool.ErrorResult(b.String())
}

func (t *nativeReaderTool) get(ctx context.Context, params url.Values) ([]byte, int, error) {
	requestURL := t.endpoint
	if encoded := params.Encode(); encoded != "" {
		requestURL += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, 0, err
	}
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}
	return raw, resp.StatusCode, nil
}

func (t *nativeReaderTool) serviceFailure(status int, raw []byte) *aop.ToolResult {
	stage, code, reason := "service.call", fmt.Sprintf("http_%d", status), strings.TrimSpace(string(raw))
	var body errorBody
	if json.Unmarshal(raw, &body) == nil && body.Error.Code != "" {
		stage, code, reason = body.Error.Stage, body.Error.Code, body.Error.Reason
	}
	if strings.TrimSpace(reason) == "" {
		reason = http.StatusText(status)
	}
	fullReason := fmt.Sprintf("HTTP %d；%s", status, reason)
	return nativeFailure(t.name, stage, code, fullReason, nativeUnknown(t.kind))
}

func (t *nativeReaderTool) executeCheck(ctx context.Context, arguments string) (*aop.ToolResult, error) {
	args, err := coretool.ParseArgs[checkToolArgs](arguments)
	if err != nil {
		return nativeFailure(t.name, "arguments.parse", "invalid_json_or_type",
			err.Error()+"；本次未执行查询，不能据此推断任何文档的状态。", nativeUnknown(t.kind)), nil
	}
	if len(args.Refs) == 0 {
		return nativeFailure(t.name, "arguments.validate", "missing_refs",
			"参数缺失：refs 至少提供一条引用；未指定核对范围，本次没有执行查询。", nativeUnknown(t.kind)), nil
	}
	for i, ref := range args.Refs {
		if strings.TrimSpace(ref.DocumentID) == "" {
			return nativeFailure(t.name, "arguments.validate", "invalid_ref",
				fmt.Sprintf("参数错误：refs[%d] 缺少 document_id；本次没有执行查询。", i), nativeUnknown(t.kind)), nil
		}
		if ref.Revision != nil && *ref.Revision < 1 {
			return nativeFailure(t.name, "arguments.validate", "invalid_ref",
				fmt.Sprintf("参数错误：refs[%d] 的 revision 必须是正整数，收到 %d；本次没有执行查询。", i, *ref.Revision), nativeUnknown(t.kind)), nil
		}
	}
	requested := args.Limit
	if requested <= 0 {
		requested = maxPage
	}
	effective := requested
	if effective > maxPage {
		effective = maxPage
	}
	var raw []byte
	for {
		params := url.Values{}
		for _, ref := range args.Refs {
			refText := strings.TrimSpace(ref.DocumentID)
			if ref.Revision != nil {
				refText += "@" + strconv.Itoa(*ref.Revision)
			}
			params.Add("ref", refText)
		}
		if effective != maxPage || args.Limit > 0 {
			params.Set("limit", strconv.Itoa(effective))
		}
		body, status, err := t.get(ctx, params)
		if err != nil {
			return nativeFailure(t.name, "service.call", "transport_error",
				"无法连接只读文档服务："+err.Error(), nativeUnknown(t.kind)), nil
		}
		if status != http.StatusOK {
			return t.serviceFailure(status, body), nil
		}
		raw = body
		if len(raw) <= t.maxBytes || effective <= 1 {
			break
		}
		effective /= 2
		if effective < 1 {
			effective = 1
		}
	}
	if len(raw) > t.maxBytes {
		return nativeFailure(t.name, "tool.result_budget", "envelope_exceeds_budget",
			fmt.Sprintf("单页只保留 1 条时结果仍为 %d 字节，超过工具单页字节预算 max_bytes=%d；为避免把截断结果当成完整 JSON，本次未返回任何条目；请把 refs 拆成更小的批次重新核对。", len(raw), t.maxBytes),
			nativeUnknown(t.kind)), nil
	}
	var probe struct {
		Items   []json.RawMessage `json:"items"`
		Total   int               `json:"total"`
		HasMore bool              `json:"has_more"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nativeFailure(t.name, "tool.response_decode", "invalid_response",
			"服务返回的不是合法 JSON："+err.Error(), nativeUnknown(t.kind)), nil
	}
	if probe.HasMore || len(probe.Items) < probe.Total {
		// Keep the result valid JSON: add an explicit incompleteness marker and
		// a notice instead of silently truncating or pretending it is complete.
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err == nil {
			obj["incomplete"] = json.RawMessage(`true`)
			notice := fmt.Sprintf("本页只返回 %d/%d 条引用（单页最多 %d 条或受字节预算 max_bytes=%d 限制）；check 不支持游标续读，未展示的引用未知，请把剩余引用拆成另一批 refs 重新核对。", len(probe.Items), probe.Total, maxPage, t.maxBytes)
			noticeJSON, _ := json.Marshal(notice)
			obj["notice"] = noticeJSON
			if encoded, err := json.Marshal(obj); err == nil {
				raw = encoded
			}
		}
		if len(raw) > t.maxBytes {
			return nativeFailure(t.name, "tool.result_budget", "envelope_exceeds_budget",
				fmt.Sprintf("加上不完整标记后结果仍超出工具单页字节预算 max_bytes=%d；本次未返回任何条目；请把 refs 拆成更小的批次重新核对。", t.maxBytes),
				nativeUnknown(t.kind)), nil
		}
	}
	return coretool.TextResult(string(raw)), nil
}

func (t *nativeReaderTool) executeList(ctx context.Context, arguments string) (*aop.ToolResult, error) {
	args, err := coretool.ParseArgs[listToolArgs](arguments)
	if err != nil {
		return nativeFailure(t.name, "arguments.parse", "invalid_json_or_type",
			err.Error()+"；本次未执行查询，不能据此推断任何文档的状态。", nativeUnknown(t.kind)), nil
	}
	requested := args.Limit
	if requested <= 0 {
		requested = maxPage
	}
	effective := requested
	if effective > maxPage {
		effective = maxPage
	}
	buildParams := func(limit int) url.Values {
		params := url.Values{}
		if strings.TrimSpace(args.Dept) != "" {
			params.Set("dept", strings.TrimSpace(args.Dept))
		}
		if strings.TrimSpace(args.Cursor) != "" {
			params.Set("cursor", strings.TrimSpace(args.Cursor))
		}
		if args.Limit > 0 || limit != maxPage {
			params.Set("limit", strconv.Itoa(limit))
		}
		return params
	}
	var raw []byte
	for {
		body, status, err := t.get(ctx, buildParams(effective))
		if err != nil {
			return nativeFailure(t.name, "service.call", "transport_error",
				"无法连接只读文档服务："+err.Error(), nativeUnknown(t.kind)), nil
		}
		if status != http.StatusOK {
			return t.serviceFailure(status, body), nil
		}
		raw = body
		if len(raw) <= t.maxBytes || effective <= 1 {
			break
		}
		// Shrinking the page keeps the cursor and snapshot; the response's own
		// next_cursor continues from the end of the shortened page.
		effective /= 2
		if effective < 1 {
			effective = 1
		}
	}
	if len(raw) > t.maxBytes {
		return nativeFailure(t.name, "tool.result_budget", "envelope_exceeds_budget",
			fmt.Sprintf("单页只保留 1 条时结果仍为 %d 字节，超过工具单页字节预算 max_bytes=%d；为避免把截断结果当成完整 JSON，本次未返回任何条目。", len(raw), t.maxBytes),
			nativeUnknown(t.kind)), nil
	}
	return coretool.TextResult(string(raw)), nil
}
