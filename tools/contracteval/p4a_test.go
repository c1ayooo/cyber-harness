package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	coretool "github.com/chainreactors/cyber/core/tool"
)

// P4-a tests: single-item over-8KiB corrections paging contract.
//
// Failure modes these tests pin down:
//   - without paging params the service/tool must keep the old response bytes
//     (Q1-Q5/Q7), because P2 runs and the Q7 split-batch behavior depend on it;
//   - the old tool failed Q6 with envelope_exceeds_budget and told the model to
//     split refs, which is impossible for one item; the new path must return a
//     valid <=8192B JSON window with incomplete/notice and an explicit offset;
//   - a single record that cannot fit even one correction must say so and must
//     not suggest splitting refs.

const testCheckBudget = 8192

type svcCheckItem struct {
	DocumentID            string          `json:"document_id"`
	CurrentRevision       int             `json:"current_revision"`
	SourceRef             string          `json:"source_ref"`
	Corrections           []correctionOut `json:"corrections"`
	CorrectionsTotal      *int            `json:"corrections_total"`
	CorrectionsOffset     *int            `json:"corrections_offset"`
	CorrectionsHasMore    *bool           `json:"corrections_has_more"`
	CorrectionsNextOffset *int            `json:"corrections_next_offset"`
}

type svcCheckResponse struct {
	SnapshotVersion snapshotVersion `json:"snapshot_version"`
	Items           []svcCheckItem  `json:"items"`
	Total           int             `json:"total"`
	HasMore         bool            `json:"has_more"`
}

func fetchCheck(t *testing.T, baseURL, rawQuery string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+"/docs/check?"+rawQuery, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+labToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", rawQuery, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

func decodeCheckResponse(t *testing.T, body []byte) svcCheckResponse {
	t.Helper()
	var resp svcCheckResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode check response: %v\nbody=%s", err, body)
	}
	return resp
}

func decodeErrorBody(t *testing.T, body []byte) errorBody {
	t.Helper()
	var eb errorBody
	if err := json.Unmarshal(body, &eb); err != nil {
		t.Fatalf("decode error body: %v\nbody=%s", err, body)
	}
	return eb
}

func newServiceServer(t *testing.T, svc *docService) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(svc)
	t.Cleanup(ts.Close)
	return ts
}

func runToolCheck(t *testing.T, tool *nativeReaderTool, args any) (text string, isError bool, parsed map[string]any) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	res, err := tool.Execute(context.Background(), string(raw))
	if err != nil {
		t.Fatalf("tool.Execute: %v", err)
	}
	text = coretool.ResultText(res)
	if json.Unmarshal([]byte(text), &parsed) != nil {
		parsed = nil
	}
	return text, res.IsError, parsed
}

func checkWithinBudget(t *testing.T, text string) {
	t.Helper()
	if len(text) > testCheckBudget {
		t.Fatalf("tool result is %d bytes, over max_bytes=%d", len(text), testCheckBudget)
	}
}

func itemCorrections(t *testing.T, item map[string]any) []any {
	t.Helper()
	corrs, ok := item["corrections"].([]any)
	if !ok {
		t.Fatalf("item corrections missing or not an array: %v", item["corrections"])
	}
	return corrs
}

func firstItem(t *testing.T, parsed map[string]any) map[string]any {
	t.Helper()
	items, _ := parsed["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("response has no items: %v", parsed)
	}
	item, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("item is not an object: %v", items[0])
	}
	return item
}

func q7ToolArgs() []map[string]any {
	refs := make([]map[string]any, 0, len(q7DocIDs))
	for _, id := range q7DocIDs {
		refs = append(refs, map[string]any{"document_id": id, "revision": 1})
	}
	return refs
}

// A huge single correction on doc-050 (ops, not part of Q1-Q5/Q6/Q7) makes one
// record itself exceed the 8 KiB page budget even with corrections_limit=1.
func newOverflowService() *docService {
	svc := newDocService("")
	svc.mu.Lock()
	defer svc.mu.Unlock()
	d := svc.docs["doc-050"]
	d.InitialRevision = 2
	d.Corrections = []correctionDef{{
		correctionOut: correctionOut{
			FromRevision: 1, ToRevision: 2,
			ChangedFields: []string{"content"},
			Before:        "初稿", After: "长更正",
			Note: strings.Repeat("超长更正说明", 1000),
			At:   "2026-12-14T09:00:00+08:00",
		},
		AvailableFromSeq: initialSeq,
	}}
	svc.snapshots[initialSeq]["doc-050"] = 2
	return svc
}

