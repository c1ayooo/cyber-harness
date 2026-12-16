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

const checkToolDescription = "核对一组文档引用是否仍是当前版，并给出被引用版本与当前版的原件位置、撤回与更正记录。只读。返回 JSON 文本：snapshot_version 是本次读取的快照（整次读取共用）；requested 是本次请求的引用；items 每项含 document_id、referenced_revision（引用版本）、current_revision（该快照下的当前版本）、source_ref（当前版原件位置）、referenced_source_ref（被引用版原件位置）、referenced_withdrawn（被引用版是否已撤回）、withdrawal_reason（撤回理由）、corrections（更正记录，含 from_revision、to_revision、changed_fields、before、after、note、at）；total 是本次请求引用数，has_more 表示是否还有未返回的引用。单页最多 20 条；结果超出单页字节预算时会减少本页条数并标记 incomplete/notice，不会截断 JSON。单条记录的更正历史超过 8 KiB 时可按 offset 分页读：可选参数 corrections_offset（从 0 起算的非负整数偏移）与 corrections_limit（每篇文档返回的更正条数，正整数，最多 20）；传任一分页参数时 item 额外给出 corrections_total、corrections_offset、corrections_has_more、corrections_next_offset（有后页时）。自动缩窗或按窗口读取时，若 corrections_has_more=true，结果会带 incomplete:true 与 notice；本页只返回部分更正时，用同一 ref 和 corrections_offset=<corrections_next_offset> 续读，要直接看最近一条更正可用 corrections_offset=<corrections_total-1>；未展示的更正仍然存在，不要当成 0 条或不存在。单条记录即使只保留 1 条更正仍超出预算时，以 is_error 返回并说明单条记录本身超限（此时减少 refs 无效，应减少字段、改用 HTTP 或读原件/拆字段），不返回任何条目。多引用超预算时仍会减少本页引用条数并提示把剩余 refs 拆成更小的批次。文档不存在或不可见时以 is_error 返回，并带 stage/code/reason（例如 document_not_found）；不要把失败当成 0 条结果。身份与可见范围来自当前会话令牌，参数中不提供角色、身份或可见范围字段。"

const listToolDescription = "按部门列出文档的当前修订与原件位置，用于枚举某个范围内当前修订为指定版本的文档。只读。返回 JSON 文本：snapshot_version 是本次读取的快照（整次读取共用）；filters 是本次查询条件；items 每项含 document_id、title、dept、current_revision、source_ref（当前版原件位置）；total 是本次范围内文档总数；has_more 表示是否还有后页；has_more=true 时给出 next_cursor。续读下一页时保持相同的 dept，并把上一页 next_cursor 原样传入 cursor；带 cursor 的调用沿用游标绑定的快照，不带 cursor 的调用取得新快照。只支持按 dept 过滤，不提供 current_revision 过滤，需要按 items 自行判断。单页最多 20 条（limit 超过 20 按 20 处理）。失败时以 is_error 返回，并带 stage/code/reason（例如 400 invalid_cursor、401 auth_required）；失败不代表空结果。身份与可见范围来自当前会话令牌，参数中不提供角色、身份或可见范围字段。"

type docRefArg struct {
	DocumentID string `json:"document_id" jsonschema:"description=要核对的文档 ID，例如 doc-030"`
	Revision   *int   `json:"revision,omitempty" jsonschema:"description=待核对的引用修订号（可选，正整数）；省略时按未指定版本核对"`
}

