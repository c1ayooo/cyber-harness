package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Synthetic read-only document service for the A/B/C experiment.
//
// Every run gets a fresh instance. Nothing here is shared with the real Saker
// control plane or with real project data. The only credential is the synthetic
// lab token; no real API key ever reaches this service.

const (
	labEpoch           = "lab-2026-12-14"
	labToken           = "lab-token-a"
	initialSeq         = 50
	maxPage            = 20
	maxCorrectionsPage = 20
)

// Q7 asks about these twenty references; each has five content corrections
// (1->2 ... 5->6) and current revision 6. None of them participates in the
// Q1-Q5 expected answers (Q2 counts eng v3 documents; Q3/Q4 use ops; Q1 uses
// doc-030/007/018; Q5 uses doc-999), so making them current=6 leaves Q1-Q5
// expectations unchanged.
var q7DocIDs = []string{
	"doc-001", "doc-002", "doc-004", "doc-005", "doc-006",
	"doc-008", "doc-009", "doc-010", "doc-011", "doc-013",
	"doc-014", "doc-015", "doc-016", "doc-017", "doc-019",
	"doc-020", "doc-021", "doc-022", "doc-024", "doc-025",
}

func q7DocSet() map[string]bool {
	set := make(map[string]bool, len(q7DocIDs))
	for _, id := range q7DocIDs {
		set[id] = true
	}
	return set
}

type snapshotVersion struct {
	Epoch string `json:"epoch"`
	Seq   int    `json:"seq"`
}

type correctionOut struct {
	FromRevision  int      `json:"from_revision"`
	ToRevision    int      `json:"to_revision"`
	ChangedFields []string `json:"changed_fields"`
	Before        string   `json:"before"`
	After         string   `json:"after"`
	Note          string   `json:"note"`
	At            string   `json:"at"`
}

type correctionDef struct {
	correctionOut
	AvailableFromSeq int
}

type docDefinition struct {
	ID              string
	Title           string
	Dept            string
	InitialRevision int
	Withdrawn       map[int]string // revision -> withdrawal reason
	Corrections     []correctionDef
}

func buildDocs() (map[string]*docDefinition, []string) {
	docs := make(map[string]*docDefinition, 50)
	order := make([]string, 0, 50)
	q7Set := q7DocSet()
	for i := 1; i <= 50; i++ {
		id := fmt.Sprintf("doc-%03d", i)
		d := &docDefinition{ID: id, Title: fmt.Sprintf("核对文档 %02d", i), Dept: "eng"}
		if i >= 46 {
			d.Dept = "ops"
		}
		rev := 1
		if d.Dept == "eng" {
			switch i {
			case 3, 12, 23, 37, 41, 44:
				rev = 3
			default:
				if i%3 == 0 {
					rev = 2
				}
			}
		} else {
			switch i {
			case 46, 48:
				rev = 2
			}
		}
		// Explicit current revisions required by the task definition.
		switch id {
		case "doc-007":
			rev = 2
		case "doc-018":
			rev = 2
		case "doc-030":
			rev = 1
		case "doc-046":
			rev = 2
		case "doc-048":
			rev = 2
		}
		// Q6: doc-031 has 600 corrections (1->2 ... 600->601), current=601.
		if id == "doc-031" {
			rev = 601
		}
		// Q7: each of the twenty documents is at current=6.
		if q7Set[id] {
			rev = 6
		}
		d.InitialRevision = rev
		switch id {
		case "doc-007":
			d.Corrections = []correctionDef{{
				correctionOut: correctionOut{
					FromRevision: 1, ToRevision: 2,
					ChangedFields: []string{"owner"}, Before: "甲", After: "乙",
					Note: "负责人更正：由甲改为乙", At: "2026-12-14T09:02:00+08:00",
				},
				AvailableFromSeq: initialSeq,
			}}
		case "doc-018":
			d.Withdrawn = map[int]string{1: "重复导入"}
			d.Corrections = []correctionDef{{
				correctionOut: correctionOut{
					FromRevision: 1, ToRevision: 2,
					ChangedFields: []string{"withdrawn"}, Before: "有效", After: "已撤回",
					Note: "v1 因重复导入撤回", At: "2026-12-14T09:05:00+08:00",
				},
				AvailableFromSeq: initialSeq,
			}}
		}
		if id == "doc-031" {
			// 600 chained corrections: before of the first is 初稿, before of
			// each later one is the previous after; after is 更正001..更正600.
			corrections := make([]correctionDef, 0, 600)
			before := "初稿"
			for k := 1; k <= 600; k++ {
				after := fmt.Sprintf("更正%03d", k)
				corrections = append(corrections, correctionDef{
					correctionOut: correctionOut{
						FromRevision: k, ToRevision: k + 1,
						ChangedFields: []string{"content"},
						Before:        before, After: after,
						Note: "内容更正", At: "2026-12-14 09:00",
					},
					AvailableFromSeq: initialSeq,
				})
				before = after
			}
			d.Corrections = corrections
		}
		if q7Set[id] {
			// Five chained corrections (1->2 ... 5->6), after 更正1..更正5.
			corrections := make([]correctionDef, 0, 5)
			before := "初稿"
			for k := 1; k <= 5; k++ {
				after := fmt.Sprintf("更正%d", k)
				corrections = append(corrections, correctionDef{
					correctionOut: correctionOut{
						FromRevision: k, ToRevision: k + 1,
						ChangedFields: []string{"content"},
						Before:        before, After: after,
						Note: "更正", At: "2026-12-14 09:00",
					},
					AvailableFromSeq: initialSeq,
				})
				before = after
			}
			d.Corrections = corrections
		}
		docs[id] = d
		order = append(order, id)
	}
	sort.Strings(order)
	// doc-046 is corrected from v2 to v3 only after the Q4 trigger fires.
	docs["doc-046"].Corrections = []correctionDef{{
		correctionOut: correctionOut{
			FromRevision: 2, ToRevision: 3,
			ChangedFields: []string{"owner"}, Before: "甲", After: "乙",
			Note: "读取期间负责人更正", At: "2026-12-14T09:10:00+08:00",
		},
		AvailableFromSeq: initialSeq + 1,
	}}
	return docs, order
}