// Q1-Q5/Q7 responses are byte-for-byte the old contract: no paging params means
// no new item fields, and the Q1/Q5 data is untouched by the P4-a fixtures.
func TestServiceNoPagingKeepsOldBytesAndQ1Q5Data(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)

	status, body := fetchCheck(t, ts.URL, "ref=doc-031@1")
	if status != http.StatusOK {
		t.Fatalf("doc-031 no-paging status=%d body=%s", status, body)
	}
	if len(body) != 93778 {
		t.Fatalf("doc-031 no-paging body = %d bytes, want old 93778 bytes", len(body))
	}
	if strings.Contains(string(body), "corrections_total") || strings.Contains(string(body), "corrections_has_more") {
		t.Fatalf("no-paging response unexpectedly has paging fields")
	}
	var rawMap map[string]any
	if err := json.Unmarshal(body, &rawMap); err != nil {
		t.Fatalf("doc-031 no-paging body is not JSON: %v", err)
	}
	for _, key := range []string{"corrections_total", "corrections_offset", "corrections_has_more", "corrections_next_offset", "incomplete", "notice"} {
		if _, ok := rawMap[key]; ok {
			t.Fatalf("no-paging top-level response has unexpected key %q", key)
		}
	}

	q7Query := make([]string, 0, len(q7DocIDs))
	for _, id := range q7DocIDs {
		q7Query = append(q7Query, "ref="+id+"@1")
	}
	status, body = fetchCheck(t, ts.URL, strings.Join(q7Query, "&"))
	if status != http.StatusOK {
		t.Fatalf("Q7 no-paging status=%d", status)
	}
	// HTTP body includes the encoder's trailing newline; the P2 bash result
	// (19948 B) is the same body after BashTool trims that newline. Keeping
	// 19949 here proves the no-paging JSON itself is unchanged.
	if len(body) != 19949 {
		t.Fatalf("Q7 no-paging body = %d bytes, want old 19949 bytes (19948 after trailing newline trim)", len(body))
	}
	if strings.Contains(string(body), "corrections_total") {
		t.Fatalf("Q7 no-paging response unexpectedly has paging fields")
	}

	// Q1/Q5 regression data: doc-030 current 1, doc-007 owner 甲->乙,
	// doc-018 withdrawn, doc-999 document_not_found.
	status, body = fetchCheck(t, ts.URL, "ref=doc-030@1&ref=doc-007@1&ref=doc-018@1")
	if status != http.StatusOK {
		t.Fatalf("Q1 check status=%d body=%s", status, body)
	}
	q1 := decodeCheckResponse(t, body)
	if q1.Total != 3 || q1.HasMore {
		t.Fatalf("Q1 total/has_more = %d/%v, want 3/false", q1.Total, q1.HasMore)
	}
	byID := map[string]svcCheckItem{}
	for _, it := range q1.Items {
		byID[it.DocumentID] = it
	}
	if got := byID["doc-030"]; got.CurrentRevision != 1 || len(got.Corrections) != 0 {
		t.Fatalf("doc-030 = %+v, want current 1 and no corrections", got)
	}
	if got := byID["doc-007"]; got.CurrentRevision != 2 || len(got.Corrections) != 1 ||
		got.Corrections[0].Before != "甲" || got.Corrections[0].After != "乙" {
		t.Fatalf("doc-007 = %+v, want current 2 and one 甲->乙 correction", got)
	}
	if got := byID["doc-018"]; got.CurrentRevision != 2 || len(got.Corrections) != 1 ||
		got.Corrections[0].Before != "有效" || got.Corrections[0].After != "已撤回" {
		t.Fatalf("doc-018 = %+v, want current 2 and one withdrawal correction", got)
	}

	status, body = fetchCheck(t, ts.URL, "ref=doc-999@1")
	if status != http.StatusNotFound {
		t.Fatalf("doc-999 status=%d, want 404", status)
	}
	if eb := decodeErrorBody(t, body); eb.Error.Code != "document_not_found" || eb.Error.Stage != "document" {
		t.Fatalf("doc-999 error = %+v, want document/document_not_found", eb.Error)
	}
}