type checkToolArgs struct {
	Refs              []docRefArg `json:"refs" jsonschema:"description=要核对的文档引用列表，至少一条；每项包含 document_id 与可选的 revision"`
	Limit             int         `json:"limit,omitempty" jsonschema:"description=本次返回的引用条数上限（可选，默认 20，最多 20）"`
	CorrectionsOffset *int        `json:"corrections_offset,omitempty" jsonschema:"description=单条记录的更正分页起点（可选，从 0 起算的非负整数；传任一分页参数即启用窗口并返回 corrections_total/offset/has_more/next_offset 字段）"`
	CorrectionsLimit  *int        `json:"corrections_limit,omitempty" jsonschema:"description=每篇文档本次返回的更正条数（可选，正整数，最多 20；不传时在启用分页的情况下默认不限制；用于单条更正历史超过单页字节预算时按窗口读取）"`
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

type checkProbeItem struct {
	DocumentID            string            `json:"document_id"`
	Corrections           []json.RawMessage `json:"corrections"`
	CorrectionsTotal      *int              `json:"corrections_total"`
	CorrectionsOffset     *int              `json:"corrections_offset"`
	CorrectionsHasMore    *bool             `json:"corrections_has_more"`
	CorrectionsNextOffset *int              `json:"corrections_next_offset"`
}

type checkProbe struct {
	Items   []checkProbeItem `json:"items"`
	Total   int              `json:"total"`
	HasMore bool             `json:"has_more"`
}

func refIncompleteNotice(showing, total, maxPage, maxBytes int) string {
	return fmt.Sprintf("本页只返回 %d/%d 条引用（单页最多 %d 条或受字节预算 max_bytes=%d 限制）；check 不支持游标续读，未展示的引用未知，请把剩余引用拆成另一批 refs 重新核对。", showing, total, maxPage, maxBytes)
}

// correctionsIncompleteNotice explains how to continue reading a partial
// corrections window. It never fills in unreturned corrections; it only
// points at the next page and at the last offset the server reported.
func correctionsIncompleteNotice(items []checkProbeItem) (string, bool) {
	var parts []string
	for _, item := range items {
		if item.CorrectionsHasMore == nil || !*item.CorrectionsHasMore {
			continue
		}
		total := 0
		if item.CorrectionsTotal != nil {
			total = *item.CorrectionsTotal
		}
		offset := 0
		if item.CorrectionsOffset != nil {
			offset = *item.CorrectionsOffset
		}
		shown := len(item.Corrections)
		next := offset + shown
		if item.CorrectionsNextOffset != nil {
			next = *item.CorrectionsNextOffset
		}
		last := total - 1
		if last < 0 {
			last = 0
		}
		page := fmt.Sprintf("本页只给了前 %d 条更正", shown)
		if offset > 0 {
			page = fmt.Sprintf("本页只给了第 %d–%d 条更正", offset+1, offset+shown)
		}
		id := item.DocumentID
		if id == "" {
			id = "该引用"
		}
		parts = append(parts, fmt.Sprintf("%s：%s（共 %d 条，corrections_has_more=true）；用同一 ref 并传 corrections_offset=%d 续读（可同时传 corrections_limit）；要最近更正可直接用 corrections_offset=%d（即 offset=%d）", id, page, total, next, last, last))
	}
	if len(parts) == 0 {
		return "", false
	}
	prefix := ""
	if len(parts) > 1 {
		prefix = fmt.Sprintf("本页有 %d 条引用的更正未展示完：", len(parts))
	}
	return prefix + strings.Join(parts, "；") + "。未展示的更正仍然存在，不要当成 0 条或不存在。", true
}

// addCheckIncompleteMarkers adds incomplete/notice when this page is only a
// part of the requested references or of an item's corrections. The second
// result is false when the marked JSON no longer fits the page budget, so the
// caller can shrink the window/page instead of returning truncated JSON.
func addCheckIncompleteMarkers(raw []byte, probe checkProbe, maxPage, maxBytes int) ([]byte, bool) {
	refIncomplete := probe.HasMore || len(probe.Items) < probe.Total
	corrNotice, corrIncomplete := correctionsIncompleteNotice(probe.Items)
	if !refIncomplete && !corrIncomplete {
		return raw, true
	}
	var notices []string
	if refIncomplete {
		notices = append(notices, refIncompleteNotice(len(probe.Items), probe.Total, maxPage, maxBytes))
	}
	if corrNotice != "" {
		notices = append(notices, corrNotice)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, false
	}
	obj["incomplete"] = json.RawMessage(`true`)
	noticeJSON, err := json.Marshal(strings.Join(notices, " "))
	if err != nil {
		return nil, false
	}
	obj["notice"] = noticeJSON
	encoded, err := json.Marshal(obj)
	if err != nil {
		return nil, false
	}
	return encoded, len(encoded) <= maxBytes
}

// singleRecordBudgetFailure is the Q6 terminal error: one record cannot fit
// even with a single correction, so reducing refs is not a valid remedy.
func singleRecordBudgetFailure(tool string, maxBytes, observedBytes int, markerOnly bool) *aop.ToolResult {
	budget := fmt.Sprintf("max_bytes=%d", maxBytes)
	if maxBytes == 8192 {
		budget = "8 KiB 的单页字节预算（max_bytes=8192）"
	}
	reason := fmt.Sprintf("单条记录本身超过 %s；即使只保留 1 条更正，响应仍为 %d 字节；减少 refs 对单条记录无效，本次未返回任何条目，不能据此推断该文档不存在或没有更正。请减少字段、改用 HTTP 读取、读原件，或拆字段后再读。", budget, observedBytes)
	if markerOnly {
		reason = fmt.Sprintf("单条记录本身未超过 %s，但加上 incomplete/notice 标记后达到 %d 字节，仍超出单页字节预算；本次未返回任何条目，不能据此推断该文档不存在或没有更正。请减少字段、改用 HTTP 读取、读原件，或拆字段后再读。", budget, observedBytes)
	}
	return nativeFailure(tool, "tool.result_budget", "envelope_exceeds_budget", reason, nativeUnknown("check"))
}

// shrinkCorrectionsLimits lists the smaller correction windows to try when an
// explicit window does not fit the page budget. They never exceed the
// requested limit.
func shrinkCorrectionsLimits(limit *int) []int {
	upper := maxCorrectionsPage
	if limit != nil && *limit < upper {
		upper = *limit
	}
	var out []int
	for _, v := range []int{5, 3, 2, 1} {
		if v < upper {
			out = append(out, v)
		}
	}
	return out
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
	initialRefLimit := requested
	if initialRefLimit > maxPage {
		initialRefLimit = maxPage
	}
	explicitOffset := args.CorrectionsOffset
	explicitLimit := args.CorrectionsLimit
	pagingRequested := explicitOffset != nil || explicitLimit != nil

	fetch := func(refLimit int, corrOffset, corrLimit *int) ([]byte, *aop.ToolResult) {
		params := url.Values{}
		for _, ref := range args.Refs {
			refText := strings.TrimSpace(ref.DocumentID)
			if ref.Revision != nil {
				refText += "@" + strconv.Itoa(*ref.Revision)
			}
			params.Add("ref", refText)
		}
		if refLimit != maxPage || args.Limit > 0 {
			params.Set("limit", strconv.Itoa(refLimit))
		}
		if corrOffset != nil {
			params.Set("corrections_offset", strconv.Itoa(*corrOffset))
		}
		if corrLimit != nil {
			params.Set("corrections_limit", strconv.Itoa(*corrLimit))
		}
		body, status, err := t.get(ctx, params)
		if err != nil {
			return nil, nativeFailure(t.name, "service.call", "transport_error",
				"无法连接只读文档服务："+err.Error(), nativeUnknown(t.kind))
		}
		if status != http.StatusOK {
			return nil, t.serviceFailure(status, body)
		}
		return body, nil
	}

	type checkAttempt struct {
		body    []byte
		probe   checkProbe
		rawLen  int
		rawOver bool
		fit     bool
		failure *aop.ToolResult
	}
	try := func(refLimit int, corrOffset, corrLimit *int) checkAttempt {
		raw, failure := fetch(refLimit, corrOffset, corrLimit)
		if failure != nil {
			return checkAttempt{failure: failure}
		}
		if len(raw) > t.maxBytes {
			return checkAttempt{rawLen: len(raw), rawOver: true}
		}
		var probe checkProbe
		if err := json.Unmarshal(raw, &probe); err != nil {
			return checkAttempt{failure: nativeFailure(t.name, "tool.response_decode", "invalid_response",
				"服务返回的不是合法 JSON："+err.Error(), nativeUnknown(t.kind))}
		}
		body, fit := addCheckIncompleteMarkers(raw, probe, maxPage, t.maxBytes)
		if !fit {
			observed := len(body)
			if observed == 0 {
				observed = len(raw)
			}
			return checkAttempt{probe: probe, rawLen: observed}
		}
		return checkAttempt{body: body, probe: probe, fit: true}
	}

	if !pagingRequested {
		refLimit := initialRefLimit
		var last checkAttempt
		for {
			last = try(refLimit, nil, nil)
			if last.failure != nil {
				return last.failure, nil
			}
			if last.fit {
				return coretool.TextResult(string(last.body)), nil
			}
			if refLimit <= 1 {
				break
			}
			refLimit /= 2
			if refLimit < 1 {
				refLimit = 1
			}
		}
		// Still over budget with one reference (Q6): retry at offset 0 with a
		// corrections window instead of failing and suggesting "split refs",
		// which cannot help a single item.
		autoOffset := 0
		for _, window := range []int{5, 3, 2, 1} {
			corrLimit := window
			at := try(1, &autoOffset, &corrLimit)
			if at.failure != nil {
				return at.failure, nil
			}
			if at.fit {
				return coretool.TextResult(string(at.body)), nil
			}
			last = at
		}
		if last.rawOver || last.probe.Total <= 1 {
			return singleRecordBudgetFailure(t.name, t.maxBytes, last.rawLen, !last.rawOver), nil
		}
		// Multiple refs remain and even the marked single-ref page overflows;
		// splitting the refs is a valid remedy here.
		return nativeFailure(t.name, "tool.result_budget", "envelope_exceeds_budget",
			fmt.Sprintf("加上不完整标记后结果仍超出工具单页字节预算 max_bytes=%d；本次未返回任何条目；请把 refs 拆成更小的批次重新核对。", t.maxBytes),
			nativeUnknown(t.kind)), nil
	}

	// Explicit paging: request the window directly. If it still exceeds the
	// budget, shrink the corrections window; if several refs still do not fit,
	// shrink the ref page too. A single record that cannot fit even one
	// correction ends with the single-record budget error.
	refLimit := initialRefLimit
	var last checkAttempt
	for {
		windows := []*int{explicitLimit}
		for _, smaller := range shrinkCorrectionsLimits(explicitLimit) {
			v := smaller
			windows = append(windows, &v)
		}
		for _, windowLimit := range windows {
			at := try(refLimit, explicitOffset, windowLimit)
			if at.failure != nil {
				return at.failure, nil
			}
			if at.fit {
				return coretool.TextResult(string(at.body)), nil
			}
			last = at
		}
		if refLimit <= 1 {
			break
		}
		refLimit /= 2
		if refLimit < 1 {
			refLimit = 1
		}
	}
	return singleRecordBudgetFailure(t.name, t.maxBytes, last.rawLen, !last.rawOver), nil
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