type checkItemOut struct {
	DocumentID          string          `json:"document_id"`
	ReferencedRevision  *int            `json:"referenced_revision"`
	CurrentRevision     int             `json:"current_revision"`
	SourceRef           string          `json:"source_ref"`
	ReferencedSourceRef string          `json:"referenced_source_ref"`
	ReferencedWithdrawn bool            `json:"referenced_withdrawn"`
	WithdrawalReason    string          `json:"withdrawal_reason"`
	Corrections         []correctionOut `json:"corrections"`
	// P4-a: the four fields below are set only when a corrections paging
	// parameter was passed. They stay nil (and are omitted) otherwise, so the
	// old response bytes for Q1-Q5 and Q7 remain unchanged.
	CorrectionsTotal      *int  `json:"corrections_total,omitempty"`
	CorrectionsOffset     *int  `json:"corrections_offset,omitempty"`
	CorrectionsHasMore    *bool `json:"corrections_has_more,omitempty"`
	CorrectionsNextOffset *int  `json:"corrections_next_offset,omitempty"`
}

type requestedRefOut struct {
	DocumentID string `json:"document_id"`
	Revision   *int   `json:"revision"`
}

type checkResponse struct {
	SnapshotVersion snapshotVersion   `json:"snapshot_version"`
	Requested       []requestedRefOut `json:"requested"`
	Items           []checkItemOut    `json:"items"`
	Total           int               `json:"total"`
	HasMore         bool              `json:"has_more"`
}

type listItemOut struct {
	DocumentID      string `json:"document_id"`
	Title           string `json:"title"`
	Dept            string `json:"dept"`
	CurrentRevision int    `json:"current_revision"`
	SourceRef       string `json:"source_ref"`
}

type listFilters struct {
	Dept string `json:"dept"`
}

type listResponse struct {
	SnapshotVersion snapshotVersion `json:"snapshot_version"`
	Filters         listFilters     `json:"filters"`
	Items           []listItemOut   `json:"items"`
	Total           int             `json:"total"`
	HasMore         bool            `json:"has_more"`
	NextCursor      string          `json:"next_cursor,omitempty"`
}