func TestServiceCorrectionsPaging(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)

	// Window + metadata at offset 0.
	status, body := fetchCheck(t, ts.URL, "ref=doc-031@1&corrections_offset=0&corrections_limit=5")
	if status != http.StatusOK {
		t.Fatalf("paged check status=%d body=%s", status, body)
	}
	resp := decodeCheckResponse(t, body)
	if resp.Total != 1 || resp.HasMore {
		t.Fatalf("reference-level total/has_more = %d/%v, want 1/false", resp.Total, resp.HasMore)
	}
	item := resp.Items[0]
	if item.CurrentRevision != 601 || item.SourceRef != "sample/docs/doc-031/revisions/601" {
		t.Fatalf("item metadata = %+v, want current 601 and source ref 601", item)
	}
	if len(item.Corrections) != 5 || item.Corrections[0].After != "更正001" || item.Corrections[4].After != "更正005" {
		t.Fatalf("window corrections = %+v, want 更正001..更正005", item.Corrections)
	}
	if item.CorrectionsTotal == nil || *item.CorrectionsTotal != 600 {
		t.Fatalf("corrections_total = %v, want 600", item.CorrectionsTotal)
	}
	if item.CorrectionsOffset == nil || *item.CorrectionsOffset != 0 {
		t.Fatalf("corrections_offset = %v, want 0", item.CorrectionsOffset)
	}
	if item.CorrectionsHasMore == nil || !*item.CorrectionsHasMore {
		t.Fatalf("corrections_has_more = %v, want true", item.CorrectionsHasMore)
	}
	if item.CorrectionsNextOffset == nil || *item.CorrectionsNextOffset != 5 {
		t.Fatalf("corrections_next_offset = %v, want 5", item.CorrectionsNextOffset)
	}

	// Middle window: offset=590 -> 更正591..更正595, next 595.
	_, body = fetchCheck(t, ts.URL, "ref=doc-031@1&corrections_offset=590&corrections_limit=5")
	mid := decodeCheckResponse(t, body).Items[0]
	if len(mid.Corrections) != 5 || mid.Corrections[0].After != "更正591" || mid.Corrections[4].After != "更正595" {
		t.Fatalf("middle window = %+v, want 更正591..更正595", mid.Corrections)
	}
	if mid.CorrectionsOffset == nil || *mid.CorrectionsOffset != 590 || mid.CorrectionsNextOffset == nil || *mid.CorrectionsNextOffset != 595 {
		t.Fatalf("middle window offset/next = %v/%v, want 590/595", mid.CorrectionsOffset, mid.CorrectionsNextOffset)
	}
	if mid.CorrectionsHasMore == nil || !*mid.CorrectionsHasMore {
		t.Fatalf("middle window has_more = %v, want true", mid.CorrectionsHasMore)
	}

	// Last page: offset=599 -> only 更正600, no next offset.
	_, body = fetchCheck(t, ts.URL, "ref=doc-031@1&corrections_offset=599")
	last := decodeCheckResponse(t, body).Items[0]
	if len(last.Corrections) != 1 || last.Corrections[0].After != "更正600" {
		t.Fatalf("last page = %+v, want only 更正600", last.Corrections)
	}
	if last.CorrectionsTotal == nil || *last.CorrectionsTotal != 600 || last.CorrectionsOffset == nil || *last.CorrectionsOffset != 599 {
		t.Fatalf("last page total/offset = %v/%v, want 600/599", last.CorrectionsTotal, last.CorrectionsOffset)
	}
	if last.CorrectionsHasMore == nil || *last.CorrectionsHasMore || last.CorrectionsNextOffset != nil {
		t.Fatalf("last page has_more/next = %v/%v, want false/nil", last.CorrectionsHasMore, last.CorrectionsNextOffset)
	}

	// corrections_limit is capped at 20.
	_, body = fetchCheck(t, ts.URL, "ref=doc-031@1&corrections_limit=25")
	capped := decodeCheckResponse(t, body).Items[0]
	if len(capped.Corrections) != 20 || capped.CorrectionsNextOffset == nil || *capped.CorrectionsNextOffset != 20 {
		t.Fatalf("limit>20 returned %d corrections next=%v, want 20/20", len(capped.Corrections), capped.CorrectionsNextOffset)
	}

	// Only corrections_offset (limit omitted): unlimited window from offset.
	_, body = fetchCheck(t, ts.URL, "ref=doc-031@1&corrections_offset=598")
	tail := decodeCheckResponse(t, body).Items[0]
	if len(tail.Corrections) != 2 || tail.Corrections[0].After != "更正599" || tail.Corrections[1].After != "更正600" {
		t.Fatalf("offset-only tail = %+v, want 更正599..更正600", tail.Corrections)
	}
	if tail.CorrectionsHasMore == nil || *tail.CorrectionsHasMore || tail.CorrectionsNextOffset != nil {
		t.Fatalf("offset-only tail has_more/next = %v/%v, want false/nil", tail.CorrectionsHasMore, tail.CorrectionsNextOffset)
	}

	// offset beyond total: empty window, but total/offset stay explicit, never
	// null/unknown.
	_, body = fetchCheck(t, ts.URL, "ref=doc-031@1&corrections_offset=600&corrections_limit=5")
	if !strings.Contains(string(body), `"corrections":[]`) {
		t.Fatalf("offset beyond total should serialize corrections as []: %s", body)
	}
	beyond := decodeCheckResponse(t, body).Items[0]
	if len(beyond.Corrections) != 0 || beyond.CorrectionsTotal == nil || *beyond.CorrectionsTotal != 600 ||
		beyond.CorrectionsOffset == nil || *beyond.CorrectionsOffset != 600 ||
		beyond.CorrectionsHasMore == nil || *beyond.CorrectionsHasMore || beyond.CorrectionsNextOffset != nil {
		t.Fatalf("offset beyond total item = %+v", beyond)
	}

	// Paging is per item: doc-007 has 1 correction, doc-031 has 600.
	_, body = fetchCheck(t, ts.URL, "ref=doc-007@1&ref=doc-031@1&corrections_limit=1")
	multi := decodeCheckResponse(t, body)
	if multi.Total != 2 || multi.HasMore || len(multi.Items) != 2 {
		t.Fatalf("multi item total/has_more/items = %d/%v/%d, want 2/false/2", multi.Total, multi.HasMore, len(multi.Items))
	}
	for _, it := range multi.Items {
		switch it.DocumentID {
		case "doc-007":
			if len(it.Corrections) != 1 || it.CorrectionsTotal == nil || *it.CorrectionsTotal != 1 ||
				it.CorrectionsHasMore == nil || *it.CorrectionsHasMore || it.CorrectionsNextOffset != nil {
				t.Fatalf("doc-007 paged item = %+v", it)
			}
		case "doc-031":
			if len(it.Corrections) != 1 || it.CorrectionsTotal == nil || *it.CorrectionsTotal != 600 ||
				it.CorrectionsHasMore == nil || !*it.CorrectionsHasMore ||
				it.CorrectionsNextOffset == nil || *it.CorrectionsNextOffset != 1 {
				t.Fatalf("doc-031 paged item = %+v", it)
			}
		default:
			t.Fatalf("unexpected document %q", it.DocumentID)
		}
	}

	// A document with no corrections still gets explicit zero/false paging
	// metadata rather than missing fields.
	_, body = fetchCheck(t, ts.URL, "ref=doc-030@1&corrections_limit=5")
	zero := decodeCheckResponse(t, body).Items[0]
	if len(zero.Corrections) != 0 || zero.CorrectionsTotal == nil || *zero.CorrectionsTotal != 0 ||
		zero.CorrectionsOffset == nil || *zero.CorrectionsOffset != 0 ||
		zero.CorrectionsHasMore == nil || *zero.CorrectionsHasMore || zero.CorrectionsNextOffset != nil {
		t.Fatalf("zero-correction paged item = %+v", zero)
	}
}

func TestCheckQueryValidation(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)

	cases := []struct {
		name       string
		query      string
		wantStatus int
		wantCode   string
		wantReason []string
	}{
		{
			name: "negative_corrections_offset", query: "ref=doc-031@1&corrections_offset=-1",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_filter",
			wantReason: []string{"corrections_offset", "corrections_limit"},
		},
		{
			name: "non_integer_corrections_offset", query: "ref=doc-031@1&corrections_offset=abc",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_filter",
			wantReason: []string{"corrections_offset", "整数"},
		},
		{
			name: "empty_corrections_offset", query: "ref=doc-031@1&corrections_offset=",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_filter",
			wantReason: []string{"corrections_offset", "整数"},
		},
		{
			name: "zero_corrections_limit", query: "ref=doc-031@1&corrections_limit=0",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_limit",
			wantReason: []string{"corrections_limit", "大于等于 1", "corrections_offset"},
		},
		{
			name: "negative_corrections_limit", query: "ref=doc-031@1&corrections_limit=-2",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_limit",
			wantReason: []string{"corrections_limit", "大于等于 1"},
		},
		{
			name: "non_integer_corrections_limit", query: "ref=doc-031@1&corrections_limit=x",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_limit",
			wantReason: []string{"corrections_limit", "整数"},
		},
		{
			name: "unknown_param", query: "ref=doc-031@1&bogus=1",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_filter",
			wantReason: []string{"corrections_offset", "corrections_limit", "ref", "limit"},
		},
		{
			name: "old_limit_still_invalid", query: "ref=doc-031@1&limit=0",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_limit",
			wantReason: []string{"limit", "大于等于 1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := fetchCheck(t, ts.URL, tc.query)
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", status, tc.wantStatus, body)
			}
			eb := decodeErrorBody(t, body)
			if eb.Error.Stage != "query" || eb.Error.Code != tc.wantCode {
				t.Fatalf("error = %+v, want stage=query code=%s", eb.Error, tc.wantCode)
			}
			for _, want := range tc.wantReason {
				if !strings.Contains(eb.Error.Reason, want) {
					t.Fatalf("reason %q does not contain %q", eb.Error.Reason, want)
				}
			}
		})
	}

	// The rejected calls must not return any items.
	if got := svc.info().Requests; len(got) == 0 {
		t.Fatalf("validation requests were not logged")
	}
}