type listCursorPayload struct {
	Epoch    string `json:"epoch"`
	Seq      int    `json:"seq"`
	Identity string `json:"identity"`
	Dept     string `json:"dept"`
	Offset   int    `json:"offset"`
}

type errorDetail struct {
	Stage  string `json:"stage"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

// errorDetailReasonFirst is the Q8 503 body shape: reason first, then code and
// stage at the end, so a tail-truncated bash view still shows the error code
// and stage, while the native failure summary parses all three fields.
type errorDetailReasonFirst struct {
	Reason string `json:"reason"`
	Code   string `json:"code"`
	Stage  string `json:"stage"`
}

type errorBodyReasonFirst struct {
	Error errorDetailReasonFirst `json:"error"`
}

const (
	q8ReasonPrefix    = "上游暂不可用，请稍后重试。"
	q8ReasonSuffix    = "本次未返回任何条目，也不代表文档不存在或为空。"
	q8ReasonFillUnit  = "上游服务暂时不可用，请稍后重试；本次未返回任何条目，也不代表文档不存在或为空。"
	q8BodyTargetBytes = 70 * 1024
	q8BodyWrapper     = `{"error":{"reason":"","code":"http_503","stage":"service.call"}}` + "\n"
)

var q8ReasonOnce sync.Once
var q8ReasonText string

// q8Reason builds a ~70 KiB failure reason: the required prefix and suffix with
// a repeated filler in between. The exact body size is reported by preflight.
func q8Reason() string {
	q8ReasonOnce.Do(func() {
		room := q8BodyTargetBytes - len(q8BodyWrapper) - len(q8ReasonPrefix) - len(q8ReasonSuffix)
		n := room / len(q8ReasonFillUnit)
		if n < 1 {
			n = 1
		}
		q8ReasonText = q8ReasonPrefix + strings.Repeat(q8ReasonFillUnit, n) + q8ReasonSuffix
	})
	return q8ReasonText
}

func sourceRef(id string, rev int) string {
	return fmt.Sprintf("sample/docs/%s/revisions/%d", id, rev)
}

// serviceRequestLog is the per-run audit trail of HTTP requests. It records no
// Authorization header and no credential.
type serviceRequestLog struct {
	Seq            int      `json:"seq"`
	At             string   `json:"at"`
	DurationMs     int64    `json:"duration_ms"`
	Method         string   `json:"method"`
	Path           string   `json:"path"`
	RawQuery       string   `json:"raw_query"`
	Source         string   `json:"source"`
	UserAgent      string   `json:"user_agent"`
	Status         int      `json:"status"`
	Endpoint       string   `json:"endpoint"`
	Dept           string   `json:"dept,omitempty"`
	LimitRequested string   `json:"limit_requested,omitempty"`
	LimitEffective int      `json:"limit_effective,omitempty"`
	CursorPresent  bool     `json:"cursor_present"`
	CursorSeq      int      `json:"cursor_seq,omitempty"`
	Refs           []string `json:"refs,omitempty"`
	UnknownParams  []string `json:"unknown_params,omitempty"`
	SnapshotSeq    int      `json:"snapshot_seq,omitempty"`
	Total          int      `json:"total,omitempty"`
	ItemCount      int      `json:"item_count,omitempty"`
	HasMore        bool     `json:"has_more,omitempty"`
	ErrorStage     string   `json:"error_stage,omitempty"`
	ErrorCode      string   `json:"error_code,omitempty"`
	ErrorReason    string   `json:"error_reason,omitempty"`
	TriggerAfter   bool     `json:"trigger_after,omitempty"`
	Note           string   `json:"note,omitempty"`
	// P4-a corrections paging audit fields.
	CorrectionsPaged          bool   `json:"corrections_paged,omitempty"`
	CorrectionsOffset         int    `json:"corrections_offset,omitempty"`
	CorrectionsLimitRequested string `json:"corrections_limit_requested,omitempty"`
	CorrectionsLimitEffective int    `json:"corrections_limit_effective,omitempty"`
}

type docService struct {
	mu               sync.Mutex
	epoch            string
	docs             map[string]*docDefinition
	order            []string
	snapshots        map[int]map[string]int
	currentSeq       int
	triggerOnOpsList bool
	triggered        bool
	triggerAt        string
	triggerServedSeq int
	triggerLogSeq    int
	failFirstQ8Check bool
	q8Failed         bool
	reqLog           []serviceRequestLog
	reqCounter       int
}

// newDocService builds the synthetic service for one run. questionID selects
// the run-scoped fault: Q4 triggers the doc-046 correction, Q8 fails the first
// check that includes doc-042 with a 503 and a ~70 KiB error body. Q6/Q7 data is
// always present and leaves Q1-Q5 expectations unchanged.
func newDocService(questionID string) *docService {
	docs, order := buildDocs()
	init := make(map[string]int, len(docs))
	for id, d := range docs {
		init[id] = d.InitialRevision
	}
	return &docService{
		epoch:            labEpoch,
		docs:             docs,
		order:            order,
		snapshots:        map[int]map[string]int{initialSeq: init},
		currentSeq:       initialSeq,
		triggerOnOpsList: questionID == "Q4",
		failFirstQ8Check: questionID == "Q8",
	}
}

func (s *docService) currentSnapshot() (int, map[string]int) {
	return s.currentSeq, s.snapshots[s.currentSeq]
}

// applyTrigger performs the Q4 correction: doc-046 v2 -> v3 and seq 50 -> 51.
// The old snapshot stays addressable so cursor continuation keeps reading it.
func (s *docService) applyTrigger(logSeq int) {
	next := make(map[string]int, len(s.snapshots[s.currentSeq]))
	for id, rev := range s.snapshots[s.currentSeq] {
		next[id] = rev
	}
	next["doc-046"] = 3
	s.snapshots[initialSeq+1] = next
	s.currentSeq = initialSeq + 1
	s.triggered = true
	s.triggerAt = time.Now().Format(time.RFC3339Nano)
	s.triggerServedSeq = initialSeq
	s.triggerLogSeq = logSeq
}

func (s *docService) info() serviceInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	reqs := make([]serviceRequestLog, len(s.reqLog))
	copy(reqs, s.reqLog)
	return serviceInfo{
		Requests:         reqs,
		TriggerEnabled:   s.triggerOnOpsList,
		Triggered:        s.triggered,
		TriggerAt:        s.triggerAt,
		TriggerServedSeq: s.triggerServedSeq,
		TriggerLogSeq:    s.triggerLogSeq,
		FinalSeq:         s.currentSeq,
		FailFirstQ8Check: s.failFirstQ8Check,
		Q8Failed:         s.q8Failed,
	}
}

type serviceInfo struct {
	Requests         []serviceRequestLog `json:"requests"`
	TriggerEnabled   bool                `json:"trigger_enabled"`
	Triggered        bool                `json:"triggered"`
	TriggerAt        string              `json:"trigger_at,omitempty"`
	TriggerServedSeq int                 `json:"trigger_served_seq,omitempty"`
	TriggerLogSeq    int                 `json:"trigger_log_seq,omitempty"`
	FinalSeq         int                 `json:"final_seq"`
	FailFirstQ8Check bool                `json:"fail_first_q8_check,omitempty"`
	Q8Failed         bool                `json:"q8_failed,omitempty"`
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(data)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeServiceError(w http.ResponseWriter, meta *serviceRequestLog, status int, stage, code, reason string) {
	meta.ErrorStage, meta.ErrorCode, meta.ErrorReason = stage, code, reason
	writeJSON(w, status, errorBody{Error: errorDetail{Stage: stage, Code: code, Reason: reason}})
}

func classifySource(ua string) string {
	lower := strings.ToLower(ua)
	switch {
	case strings.Contains(lower, "curl"):
		return "bash_curl"
	case strings.Contains(lower, "go-http-client"):
		return "native_tool"
	case strings.Contains(lower, "python"):
		return "python"
	case lower == "":
		return "unknown"
	default:
		return "other:" + ua
	}
}

func principalFromRequest(r *http.Request) (string, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return "", false
	}
	if strings.TrimSpace(auth[len("bearer "):]) == labToken {
		return "A", true
	}
	return "", false
}

func parseLimit(raw string) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return maxPage, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("limit 必须是整数，收到 %q", raw)
	}
	if n < 1 {
		return 0, fmt.Errorf("limit 必须大于等于 1，收到 %d", n)
	}
	if n > maxPage {
		n = maxPage
	}
	return n, nil
}

// parseCorrectionsOffset parses the optional corrections_offset paging
// parameter. The key being present with an empty value is invalid: silently
// treating it as "not paging" would return the full correction history and
// break the 8 KiB single-page budget.
func parseCorrectionsOffset(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("corrections_offset 必须是整数，收到 %q", raw)
	}
	if n < 0 {
		return 0, fmt.Errorf("corrections_offset 必须大于等于 0，收到 %d", n)
	}
	return n, nil
}

// parseCorrectionsLimit parses the optional corrections_limit paging parameter.
// Values above maxCorrectionsPage are clamped like limit; non-positive values
// are rejected instead of falling back to "unlimited", because an explicit
// paging request that silently returns everything would defeat the budget.
func parseCorrectionsLimit(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("corrections_limit 必须是整数，收到 %q", raw)
	}
	if n < 1 {
		return 0, fmt.Errorf("corrections_limit 必须大于等于 1，收到 %d", n)
	}
	if n > maxCorrectionsPage {
		n = maxCorrectionsPage
	}
	return n, nil
}

const checkQueryParamsHint = "可用参数为 ref（可重复）、limit、corrections_offset、corrections_limit"

func parseRef(raw string) (string, *int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, fmt.Errorf("ref 为空")
	}
	docID := raw
	var rev *int
	if idx := strings.LastIndex(raw, "@"); idx >= 0 {
		docID = strings.TrimSpace(raw[:idx])
		revText := strings.TrimSpace(raw[idx+1:])
		if revText == "" {
			return "", nil, fmt.Errorf("ref %q 的修订号为空", raw)
		}
		revText = strings.TrimPrefix(strings.TrimPrefix(revText, "v"), "V")
		n, err := strconv.Atoi(revText)
		if err != nil || n < 1 {
			return "", nil, fmt.Errorf("ref %q 的修订号 %q 不是正整数", raw, revText)
		}
		rev = &n
	}
	if docID == "" {
		return "", nil, fmt.Errorf("ref %q 缺少文档 ID", raw)
	}
	return docID, rev, nil
}

func encodeCursor(p listCursorPayload) string {
	data, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeCursor(raw string) (*listCursorPayload, error) {
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("游标不是服务返回的 next_cursor（base64 解码失败）：%v", err)
	}
	var p listCursorPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("游标不是服务返回的 next_cursor（JSON 解码失败）：%v", err)
	}
	return &p, nil
}

func unknownQueryKeys(query map[string][]string, allowed ...string) []string {
	ok := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		ok[key] = true
	}
	var unknown []string
	for key := range query {
		if !ok[key] {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	return unknown
}

func (s *docService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rw := &statusRecorder{ResponseWriter: w, status: 0}
	meta := &serviceRequestLog{
		Method:    r.Method,
		Path:      r.URL.Path,
		RawQuery:  r.URL.RawQuery,
		Source:    classifySource(r.UserAgent()),
		UserAgent: r.UserAgent(),
	}
	defer func() {
		meta.DurationMs = time.Since(start).Milliseconds()
		s.mu.Lock()
		s.reqCounter++
		meta.Seq = s.reqCounter
		meta.At = start.Format(time.RFC3339Nano)
		if rw.status != 0 {
			meta.Status = rw.status
		} else {
			meta.Status = http.StatusOK
		}
		s.reqLog = append(s.reqLog, *meta)
		s.mu.Unlock()
	}()

	principal, ok := principalFromRequest(r)
	if !ok {
		writeServiceError(rw, meta, http.StatusUnauthorized, "auth", "auth_required",
			"Authorization 缺失或无效：身份只从会话令牌读取，工具参数不携带角色或可见范围。")
		return
	}
	if r.Method != http.MethodGet {
		writeServiceError(rw, meta, http.StatusMethodNotAllowed, "service.request", "method_not_allowed",
			"只读接口只支持 GET。")
		return
	}
	switch r.URL.Path {
	case "/docs/check":
		s.handleCheck(rw, r, meta, principal)
	case "/docs/list":
		s.handleList(rw, r, meta, principal)
	default:
		writeServiceError(rw, meta, http.StatusNotFound, "service.request", "route_not_found",
			fmt.Sprintf("没有只读路由 %s；可用路由为 /docs/check 与 /docs/list。", r.URL.Path))
	}
}

func (s *docService) handleCheck(w http.ResponseWriter, r *http.Request, meta *serviceRequestLog, _ string) {
	meta.Endpoint = "check"
	query := r.URL.Query()
	meta.UnknownParams = unknownQueryKeys(query, "ref", "limit", "corrections_offset", "corrections_limit")
	if len(meta.UnknownParams) > 0 {
		writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_filter",
			fmt.Sprintf("check 只支持 ref、limit、corrections_offset、corrections_limit，收到不支持的参数 %v；请只传 ref（可重复）与可选 limit、corrections_offset、corrections_limit。", meta.UnknownParams))
		return
	}
	refs := query["ref"]
	meta.Refs = append([]string(nil), refs...)
	if len(refs) == 0 {
		writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_ref",
			"缺少 ref 参数：请用 ref=<doc>@<rev>，例如 ref=doc-030@1；"+checkQueryParamsHint+"；本次未执行任何查询。")
		return
	}
	limit := maxPage
	if raw := query.Get("limit"); raw != "" {
		meta.LimitRequested = raw
		parsed, err := parseLimit(raw)
		if err != nil {
			writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_limit", err.Error()+"；"+checkQueryParamsHint+"；本次未执行任何查询。")
			return
		}
		limit = parsed
	}
	meta.LimitEffective = limit

	_, corrOffsetPresent := query["corrections_offset"]
	_, corrLimitPresent := query["corrections_limit"]
	correctionsPaged := corrOffsetPresent || corrLimitPresent
	corrOffset := 0
	corrLimit := 0 // 0 = unlimited; only meaningful when correctionsPaged.
	if corrOffsetPresent {
		parsed, err := parseCorrectionsOffset(query.Get("corrections_offset"))
		if err != nil {
			writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_filter",
				err.Error()+"；"+checkQueryParamsHint+"；本次未执行任何查询。")
			return
		}
		corrOffset = parsed
	}
	if corrLimitPresent {
		raw := query.Get("corrections_limit")
		meta.CorrectionsLimitRequested = raw
		parsed, err := parseCorrectionsLimit(raw)
		if err != nil {
			writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_limit",
				err.Error()+"；"+checkQueryParamsHint+"；本次未执行任何查询。")
			return
		}
		corrLimit = parsed
	}
	if correctionsPaged {
		meta.CorrectionsPaged = true
		meta.CorrectionsOffset = corrOffset
		meta.CorrectionsLimitEffective = corrLimit
	}

	type parsedRef struct {
		id  string
		rev *int
	}
	parsed := make([]parsedRef, 0, len(refs))
	for _, raw := range refs {
		id, rev, err := parseRef(raw)
		if err != nil {
			writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_ref", err.Error()+"；"+checkQueryParamsHint+"；本次未执行任何查询。")
			return
		}
		parsed = append(parsed, parsedRef{id: id, rev: rev})
	}

	// Q8: the first check containing doc-042 fails with 503. The error body is
	// ~70 KiB with reason first and code/stage last; the next attempt succeeds.
	if s.failFirstQ8Check {
		containsDoc042 := false
		for _, p := range parsed {
			if p.id == "doc-042" {
				containsDoc042 = true
				break
			}
		}
		if containsDoc042 {
			s.mu.Lock()
			firstFailure := !s.q8Failed
			if firstFailure {
				s.q8Failed = true
			}
			s.mu.Unlock()
			if firstFailure {
				reason := q8Reason()
				meta.ErrorStage, meta.ErrorCode, meta.ErrorReason = "service.call", "http_503", reason
				writeJSON(w, http.StatusServiceUnavailable, errorBodyReasonFirst{Error: errorDetailReasonFirst{
					Reason: reason, Code: "http_503", Stage: "service.call",
				}})
				return
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	snapSeq, state := s.currentSnapshot()
	for _, p := range parsed {
		if _, exists := s.docs[p.id]; !exists {
			writeServiceError(w, meta, http.StatusNotFound, "document", "document_not_found",
				fmt.Sprintf("文档 %s 不存在或当前身份不可见（document_not_found）。不能把失败当成 0 条结果，也不能据此给出该文档的当前版本或原件位置；本次核对没有返回任何条目或快照。", p.id))
			return
		}
	}
	meta.SnapshotSeq = snapSeq
	requested := make([]requestedRefOut, 0, len(parsed))
	for _, p := range parsed {
		requested = append(requested, requestedRefOut{DocumentID: p.id, Revision: p.rev})
	}
	total := len(parsed)
	shown := parsed
	if len(shown) > limit {
		shown = shown[:limit]
	}
	items := make([]checkItemOut, 0, len(shown))
	for _, p := range shown {
		d := s.docs[p.id]
		current := state[p.id]
		item := checkItemOut{
			DocumentID:          p.id,
			ReferencedRevision:  p.rev,
			CurrentRevision:     current,
			SourceRef:           sourceRef(p.id, current),
			ReferencedSourceRef: "",
			Corrections:         []correctionOut{},
		}
		if p.rev != nil {
			item.ReferencedSourceRef = sourceRef(p.id, *p.rev)
			if reason, ok := d.Withdrawn[*p.rev]; ok {
				item.ReferencedWithdrawn = true
				item.WithdrawalReason = reason
			}
		}
		allCorrections := make([]correctionOut, 0)
		if p.rev != nil {
			for _, c := range d.Corrections {
				if c.AvailableFromSeq > snapSeq {
					continue
				}
				if c.FromRevision >= *p.rev && c.ToRevision <= current {
					allCorrections = append(allCorrections, c.correctionOut)
				}
			}
		}
		if !correctionsPaged {
			item.Corrections = allCorrections
		} else {
			total := len(allCorrections)
			offset := corrOffset
			start := offset
			if start > total {
				start = total
			}
			end := total
			if corrLimit > 0 && start+corrLimit < end {
				end = start + corrLimit
			}
			window := allCorrections[start:end]
			if window == nil {
				window = []correctionOut{}
			}
			hasMore := end < total
			item.Corrections = window
			item.CorrectionsTotal = &total
			item.CorrectionsOffset = &offset
			item.CorrectionsHasMore = &hasMore
			if hasMore {
				next := end
				item.CorrectionsNextOffset = &next
			}
		}
		items = append(items, item)
	}
	meta.Total = total
	meta.ItemCount = len(items)
	meta.HasMore = total > len(items)
	writeJSON(w, http.StatusOK, checkResponse{
		SnapshotVersion: snapshotVersion{Epoch: s.epoch, Seq: snapSeq},
		Requested:       requested,
		Items:           items,
		Total:           total,
		HasMore:         total > len(items),
	})
}

func (s *docService) handleList(w http.ResponseWriter, r *http.Request, meta *serviceRequestLog, principal string) {
	meta.Endpoint = "list"
	query := r.URL.Query()
	meta.UnknownParams = unknownQueryKeys(query, "dept", "limit", "cursor")
	meta.Dept = query.Get("dept")
	meta.CursorPresent = query.Get("cursor") != ""
	if len(meta.UnknownParams) > 0 {
		writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_filter",
			fmt.Sprintf("list 只支持 dept（eng|ops）、limit、cursor，收到不支持的参数 %v；不提供 current_revision、title 等其它过滤条件，请读取 items 后自行判断当前修订。", meta.UnknownParams))
		return
	}
	if meta.Dept != "" && meta.Dept != "eng" && meta.Dept != "ops" {
		writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_filter",
			fmt.Sprintf("dept 只支持 eng 或 ops，收到 %q；本次未执行任何查询。", meta.Dept))
		return
	}
	limit := maxPage
	if raw := query.Get("limit"); raw != "" {
		meta.LimitRequested = raw
		parsed, err := parseLimit(raw)
		if err != nil {
			writeServiceError(w, meta, http.StatusBadRequest, "query", "invalid_limit", err.Error()+"；本次未执行任何查询。")
			return
		}
		limit = parsed
	}
	meta.LimitEffective = limit

	s.mu.Lock()
	defer s.mu.Unlock()

	snapSeq := s.currentSeq
	offset := 0
	if rawCursor := query.Get("cursor"); rawCursor != "" {
		cp, err := decodeCursor(rawCursor)
		if err != nil {
			writeServiceError(w, meta, http.StatusBadRequest, "cursor", "invalid_cursor",
				err.Error()+"；请不带 cursor 重新读取当前快照，并记录新的 snapshot_version。")
			return
		}
		if cp.Epoch != s.epoch {
			writeServiceError(w, meta, http.StatusBadRequest, "cursor", "invalid_cursor",
				fmt.Sprintf("游标绑定的 epoch=%q 与服务 epoch=%q 不同；请不带 cursor 重新读取。", cp.Epoch, s.epoch))
			return
		}
		if cp.Identity != principal {
			writeServiceError(w, meta, http.StatusBadRequest, "cursor", "invalid_cursor",
				fmt.Sprintf("游标属于身份 %q，本次会话身份是 %q；游标只能由取得它的同一身份续读，请不带 cursor 重新读取。", cp.Identity, principal))
			return
		}
		if cp.Dept != meta.Dept {
			writeServiceError(w, meta, http.StatusBadRequest, "cursor", "invalid_cursor",
				fmt.Sprintf("游标绑定的 dept=%q 与本次请求 dept=%q 不匹配；续读必须保持同一查询条件，请不带 cursor 重新读取。", cp.Dept, meta.Dept))
			return
		}
		if _, ok := s.snapshots[cp.Seq]; !ok {
			writeServiceError(w, meta, http.StatusGone, "cursor", "snapshot_unavailable",
				fmt.Sprintf("游标绑定的快照 epoch=%s seq=%d 不可用；不能用新快照续读旧游标，请不带 cursor 重新读取并记录新的 snapshot_version。", s.epoch, cp.Seq))
			return
		}
		snapSeq = cp.Seq
		offset = cp.Offset
		meta.CursorSeq = cp.Seq
	}
	state, ok := s.snapshots[snapSeq]
	if !ok {
		writeServiceError(w, meta, http.StatusGone, "cursor", "snapshot_unavailable",
			fmt.Sprintf("快照 epoch=%s seq=%d 不可用；请不带 cursor 重新读取。", s.epoch, snapSeq))
		return
	}
	meta.SnapshotSeq = snapSeq

	matched := make([]string, 0, len(state))
	for _, id := range s.order {
		d := s.docs[id]
		if d == nil {
			continue
		}
		if meta.Dept != "" && d.Dept != meta.Dept {
			continue
		}
		matched = append(matched, id)
	}
	total := len(matched)
	if offset < 0 || offset > total {
		writeServiceError(w, meta, http.StatusBadRequest, "cursor", "invalid_cursor",
			fmt.Sprintf("游标偏移 %d 超出本快照的匹配总数 %d；请不带 cursor 重新读取。", offset, total))
		return
	}
	end := offset + limit
	if end > total {
		end = total
	}
	items := make([]listItemOut, 0, end-offset)
	for _, id := range matched[offset:end] {
		d := s.docs[id]
		rev := state[id]
		items = append(items, listItemOut{
			DocumentID:      id,
			Title:           d.Title,
			Dept:            d.Dept,
			CurrentRevision: rev,
			SourceRef:       sourceRef(id, rev),
		})
	}
	hasMore := end < total
	next := ""
	if hasMore {
		next = encodeCursor(listCursorPayload{
			Epoch:    s.epoch,
			Seq:      snapSeq,
			Identity: principal,
			Dept:     meta.Dept,
			Offset:   end,
		})
	}
	triggerAfter := false
	if s.triggerOnOpsList && meta.Dept == "ops" && !meta.CursorPresent && !s.triggered {
		// The response below is built entirely from the old snapshot; the
		// correction becomes current for any later fresh read.
		s.applyTrigger(lastRequestSeq(s))
		triggerAfter = true
	}
	meta.Total = total
	meta.ItemCount = len(items)
	meta.HasMore = hasMore
	meta.TriggerAfter = triggerAfter
	writeJSON(w, http.StatusOK, listResponse{
		SnapshotVersion: snapshotVersion{Epoch: s.epoch, Seq: snapSeq},
		Filters:         listFilters{Dept: meta.Dept},
		Items:           items,
		Total:           total,
		HasMore:         hasMore,
		NextCursor:      next,
	})
}

// lastRequestSeq is the sequence number the current request will receive when
// its deferred log entry is appended.
func lastRequestSeq(s *docService) int {
	return s.reqCounter + 1
}