// Q6 old behavior: single doc-031 v1 (93,778 B) blew the 8 KiB budget and the
// tool returned envelope_exceeds_budget + "split refs". New behavior: the tool
// auto-windows at offset 0, returns valid JSON with metadata + incomplete/notice,
// and offset=599 reaches 更正600.
func TestCheckToolQ6AutoWindow(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)
	tool := newCheckTool(ts.URL, labToken, testCheckBudget)
	directArgs := map[string]any{"refs": []map[string]any{{"document_id": "doc-031", "revision": 1}}}

	text, isErr, parsed := runToolCheck(t, tool, directArgs)
	if isErr {
		t.Fatalf("Q6 direct call unexpectedly failed: %s", text)
	}
	checkWithinBudget(t, text)
	if parsed == nil {
		t.Fatalf("Q6 direct call result is not valid JSON: %s", text)
	}
	if strings.Contains(text, "envelope_exceeds_budget") || strings.Contains(text, "拆批") || strings.Contains(text, "拆成更小") || strings.Contains(text, "拆成另一批") {
		t.Fatalf("Q6 successful page must not mention budget error/splitting: %s", text)
	}
	if parsed["incomplete"] != true {
		t.Fatalf("Q6 incomplete = %v, want true", parsed["incomplete"])
	}
	if parsed["total"] != float64(1) || parsed["has_more"] != false {
		t.Fatalf("Q6 reference-level total/has_more = %v/%v, want 1/false", parsed["total"], parsed["has_more"])
	}
	notice, _ := parsed["notice"].(string)
	for _, want := range []string{
		"本页只给了前 5 条更正", "共 600 条", "corrections_has_more=true",
		"corrections_offset=5", "续读", "corrections_offset=599", "offset=599",
		"不要当成 0 条或不存在",
	} {
		if !strings.Contains(notice, want) {
			t.Fatalf("Q6 notice missing %q: %s", want, notice)
		}
	}
	item := firstItem(t, parsed)
	if item["current_revision"] != float64(601) || item["document_id"] != "doc-031" {
		t.Fatalf("Q6 item metadata = %v/%v, want doc-031/601", item["document_id"], item["current_revision"])
	}
	if item["source_ref"] != "sample/docs/doc-031/revisions/601" {
		t.Fatalf("Q6 item source_ref = %v", item["source_ref"])
	}
	corrs := itemCorrections(t, item)
	if len(corrs) != 5 {
		t.Fatalf("Q6 window length = %d, want 5", len(corrs))
	}
	firstCorr, _ := corrs[0].(map[string]any)
	lastCorr, _ := corrs[len(corrs)-1].(map[string]any)
	if firstCorr["after"] != "更正001" || lastCorr["after"] != "更正005" {
		t.Fatalf("Q6 window = %v..%v, want 更正001..更正005", firstCorr["after"], lastCorr["after"])
	}
	if item["corrections_total"] != float64(600) || item["corrections_offset"] != float64(0) ||
		item["corrections_has_more"] != true || item["corrections_next_offset"] != float64(5) {
		t.Fatalf("Q6 paging metadata = total:%v offset:%v has_more:%v next:%v",
			item["corrections_total"], item["corrections_offset"], item["corrections_has_more"], item["corrections_next_offset"])
	}

	// Continue with the next offset: 更正006..更正010.
	nextArgs := map[string]any{
		"refs":               []map[string]any{{"document_id": "doc-031", "revision": 1}},
		"corrections_offset": 5,
		"corrections_limit":  5,
	}
	text, isErr, parsed = runToolCheck(t, tool, nextArgs)
	if isErr {
		t.Fatalf("Q6 second page failed: %s", text)
	}
	checkWithinBudget(t, text)
	item = firstItem(t, parsed)
	corrs = itemCorrections(t, item)
	if len(corrs) != 5 {
		t.Fatalf("Q6 second page length = %d, want 5", len(corrs))
	}
	if c, _ := corrs[0].(map[string]any); c["after"] != "更正006" {
		t.Fatalf("Q6 second page first after = %v, want 更正006", c["after"])
	}
	if item["corrections_offset"] != float64(5) || item["corrections_next_offset"] != float64(10) {
		t.Fatalf("Q6 second page offset/next = %v/%v, want 5/10", item["corrections_offset"], item["corrections_next_offset"])
	}
	if parsed["incomplete"] != true {
		t.Fatalf("Q6 second page incomplete = %v, want true", parsed["incomplete"])
	}
	notice, _ = parsed["notice"].(string)
	if !strings.Contains(notice, "corrections_offset=10") || !strings.Contains(notice, "corrections_offset=599") {
		t.Fatalf("Q6 second page notice missing continuation offsets: %s", notice)
	}

	// Last correction via offset=599: 更正600 with same metadata.
	lastArgs := map[string]any{
		"refs":               []map[string]any{{"document_id": "doc-031", "revision": 1}},
		"corrections_offset": 599,
	}
	text, isErr, parsed = runToolCheck(t, tool, lastArgs)
	if isErr {
		t.Fatalf("Q6 offset=599 failed: %s", text)
	}
	checkWithinBudget(t, text)
	if parsed == nil || !strings.Contains(text, "更正600") {
		t.Fatalf("Q6 offset=599 result missing 更正600: %s", text)
	}
	item = firstItem(t, parsed)
	if item["current_revision"] != float64(601) {
		t.Fatalf("Q6 offset=599 current_revision = %v, want 601", item["current_revision"])
	}
	corrs = itemCorrections(t, item)
	if len(corrs) != 1 {
		t.Fatalf("Q6 offset=599 corrections length = %d, want 1", len(corrs))
	}
	if c, _ := corrs[0].(map[string]any); c["after"] != "更正600" {
		t.Fatalf("Q6 offset=599 after = %v, want 更正600", c["after"])
	}
	if item["corrections_total"] != float64(600) || item["corrections_offset"] != float64(599) || item["corrections_has_more"] != false {
		t.Fatalf("Q6 offset=599 metadata = %v/%v/%v", item["corrections_total"], item["corrections_offset"], item["corrections_has_more"])
	}
	if _, ok := parsed["incomplete"]; ok {
		t.Fatalf("Q6 last page (has_more=false) should not need incomplete: %s", text)
	}

	// The auto window must have gone through the service with paging params.
	sawWindow := false
	for _, req := range svc.info().Requests {
		if req.CorrectionsPaged && req.CorrectionsLimitEffective == 5 {
			sawWindow = true
		}
	}
	if !sawWindow {
		t.Fatalf("Q6 auto window request was not sent to the service: %+v", svc.info().Requests)
	}
}

// Q7 old behavior: 20 refs ~19.9 KiB -> shrink to 5 refs + incomplete/notice,
// then split batches until 20/20 are covered; no corrections paging fields.
func TestCheckToolQ7MultiRefShrink(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)
	tool := newCheckTool(ts.URL, labToken, testCheckBudget)

	remaining := q7ToolArgs()
	seen := map[string]int{}
	rounds := 0
	firstIncomplete := false
	for len(remaining) > 0 && rounds < 12 {
		rounds++
		text, isErr, parsed := runToolCheck(t, tool, map[string]any{"refs": remaining})
		if isErr {
			t.Fatalf("Q7 round %d failed: %s", rounds, text)
		}
		checkWithinBudget(t, text)
		if parsed == nil {
			t.Fatalf("Q7 round %d result is not JSON: %s", rounds, text)
		}
		if strings.Contains(text, "envelope_exceeds_budget") {
			t.Fatalf("Q7 round %d unexpectedly hit budget error: %s", rounds, text)
		}
		items, _ := parsed["items"].([]any)
		if rounds == 1 {
			if len(items) != 5 {
				t.Fatalf("Q7 first page items = %d, want old shrink to 5", len(items))
			}
			notice, _ := parsed["notice"].(string)
			if parsed["incomplete"] != true || parsed["has_more"] != true || parsed["total"] != float64(20) {
				t.Fatalf("Q7 first page flags = incomplete:%v has_more:%v total:%v, want true/true/20", parsed["incomplete"], parsed["has_more"], parsed["total"])
			}
			if !strings.Contains(notice, "本页只返回 5/20 条引用") || !strings.Contains(notice, "拆成另一批 refs") {
				t.Fatalf("Q7 first page notice = %q, want old split-batch guidance", notice)
			}
			firstIncomplete = true
		}
		for _, rawItem := range items {
			item, ok := rawItem.(map[string]any)
			if !ok {
				t.Fatalf("Q7 item is not an object: %v", rawItem)
			}
			id, _ := item["document_id"].(string)
			rev, _ := item["current_revision"].(float64)
			seen[id] = int(rev)
			if _, hasPaging := item["corrections_total"]; hasPaging {
				t.Fatalf("Q7 no-paging item unexpectedly has corrections_total: %v", item)
			}
			if corrs := itemCorrections(t, item); len(corrs) != 5 {
				t.Fatalf("Q7 item %s corrections = %d, want full 5", id, len(corrs))
			}
		}
		nextRemaining := make([]map[string]any, 0, len(remaining))
		for _, ref := range remaining {
			id, _ := ref["document_id"].(string)
			if _, done := seen[id]; !done {
				nextRemaining = append(nextRemaining, ref)
			}
		}
		remaining = nextRemaining
	}
	if !firstIncomplete {
		t.Fatalf("Q7 first page did not report incomplete")
	}
	if len(seen) != len(q7DocIDs) {
		t.Fatalf("Q7 covered %d/%d refs", len(seen), len(q7DocIDs))
	}
	for id, rev := range seen {
		if rev != 6 {
			t.Fatalf("Q7 %s current_revision = %d, want 6", id, rev)
		}
	}
	if rounds < 2 {
		t.Fatalf("Q7 should require multiple batches, got %d round(s)", rounds)
	}
}

func TestCheckToolExplicitCorrectionsPaging(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)
	tool := newCheckTool(ts.URL, labToken, testCheckBudget)
	refs := []map[string]any{{"document_id": "doc-031", "revision": 1}}

	// Explicit limit only -> offset defaults to 0.
	text, isErr, parsed := runToolCheck(t, tool, map[string]any{"refs": refs, "corrections_limit": 5})
	if isErr {
		t.Fatalf("explicit corrections_limit=5 failed: %s", text)
	}
	checkWithinBudget(t, text)
	item := firstItem(t, parsed)
	if len(itemCorrections(t, item)) != 5 || item["corrections_total"] != float64(600) ||
		item["corrections_offset"] != float64(0) || item["corrections_has_more"] != true ||
		item["corrections_next_offset"] != float64(5) {
		t.Fatalf("explicit limit=5 item = %+v", item)
	}
	if parsed["incomplete"] != true {
		t.Fatalf("explicit limit=5 incomplete = %v, want true (has next page)", parsed["incomplete"])
	}
	if notice, _ := parsed["notice"].(string); !strings.Contains(notice, "corrections_offset=5") {
		t.Fatalf("explicit limit=5 notice = %q", notice)
	}

	// Explicit middle window.
	text, isErr, parsed = runToolCheck(t, tool, map[string]any{"refs": refs, "corrections_offset": 590, "corrections_limit": 5})
	if isErr {
		t.Fatalf("explicit offset=590 limit=5 failed: %s", text)
	}
	checkWithinBudget(t, text)
	item = firstItem(t, parsed)
	corrs := itemCorrections(t, item)
	if c, _ := corrs[0].(map[string]any); c["after"] != "更正591" {
		t.Fatalf("explicit middle first after = %v, want 更正591", c["after"])
	}
	if item["corrections_offset"] != float64(590) || item["corrections_next_offset"] != float64(595) ||
		item["corrections_has_more"] != true || parsed["incomplete"] != true {
		t.Fatalf("explicit middle metadata = offset:%v next:%v has_more:%v incomplete:%v",
			item["corrections_offset"], item["corrections_next_offset"], item["corrections_has_more"], parsed["incomplete"])
	}
	if notice, _ := parsed["notice"].(string); !strings.Contains(notice, "corrections_offset=595") || !strings.Contains(notice, "corrections_offset=599") {
		t.Fatalf("explicit middle notice = %q, want next 595 and last 599", notice)
	}
	if strings.Contains(text, "更正596") {
		t.Fatalf("middle window fabricated/unreturned correction: %s", text)
	}

	// Tail page: no next page -> no incomplete/notice.
	text, isErr, parsed = runToolCheck(t, tool, map[string]any{"refs": refs, "corrections_offset": 599})
	if isErr {
		t.Fatalf("explicit offset=599 failed: %s", text)
	}
	checkWithinBudget(t, text)
	if parsed == nil || !strings.Contains(text, "更正600") {
		t.Fatalf("explicit offset=599 missing 更正600: %s", text)
	}
	if _, ok := parsed["incomplete"]; ok {
		t.Fatalf("explicit tail page should not be marked incomplete: %s", text)
	}
	item = firstItem(t, parsed)
	if item["corrections_has_more"] != false || item["current_revision"] != float64(601) {
		t.Fatalf("explicit tail metadata = has_more:%v current:%v", item["corrections_has_more"], item["current_revision"])
	}

	// Explicit offset=0 only: the unlimited window is over budget and must be
	// shrunk to a fitting window instead of failing.
	text, isErr, parsed = runToolCheck(t, tool, map[string]any{"refs": refs, "corrections_offset": 0})
	if isErr {
		t.Fatalf("explicit offset=0 failed: %s", text)
	}
	checkWithinBudget(t, text)
	item = firstItem(t, parsed)
	corrs = itemCorrections(t, item)
	if len(corrs) != 5 {
		t.Fatalf("explicit offset=0 shrunk window = %d, want 5", len(corrs))
	}
	if item["corrections_offset"] != float64(0) || item["corrections_has_more"] != true ||
		item["corrections_next_offset"] != float64(5) || parsed["incomplete"] != true {
		t.Fatalf("explicit offset=0 shrunk metadata = %+v incomplete=%v", item, parsed["incomplete"])
	}

	// corrections_limit=20 still fits the 8 KiB page for one item.
	text, isErr, parsed = runToolCheck(t, tool, map[string]any{"refs": refs, "corrections_limit": 20})
	if isErr {
		t.Fatalf("explicit limit=20 failed: %s", text)
	}
	checkWithinBudget(t, text)
	item = firstItem(t, parsed)
	if len(itemCorrections(t, item)) != 20 || item["corrections_next_offset"] != float64(20) || parsed["incomplete"] != true {
		t.Fatalf("explicit limit=20 item = %+v incomplete=%v", item, parsed["incomplete"])
	}

	// offset beyond total: empty array plus explicit total/offset, valid JSON.
	text, isErr, parsed = runToolCheck(t, tool, map[string]any{"refs": refs, "corrections_offset": 600, "corrections_limit": 5})
	if isErr {
		t.Fatalf("explicit offset=600 failed: %s", text)
	}
	checkWithinBudget(t, text)
	if parsed == nil || !strings.Contains(text, `"corrections":[]`) {
		t.Fatalf("offset=600 should return [] not null: %s", text)
	}
	item = firstItem(t, parsed)
	if item["corrections_total"] != float64(600) || item["corrections_offset"] != float64(600) ||
		item["corrections_has_more"] != false || len(itemCorrections(t, item)) != 0 {
		t.Fatalf("offset=600 item = %+v", item)
	}
}

func TestCheckToolExplicitPagingInvalidArgs(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)
	tool := newCheckTool(ts.URL, labToken, testCheckBudget)
	refs := []map[string]any{{"document_id": "doc-031", "revision": 1}}

	cases := []struct {
		name       string
		args       map[string]any
		wantCode   string
		wantReason string
	}{
		{
			name:       "negative_offset",
			args:       map[string]any{"refs": refs, "corrections_offset": -1},
			wantCode:   "invalid_filter",
			wantReason: "corrections_offset",
		},
		{
			name:       "zero_limit",
			args:       map[string]any{"refs": refs, "corrections_limit": 0},
			wantCode:   "invalid_limit",
			wantReason: "corrections_limit",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, isErr, parsed := runToolCheck(t, tool, tc.args)
			if !isErr {
				t.Fatalf("expected is_error for %s, got: %s", tc.name, text)
			}
			if parsed != nil {
				t.Fatalf("error result must not be JSON response data: %s", text)
			}
			for _, want := range []string{"失败环节(stage): query", "错误码(code): " + tc.wantCode, "原因(reason):", "未知:", tc.wantReason} {
				if !strings.Contains(text, want) {
					t.Fatalf("error text missing %q: %s", want, text)
				}
			}
			if strings.Contains(text, "item") && strings.Contains(text, `"items"`) {
				t.Fatalf("error result must not fabricate items: %s", text)
			}
		})
	}
}

// A single record whose own correction is >8 KiB cannot be fixed by splitting
// refs. The old error suggested splitting refs; the new one must say the single
// record is over budget and only point at field reduction/HTTP/source/field split.
func TestCheckToolSingleRecordOverflow(t *testing.T) {
	svc := newOverflowService()
	ts := newServiceServer(t, svc)
	tool := newCheckTool(ts.URL, labToken, testCheckBudget)
	refs := []map[string]any{{"document_id": "doc-050", "revision": 1}}

	cases := []struct {
		name string
		args map[string]any
	}{
		{name: "auto_window", args: map[string]any{"refs": refs}},
		{name: "explicit_limit_1", args: map[string]any{"refs": refs, "corrections_offset": 0, "corrections_limit": 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, isErr, parsed := runToolCheck(t, tool, tc.args)
			if !isErr {
				t.Fatalf("single overflowing record should be is_error, got: %s", text)
			}
			if parsed != nil {
				t.Fatalf("single-record overflow must not return response items: %s", text)
			}
			for _, want := range []string{
				"失败环节(stage): tool.result_budget",
				"错误码(code): envelope_exceeds_budget",
				"原因(reason):",
				"未知:",
				"单条记录本身超过 8 KiB",
				"减少字段",
				"HTTP",
				"原件",
				"拆字段",
				"本次未返回任何条目",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("single-record error missing %q: %s", want, text)
				}
			}
			for _, forbidden := range []string{"拆批", "拆成更小的批次", "拆成另一批", "拆 refs", "批次"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("single-record error must not suggest splitting (%q): %s", forbidden, text)
				}
			}
		})
	}

	// The auto path must have retried with corrections_limit=1 before giving up.
	sawWindowOne := false
	for _, req := range svc.info().Requests {
		if req.CorrectionsPaged && req.CorrectionsLimitEffective == 1 {
			sawWindowOne = true
		}
	}
	if !sawWindowOne {
		t.Fatalf("single-record overflow did not attempt corrections_limit=1: %+v", svc.info().Requests)
	}
}

// Explicit paging with many refs can still exceed the budget; the tool shrinks
// the corrections window (and refs if needed) and always returns valid JSON
// within budget, never an 8 KiB+ envelope.
func TestCheckToolExplicitPagingMultiRefBudget(t *testing.T) {
	svc := newDocService("")
	ts := newServiceServer(t, svc)
	tool := newCheckTool(ts.URL, labToken, testCheckBudget)

	text, isErr, parsed := runToolCheck(t, tool, map[string]any{"refs": q7ToolArgs(), "corrections_limit": 20})
	if isErr {
		t.Fatalf("multi-ref explicit paging should fit via shrink, got error: %s", text)
	}
	checkWithinBudget(t, text)
	if parsed == nil {
		t.Fatalf("multi-ref explicit paging result is not valid JSON: %s", text)
	}
	if strings.Contains(text, "envelope_exceeds_budget") {
		t.Fatalf("multi-ref explicit paging hit budget error: %s", text)
	}
	if parsed["incomplete"] != true {
		t.Fatalf("multi-ref explicit paging incomplete = %v, want true", parsed["incomplete"])
	}
	if notice, _ := parsed["notice"].(string); notice == "" {
		t.Fatalf("multi-ref explicit paging missing notice: %s", text)
	}
	items, _ := parsed["items"].([]any)
	if len(items) == 0 || len(items) > len(q7DocIDs) {
		t.Fatalf("multi-ref explicit paging returned %d items", len(items))
	}
	for _, rawItem := range items {
		item, _ := rawItem.(map[string]any)
		corrs := itemCorrections(t, item)
		if item["corrections_total"] != float64(5) || item["corrections_offset"] != float64(0) {
			t.Fatalf("multi-ref explicit paging item paging metadata = total:%v offset:%v", item["corrections_total"], item["corrections_offset"])
		}
		if item["corrections_has_more"] == true {
			if len(corrs) >= 5 || item["corrections_next_offset"] == nil {
				t.Fatalf("multi-ref explicit paging item has_more=true but window=%d next=%v", len(corrs), item["corrections_next_offset"])
			}
		}
	}
}

func TestCheckToolSchemaPagingArgs(t *testing.T) {
	schema := coretool.SchemaOf(checkToolArgs{})
	for _, name := range []string{"refs", "limit", "corrections_offset", "corrections_limit"} {
		if _, ok := schema.Properties.Get(name); !ok {
			t.Fatalf("check schema missing property %q", name)
		}
	}
	for _, name := range []string{"corrections_offset", "corrections_limit"} {
		prop, _ := schema.Properties.Get(name)
		if prop.Type != "integer" {
			t.Fatalf("%s schema type = %q, want integer", name, prop.Type)
		}
		if !strings.Contains(prop.Description, "更正") {
			t.Fatalf("%s schema description = %q, want corrections explanation", name, prop.Description)
		}
	}
	if len(schema.Required) != 1 || schema.Required[0] != "refs" {
		t.Fatalf("schema required = %v, want only refs", schema.Required)
	}
	desc := newCheckTool("http://127.0.0.1", labToken, testCheckBudget).Definition().GetDescription()
	for _, want := range []string{"corrections_offset", "corrections_limit", "单条记录的更正历史", "分页", "不要当成 0 条或不存在", "单条记录即使只保留 1 条更正仍超出预算"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("check tool description missing %q", want)
		}
	}
}
