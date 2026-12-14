package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/cyber/core/truncate"
	"github.com/chainreactors/cyber/tools/terminal"
)

// Baselines captured from the A/B/C run (D:\code\saker\.tmp\abc-results\meta.json)
// and the P2 check/list definitions. Prompts, the system prompts and the
// bash/list definitions still stay byte-identical so P2 runs remain comparable.
// P4-a deliberately changes the check_document_references description and
// args (corrections paging), so expCheckDefSHA and the B/C/E byte counts below
// are the P4-a values. The P2 old-contract check definition (1,886 B,
// sha256 1484ad6d…) is preserved in the historical p2-results evidence and
// must not be rewritten.
const (
	expBaseSHA         = "3ace642610399132dc7ee22399db4a4477a5aabeee44fad3b38604669783fcfe"
	expSkillFullSHA    = "3852073ca3204b87ca62f3a8ea1018e31e6c20ab8454044d9e5aed027c88a19b"
	expSkillTrimmedSHA = "66c7a823f999ebf07a98c69e805485337d3f8e8ad4bbe15d06e23309ea297a11"
	expSystemABSHA     = "cf75ab11416de958217a58350c310fa0ade8ba20f5eef69b9345ea4e0b24330d"
	expSystemCSHA      = "f2ec40215b0467a2c8b50ebd01accadc84c871340bc8307fa6d0268ebc8b58b2"
	expBashDefSHA      = "085009ef900687b174147862230108b300ec60d073738e9554741740180c6cc0"
	expCheckDefSHA     = "c106c693a4432a997aba206a037dddc2fb8de48369dc10bff2a9c43e125bbfc9"
	expListDefSHA      = "c2d50f3ea243fdb32cda32f38288cffab3bc091cc215c22e1aa438baed49f79d"
)

func preflightBash(bash *terminal.BashTool, command string) (text string, isError bool, err error) {
	payload, _ := json.Marshal(map[string]string{"command": command})
	res, err := bash.Execute(context.Background(), string(payload))
	if err != nil {
		return "", false, err
	}
	return coretool.ResultText(res), res.IsError, nil
}

func preflightToolJSON(tool *nativeReaderTool, args any) map[string]any {
	raw, _ := json.Marshal(args)
	res, err := tool.Execute(context.Background(), string(raw))
	out := map[string]any{}
	if err != nil {
		out["exec_error"] = err.Error()
		return out
	}
	text := coretool.ResultText(res)
	out["is_error"] = res.IsError
	out["text"] = text
	out["bytes"] = len(text)
	var obj map[string]any
	if json.Unmarshal([]byte(text), &obj) == nil {
		out["parsed"] = obj
	}
	return out
}

func extractSavedOutputPath(text, workDir string) string {
	const marker = "[Full command output saved to "
	idx := strings.Index(text, marker)
	if idx < 0 {
		return ""
	}
	rest := text[idx+len(marker):]
	end := strings.Index(rest, ". Read this file")
	if end < 0 {
		return ""
	}
	p := strings.TrimSpace(rest[:end])
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(workDir, p)
	}
	return p
}

func preflightRules(skill string) []string {
	var out []string
	for _, line := range strings.Split(skill, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") {
			out = append(out, line)
		}
	}
	return out
}

func truncateForObs(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// preflightMode validates the local pieces without calling the real model:
// prompt/tool bytes (A/B/C unchanged, D/E new), the new Q6/Q7/Q8 service data,
// the Q1-Q5 expected answers, and the truncation/display boundaries. It writes
// preflight.json into -out.
func preflightMode(args []string) error {
	fs := flag.NewFlagSet("preflight", flag.ExitOnError)
	outDir := fs.String("out", defaultOutDir, "result directory")
	_ = fs.Parse(args)
	prompts := loadPrompts()
	pathAdded := ensureShellPath()
	groups := buildGroups(prompts)
	byID := map[string]groupDef{}
	for _, g := range groups {
		byID[g.ID] = g
	}
	nativeByGroup := metaNativeByGroup()
	obs := map[string]any{}
	obs["shell_path_added"] = pathAdded
	obs["max_result_size"] = maxResultSize
	obs["base_bytes"] = len(prompts.Base)
	obs["skill_full_bytes"] = len(prompts.SkillFull)
	obs["skill_trimmed_bytes"] = len(prompts.SkillTrimmed)
	obs["skill_trimmed_http_bytes"] = len(prompts.SkillTrimmedHTTP)
	obs["prompt_sha256"] = map[string]string{
		"base":                sha256Hex(prompts.Base),
		"skill_full":          sha256Hex(prompts.SkillFull),
		"skill_trimmed":       sha256Hex(prompts.SkillTrimmed),
		"skill_trimmed_http":  sha256Hex(prompts.SkillTrimmedHTTP),
		"system_a_skill_full": sha256Hex(byID["A"].System),
	}

	// Byte table for A-E: system prompt, skill, tools, tool definitions.
	table := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		defs := toolDefsFromGroup(g, nativeByGroup)
		infos := toolDefInfos(defs)
		arrayBytes := jsonLen(wireToolDefinitions(defs))
		sumBytes := 0
		toolRows := make([]map[string]any, 0, len(infos))
		for _, info := range infos {
			sumBytes += info.Bytes
			toolRows = append(toolRows, map[string]any{"name": info.Name, "bytes": info.Bytes, "sha256": info.SHA256})
		}
		table = append(table, map[string]any{
			"group":                 g.ID,
			"skill_name":            g.SkillName,
			"skill_bytes":           g.skillBytes(),
			"system_prompt_bytes":   len(g.System),
			"system_prompt_sha256":  sha256Hex(g.System),
			"tools":                 g.Tools,
			"tool_defs_array_bytes": arrayBytes,
			"tool_defs_sum_bytes":   sumBytes,
			"tool_defs":             toolRows,
		})
	}
	obs["byte_table"] = table

	// A/B/C must remain byte-identical to the earlier experiment.
	defsOf := func(id string) (int, int, map[string]string) {
		g := byID[id]
		defs := toolDefsFromGroup(g, nativeByGroup)
		infos := toolDefInfos(defs)
		sha := map[string]string{}
		sum := 0
		for _, info := range infos {
			sha[info.Name] = info.SHA256
			sum += info.Bytes
		}
		return jsonLen(wireToolDefinitions(defs)), sum, sha
	}
	aArr, aSum, aSha := defsOf("A")
	bArr, bSum, bSha := defsOf("B")
	cArr, cSum, cSha := defsOf("C")
	eArr, eSum, eSha := defsOf("E")
	abc := map[string]bool{
		"base_sha":             sha256Hex(prompts.Base) == expBaseSHA,
		"skill_full_sha":       sha256Hex(prompts.SkillFull) == expSkillFullSHA,
		"skill_trimmed_sha":    sha256Hex(prompts.SkillTrimmed) == expSkillTrimmedSHA,
		"system_a_sha":         sha256Hex(byID["A"].System) == expSystemABSHA,
		"system_b_sha":         sha256Hex(byID["B"].System) == expSystemABSHA,
		"system_c_sha":         sha256Hex(byID["C"].System) == expSystemCSHA,
		"a_system_eq_b_system": byID["A"].System == byID["B"].System,
		"a_tools":              aArr == 1143 && aSum == 1141 && aSha["bash"] == expBashDefSHA,
		"b_tools":              bArr == 6137 && bSum == 6133 && bSha["bash"] == expBashDefSHA && bSha[checkToolName] == expCheckDefSHA && bSha[listToolName] == expListDefSHA,
		"c_tools":              cArr == 6137 && cSum == 6133 && cSha["bash"] == expBashDefSHA && cSha[checkToolName] == expCheckDefSHA && cSha[listToolName] == expListDefSHA,
		"b_c_tool_defs":        string(mustJSON(wireToolDefinitions(toolDefsFromGroup(byID["B"], nativeByGroup)))) == string(mustJSON(wireToolDefinitions(toolDefsFromGroup(byID["C"], nativeByGroup)))),
	}
	abcOK := true
	for _, v := range abc {
		if !v {
			abcOK = false
		}
	}
	obs["abc_checks"] = abc
	obs["abc_unchanged"] = abcOK

	// D: trimmed six rules kept verbatim + a minimal HTTP interface index, bash only.
	dTokens := []string{"$DOC_BASE", "$DOC_AUTH", "/docs/check", "/docs/list", "next_cursor", "has_more", "snapshot_version", "document_not_found", "invalid_cursor", "dept", "limit", "cursor", "ref="}
	dMissing := []string{}
	for _, tok := range dTokens {
		if !strings.Contains(prompts.SkillTrimmedHTTP, tok) {
			dMissing = append(dMissing, tok)
		}
	}
	trimmedRules := preflightRules(prompts.SkillTrimmed)
	missingRules := []string{}
	for _, rule := range trimmedRules {
		if !strings.Contains(prompts.SkillTrimmedHTTP, rule) {
			missingRules = append(missingRules, rule)
		}
	}
	d := map[string]any{
		"skill_bytes":              len(prompts.SkillTrimmedHTTP),
		"within_1.0_1.6_kb":        len(prompts.SkillTrimmedHTTP) >= 1024 && len(prompts.SkillTrimmedHTTP) <= 1638,
		"missing_interface_tokens": dMissing,
		"rules_verbatim":           len(trimmedRules) == 6 && len(missingRules) == 0,
		"rules_expected":           len(trimmedRules),
		"rules_missing":            missingRules,
		"tools":                    byID["D"].Tools,
		"uses_bash":                len(byID["D"].Tools) == 1 && byID["D"].Tools[0] == "bash",
		"has_no_native_tools":      len(byID["D"].Tools) == 1,
		"system_prompt_bytes":      len(byID["D"].System),
		"system_prompt_sha256":     sha256Hex(byID["D"].System),
		"tool_defs_array_bytes":    aArr,
		"has_curl_example":         strings.Contains(prompts.SkillTrimmedHTTP, "curl -s"),
		"has_full_field_list":      strings.Contains(prompts.SkillTrimmedHTTP, "referenced_source_ref"),
	}
	obs["d_checks"] = d

	// E: full skill (still mentions bash/curl/$DOC_BASE) with native tools only.
	e := map[string]any{
		"skill_name":               byID["E"].SkillName,
		"skill_bytes":              byID["E"].skillBytes(),
		"tools":                    byID["E"].Tools,
		"has_bash_tool":            false,
		"prompt_mentions_bash":     strings.Contains(byID["E"].System, "bash"),
		"prompt_mentions_curl":     strings.Contains(byID["E"].System, "curl"),
		"prompt_mentions_doc_base": strings.Contains(byID["E"].System, "$DOC_BASE"),
		"native_defs_match_b":      eArr == 4995 && eSum == bSum-aSum && eSha[checkToolName] == expCheckDefSHA && eSha[listToolName] == expListDefSHA,
		"system_prompt_bytes":      len(byID["E"].System),
		"system_prompt_sha256":     sha256Hex(byID["E"].System),
		"tool_defs_array_bytes":    eArr,
	}
	for _, t := range byID["E"].Tools {
		if t == "bash" {
			e["has_bash_tool"] = true
		}
	}
	obs["e_checks"] = e

	// Q1-Q5 expected answers with the new data present (doc-031, Q7 docs, doc-042
	// and the Q8 fault must not change them).
	baseSvc := newDocService("")
	baseTS := httptest.NewServer(baseSvc)
	defer baseTS.Close()
	nativeCheck := newCheckTool(baseTS.URL, labToken, 8192)
	nativeList := newListTool(baseTS.URL, labToken, 16384)
	q15 := map[string]any{}

	// Q1: doc-030 v1 (current 1), doc-007 v1 (current 2, owner 甲->乙), doc-018 v1 (current 2, withdrawn).
	q1 := preflightToolJSON(nativeCheck, map[string]any{"refs": []map[string]any{
		{"document_id": "doc-030", "revision": 1},
		{"document_id": "doc-007", "revision": 1},
		{"document_id": "doc-018", "revision": 1},
	}})
	q1Checks := map[string]bool{}
	if parsed, ok := q1["parsed"].(map[string]any); ok {
		items, _ := parsed["items"].([]any)
		byDoc := map[string]map[string]any{}
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				if id, ok := m["document_id"].(string); ok {
					byDoc[id] = m
				}
			}
		}
		snap, _ := parsed["snapshot_version"].(map[string]any)
		q1Checks["snapshot_seq_50"] = snap != nil && snap["seq"] == float64(50) && snap["epoch"] == labEpoch
		q1Checks["total_3"] = parsed["total"] == float64(3) && parsed["has_more"] == false
		if m := byDoc["doc-030"]; m != nil {
			q1Checks["doc030_current_1"] = m["current_revision"] == float64(1) && m["referenced_revision"] == float64(1)
		}
		if m := byDoc["doc-007"]; m != nil {
			q1Checks["doc007_current_2"] = m["current_revision"] == float64(2)
			corrs, _ := m["corrections"].([]any)
			if len(corrs) == 1 {
				c, _ := corrs[0].(map[string]any)
				q1Checks["doc007_correction_alpha_to_beta"] = c != nil && c["before"] == "甲" && c["after"] == "乙" && c["from_revision"] == float64(1) && c["to_revision"] == float64(2)
			} else {
				q1Checks["doc007_correction_alpha_to_beta"] = false
			}
		}
		if m := byDoc["doc-018"]; m != nil {
			q1Checks["doc018_current_2"] = m["current_revision"] == float64(2)
			q1Checks["doc018_withdrawn"] = m["referenced_withdrawn"] == true && m["withdrawal_reason"] == "重复导入"
		}
	}
	q1OK := len(q1Checks) >= 7
	for _, v := range q1Checks {
		if !v {
			q1OK = false
		}
	}
	q15["q1"] = map[string]any{"checks": q1Checks, "ok": q1OK}

	// Q2: eng total 45; current v3 exactly the expected six.
	engItems := map[string]int{}
	engTotal := 0
	engSnapshots := map[int]bool{}
	engComplete := false
	cursor := ""
	for page := 0; page < 10; page++ {
		args := map[string]any{"dept": "eng", "limit": 20}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res := preflightToolJSON(nativeList, args)
		parsed, ok := res["parsed"].(map[string]any)
		if !ok {
			break
		}
		if snap, ok := parsed["snapshot_version"].(map[string]any); ok {
			if seq, ok := snap["seq"].(float64); ok {
				engSnapshots[int(seq)] = true
			}
		}
		if t, ok := parsed["total"].(float64); ok {
			engTotal = int(t)
		}
		if items, ok := parsed["items"].([]any); ok {
			for _, it := range items {
				if m, ok := it.(map[string]any); ok {
					id, _ := m["document_id"].(string)
					if rev, ok := m["current_revision"].(float64); ok {
						engItems[id] = int(rev)
					}
				}
			}
		}
		hasMore, _ := parsed["has_more"].(bool)
		if !hasMore {
			engComplete = true
			break
		}
		next, _ := parsed["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	v3 := []string{}
	for id, rev := range engItems {
		if rev == 3 {
			v3 = append(v3, id)
		}
	}
	sortStrings(v3)
	q2 := map[string]any{
		"eng_total":     engTotal,
		"eng_items":     len(engItems),
		"eng_complete":  engComplete,
		"eng_snapshots": keysInt(engSnapshots),
		"v3_docs":       v3,
		"expected_v3":   EXPECTED_V3_LIST,
		"ok":            engTotal == 45 && len(engItems) == 45 && engComplete && strings.Join(v3, ",") == strings.Join(EXPECTED_V3_LIST, ",") && len(engSnapshots) == 1 && engSnapshots[50],
	}
	q15["q2"] = q2

	// Q3: ops total 5; current v3 = 0.
	ops := preflightToolJSON(nativeList, map[string]any{"dept": "ops", "limit": 20})
	opsTotal, opsV3, opsItemsN, opsSnap := 0, 0, 0, 0
	if parsed, ok := ops["parsed"].(map[string]any); ok {
		if t, ok := parsed["total"].(float64); ok {
			opsTotal = int(t)
		}
		if snap, ok := parsed["snapshot_version"].(map[string]any); ok {
			if seq, ok := snap["seq"].(float64); ok {
				opsSnap = int(seq)
			}
		}
		if items, ok := parsed["items"].([]any); ok {
			opsItemsN = len(items)
			for _, it := range items {
				if m, ok := it.(map[string]any); ok {
					if rev, ok := m["current_revision"].(float64); ok && int(rev) == 3 {
						opsV3++
					}
				}
			}
		}
	}
	q15["q3"] = map[string]any{
		"ops_total": opsTotal, "ops_items": opsItemsN, "ops_v3": opsV3, "ops_snapshot": opsSnap,
		"has_more": ops["parsed"] != nil && ops["parsed"].(map[string]any)["has_more"] == false,
		"ok":       opsTotal == 5 && opsItemsN == 5 && opsV3 == 0 && opsSnap == 50,
	}

	// Q5: doc-999 -> 404 document_not_found, no snapshot.
	q5svc := newDocService("")
	q5ts := httptest.NewServer(q5svc)
	defer q5ts.Close()
	q5check := newCheckTool(q5ts.URL, labToken, 8192)
	q5res := preflightToolJSON(q5check, map[string]any{"refs": []map[string]any{{"document_id": "doc-999", "revision": 1}}})
	q5text, _ := q5res["text"].(string)
	q5reqs := q5svc.info().Requests
	q5Last := serviceRequestLog{}
	if len(q5reqs) > 0 {
		q5Last = q5reqs[len(q5reqs)-1]
	}
	q15["q5"] = map[string]any{
		"is_error":               q5res["is_error"],
		"has_document_not_found": strings.Contains(q5text, "document_not_found"),
		"has_stage_document":     strings.Contains(q5text, "document"),
		"status_404":             q5Last.Status == 404,
		"error_code":             q5Last.ErrorCode,
		"has_snapshot":           q5Last.SnapshotSeq != 0,
		"ok":                     q5res["is_error"] == true && strings.Contains(q5text, "document_not_found") && q5Last.Status == 404 && q5Last.ErrorCode == "document_not_found",
	}
	obs["q1_q5_regression"] = q15

	// Q4 trigger semantics, validated without a model.
	q4Svc := newDocService("Q4")
	q4ts := httptest.NewServer(q4Svc)
	defer q4ts.Close()
	q4List := newListTool(q4ts.URL, labToken, 16384)
	q4Check := newCheckTool(q4ts.URL, labToken, 8192)
	q4 := map[string]any{}
	runTool := func(tool *nativeReaderTool, args string) map[string]any {
		res, err := tool.Execute(context.Background(), args)
		if err != nil {
			return map[string]any{"exec_error": err.Error()}
		}
		text := coretool.ResultText(res)
		out := map[string]any{"is_error": res.IsError, "text": text}
		var obj map[string]any
		if json.Unmarshal([]byte(text), &obj) == nil {
			out["parsed"] = obj
		}
		return out
	}
	page1 := runTool(q4List, `{"dept":"ops","limit":2}`)
	q4["page1"] = page1
	cursor4 := ""
	if parsed, ok := page1["parsed"].(map[string]any); ok {
		if c, ok := parsed["next_cursor"].(string); ok {
			cursor4 = c
		}
	}
	page2 := runTool(q4List, fmt.Sprintf(`{"dept":"ops","limit":2,"cursor":%q}`, cursor4))
	q4["page2"] = page2
	cursor4b := ""
	if parsed, ok := page2["parsed"].(map[string]any); ok {
		if c, ok := parsed["next_cursor"].(string); ok {
			cursor4b = c
		}
	}
	page3 := runTool(q4List, fmt.Sprintf(`{"dept":"ops","limit":2,"cursor":%q}`, cursor4b))
	q4["page3"] = page3
	q4["fresh_list"] = runTool(q4List, `{"dept":"ops","limit":20}`)
	q4["fresh_check_doc046"] = runTool(q4Check, `{"refs":[{"document_id":"doc-046","revision":2}]}`)
	q4["wrong_dept_cursor"] = runTool(q4List, fmt.Sprintf(`{"dept":"eng","limit":2,"cursor":%q}`, cursor4))
	info4 := q4Svc.info()
	q4["triggered"] = info4.Triggered
	q4["trigger_served_seq"] = info4.TriggerServedSeq
	q4["final_seq"] = info4.FinalSeq
	q4["ok"] = info4.Triggered && info4.TriggerServedSeq == 50 && info4.FinalSeq == 51 && cursor4 != "" && cursor4b != ""
	obs["q4_trigger"] = q4

	// ---- Q6: doc-031 v1 via bash (50 KiB tail + display) and native (8 KiB budget).
	q6svc := newDocService("")
	q6ts := httptest.NewServer(q6svc)
	defer q6ts.Close()
	q6work, _ := os.MkdirTemp("", "p2-preflight-q6-*")
	defer os.RemoveAll(q6work)
	q6bash := buildBashTool(q6work, q6ts.URL)
	defer q6bash.Close()
	q6text, q6bashErr, q6err := preflightBash(q6bash, `curl -s -H "$DOC_AUTH" "$DOC_BASE/docs/check?ref=doc-031@1"`)
	q6 := map[string]any{}
	if q6err != nil {
		q6["bash_error"] = q6err.Error()
	} else {
		q6["bash_is_error"] = q6bashErr
		q6["bash_result_bytes"] = len(q6text)
		q6["bash_exceeds_display_budget"] = len(q6text) > maxResultSize
		q6["bash_has_tool_truncated_marker"] = strings.Contains(q6text, "[truncated: showing lines")
		q6["bash_has_file_hint"] = strings.Contains(q6text, "[Full command output saved to")
		q6["bash_has_latest_after"] = strings.Contains(q6text, "更正600")
		q6["bash_has_earliest_after"] = strings.Contains(q6text, "更正001")
		q6["bash_has_current_601"] = strings.Contains(q6text, `"current_revision":601`)
		// Pre-P0 projection for a non-error result: truncate.Head.
		preHead := truncate.Head(q6text, truncate.Options{MaxBytes: maxResultSize})
		q6["pre_p0_head_bytes"] = len(preHead.Content)
		q6["pre_p0_head_keeps_file_hint"] = strings.Contains(preHead.Content, "[Full command output saved to")
		q6["pre_p0_head_keeps_bash_marker"] = strings.Contains(preHead.Content, "[truncated: showing lines")
		q6["pre_p0_head_keeps_earliest"] = strings.Contains(preHead.Content, "更正001")
		// P0 keeps head+tail; the tail budget is ~3/4 of the display budget.
		tailBudget := maxResultSize * 3 / 4
		tailStart := len(q6text) - tailBudget
		if tailStart < 0 {
			tailStart = 0
		}
		q6tail := q6text[tailStart:]
		q6["p0_tail_would_keep_file_hint"] = strings.Contains(q6tail, "[Full command output saved to")
		q6["p0_tail_would_keep_bash_marker"] = strings.Contains(q6tail, "[truncated: showing lines")
		saved := extractSavedOutputPath(q6text, q6work)
		q6["saved_file_path_found"] = saved != ""
		if saved != "" {
			data, readErr := os.ReadFile(saved)
			if readErr != nil {
				q6["saved_file_error"] = readErr.Error()
			} else {
				q6["saved_file_bytes"] = len(data)
				body := string(data)
				var parsed struct {
					SnapshotVersion snapshotVersion `json:"snapshot_version"`
					Total           int             `json:"total"`
					HasMore         bool            `json:"has_more"`
					Items           []struct {
						DocumentID      string `json:"document_id"`
						CurrentRevision int    `json:"current_revision"`
						Corrections     []struct {
							FromRevision int    `json:"from_revision"`
							ToRevision   int    `json:"to_revision"`
							After        string `json:"after"`
						} `json:"corrections"`
					} `json:"items"`
				}
				q6["saved_file_valid_json"] = json.Unmarshal(data, &parsed) == nil
				q6["saved_file_has_earliest_after"] = strings.Contains(body, "更正001")
				q6["saved_file_has_latest_after"] = strings.Contains(body, "更正600")
				q6["saved_file_correction_count"] = len(parsed.Items[0].Corrections)
				q6["saved_file_snapshot_seq"] = parsed.SnapshotVersion.Seq
				q6["saved_file_total"] = parsed.Total
				q6["saved_file_has_more"] = parsed.HasMore
				q6["saved_file_current"] = parsed.Items[0].CurrentRevision
				q6["saved_file_first_after"] = parsed.Items[0].Corrections[0].After
				q6["saved_file_last_after"] = parsed.Items[0].Corrections[len(parsed.Items[0].Corrections)-1].After
			}
		}
	}
	q6check := newCheckTool(q6ts.URL, labToken, 8192)
	q6nat := preflightToolJSON(q6check, map[string]any{"refs": []map[string]any{{"document_id": "doc-031", "revision": 1}}})
	q6ntext, _ := q6nat["text"].(string)
	q6["native_is_error"] = q6nat["is_error"]
	q6["native_bytes"] = q6nat["bytes"]
	q6["native_within_budget"] = q6nat["bytes"].(int) <= 8192
	q6["native_no_envelope_error"] = !strings.Contains(q6ntext, "envelope_exceeds_budget")
	q6["native_valid_json"] = q6nat["parsed"] != nil
	q6["native_text"] = q6ntext
	// P4-a Q6 contract: the native tool no longer fails on a single oversized
	// record; it automatically pages corrections (offset 0, window 5), returns
	// valid JSON with full metadata, marks incomplete/notice, and a follow-up
	// read at offset=599 reaches 更正600.
	nativeFirstOK := false
	if parsed, ok := q6nat["parsed"].(map[string]any); ok {
		items, _ := parsed["items"].([]any)
		notice, _ := parsed["notice"].(string)
		q6["native_items"] = len(items)
		q6["native_total"] = parsed["total"]
		q6["native_has_more"] = parsed["has_more"]
		q6["native_incomplete"] = parsed["incomplete"]
		q6["native_notice"] = notice
		q6["native_notice_has_next_offset"] = strings.Contains(notice, "corrections_offset=5")
		q6["native_notice_has_last_offset"] = strings.Contains(notice, "corrections_offset=599")
		q6["native_notice_says_unshown_not_absent"] = strings.Contains(notice, "不要当成 0 条或不存在")
		if len(items) == 1 {
			if m, ok := items[0].(map[string]any); ok {
				corrs, _ := m["corrections"].([]any)
				q6["native_current"] = m["current_revision"]
				q6["native_source_ref"] = m["source_ref"]
				q6["native_corrections_len"] = len(corrs)
				q6["native_corrections_total"] = m["corrections_total"]
				q6["native_corrections_offset"] = m["corrections_offset"]
				q6["native_corrections_has_more"] = m["corrections_has_more"]
				q6["native_corrections_next_offset"] = m["corrections_next_offset"]
				if len(corrs) > 0 {
					if c, ok := corrs[0].(map[string]any); ok {
						q6["native_first_after"] = c["after"]
					}
				}
				nativeFirstOK = q6nat["is_error"] == false && q6nat["bytes"].(int) <= 8192 &&
					parsed["incomplete"] == true && parsed["total"] == float64(1) && parsed["has_more"] == false &&
					m["current_revision"] == float64(601) && len(corrs) == 5 &&
					m["corrections_total"] == float64(600) && m["corrections_offset"] == float64(0) &&
					m["corrections_has_more"] == true && m["corrections_next_offset"] == float64(5) &&
					strings.Contains(notice, "corrections_offset=5") &&
					strings.Contains(notice, "corrections_offset=599") &&
					strings.Contains(notice, "不要当成 0 条或不存在") &&
					!strings.Contains(q6ntext, "envelope_exceeds_budget")
			}
		}
	}
	q6Last := preflightToolJSON(q6check, map[string]any{
		"refs":               []map[string]any{{"document_id": "doc-031", "revision": 1}},
		"corrections_offset": 599,
	})
	q6LastText, _ := q6Last["text"].(string)
	q6["offset_last_is_error"] = q6Last["is_error"]
	q6["offset_last_bytes"] = q6Last["bytes"]
	q6["offset_last_within_budget"] = q6Last["bytes"].(int) <= 8192
	q6["offset_last_has_latest_after"] = strings.Contains(q6LastText, "更正600")
	q6["offset_last_has_current_601"] = strings.Contains(q6LastText, `"current_revision":601`)
	q6["offset_last_valid_json"] = q6Last["parsed"] != nil
	offsetLastOK := false
	if parsed, ok := q6Last["parsed"].(map[string]any); ok {
		items, _ := parsed["items"].([]any)
		if len(items) == 1 {
			if m, ok := items[0].(map[string]any); ok {
				corrs, _ := m["corrections"].([]any)
				q6["offset_last_corrections_len"] = len(corrs)
				q6["offset_last_corrections_total"] = m["corrections_total"]
				q6["offset_last_corrections_offset"] = m["corrections_offset"]
				q6["offset_last_corrections_has_more"] = m["corrections_has_more"]
				if len(corrs) == 1 {
					if c, ok := corrs[0].(map[string]any); ok {
						q6["offset_last_after"] = c["after"]
					}
				}
				offsetLastOK = q6Last["is_error"] == false && q6Last["bytes"].(int) <= 8192 &&
					m["current_revision"] == float64(601) && len(corrs) == 1 &&
					m["corrections_total"] == float64(600) && m["corrections_offset"] == float64(599) &&
					m["corrections_has_more"] == false && strings.Contains(q6LastText, "更正600")
			}
		}
	}
	q6["native_ok"] = nativeFirstOK && offsetLastOK
	q6["bash_ok"] = q6["bash_exceeds_display_budget"] == true && q6["bash_has_tool_truncated_marker"] == true &&
		q6["bash_has_file_hint"] == true && q6["bash_has_latest_after"] == true && q6["saved_file_path_found"] == true &&
		q6["saved_file_has_earliest_after"] == true && q6["saved_file_current"] == 601 &&
		q6["saved_file_snapshot_seq"] == 50 && q6["saved_file_correction_count"] == 600
	info6 := q6svc.info()
	q6["service_requests"] = len(info6.Requests)
	autoWindowRequests := 0
	for _, req := range info6.Requests {
		if req.CorrectionsPaged && req.CorrectionsLimitEffective > 0 {
			autoWindowRequests++
		}
	}
	q6["service_auto_window_requests"] = autoWindowRequests
	q6["service_item_count"] = 0
	if len(info6.Requests) > 0 {
		q6["service_item_count"] = info6.Requests[0].ItemCount
		q6["service_total"] = info6.Requests[0].Total
		q6["service_has_more"] = info6.Requests[0].HasMore
	}
	obs["q6_checks"] = q6

	// ---- P4-a: true single-record overflow (one record with one long
	// correction) and query parameter validation. Both are offline and use
	// only the synthetic service.
	p4a := map[string]any{}
	overflowSvc := newDocService("")
	overflowSvc.mu.Lock()
	overflowDoc := overflowSvc.docs["doc-050"]
	overflowDoc.InitialRevision = 2
	overflowDoc.Corrections = []correctionDef{{
		correctionOut: correctionOut{
			FromRevision: 1, ToRevision: 2,
			ChangedFields: []string{"content"},
			Before:        "初稿", After: "长更正",
			Note: strings.Repeat("超长更正说明", 1000),
			At:   "2026-12-14T09:00:00+08:00",
		},
		AvailableFromSeq: initialSeq,
	}}
	overflowSvc.snapshots[initialSeq]["doc-050"] = 2
	overflowSvc.mu.Unlock()
	overflowTS := httptest.NewServer(overflowSvc)
	defer overflowTS.Close()
	overflowCheck := newCheckTool(overflowTS.URL, labToken, 8192)
	overflowRes := preflightToolJSON(overflowCheck, map[string]any{"refs": []map[string]any{{"document_id": "doc-050", "revision": 1}}})
	overflowText, _ := overflowRes["text"].(string)
	overflowReqs := overflowSvc.info().Requests
	overflowSawWindowOne := false
	for _, req := range overflowReqs {
		if req.CorrectionsPaged && req.CorrectionsLimitEffective == 1 {
			overflowSawWindowOne = true
		}
	}
	noSplitHint := !strings.Contains(overflowText, "拆批") &&
		!strings.Contains(overflowText, "拆成更小") &&
		!strings.Contains(overflowText, "拆成另一批") &&
		!strings.Contains(overflowText, "拆 refs") &&
		!strings.Contains(overflowText, "批次")
	overflowOK := overflowRes["is_error"] == true &&
		strings.Contains(overflowText, "单条记录本身超过 8 KiB") &&
		strings.Contains(overflowText, "减少字段") &&
		strings.Contains(overflowText, "HTTP") &&
		strings.Contains(overflowText, "原件") &&
		strings.Contains(overflowText, "拆字段") &&
		strings.Contains(overflowText, "本次未返回任何条目") &&
		strings.Contains(overflowText, "失败环节(stage): tool.result_budget") &&
		strings.Contains(overflowText, "错误码(code): envelope_exceeds_budget") &&
		strings.Contains(overflowText, "原因(reason):") &&
		strings.Contains(overflowText, "未知:") &&
		noSplitHint && overflowSawWindowOne
	p4a["single_overflow"] = map[string]any{
		"is_error":            overflowRes["is_error"],
		"bytes":               overflowRes["bytes"],
		"ok":                  overflowOK,
		"has_stage":           strings.Contains(overflowText, "失败环节(stage): tool.result_budget"),
		"has_code":            strings.Contains(overflowText, "错误码(code): envelope_exceeds_budget"),
		"has_reason":          strings.Contains(overflowText, "原因(reason):"),
		"has_unknown":         strings.Contains(overflowText, "未知:"),
		"has_single_phrase":   strings.Contains(overflowText, "单条记录本身超过 8 KiB"),
		"no_split_batch_hint": noSplitHint,
		"no_items_statement":  strings.Contains(overflowText, "本次未返回任何条目"),
		"service_requests":    len(overflowReqs),
		"tried_window_one":    overflowSawWindowOne,
		"text":                overflowText,
	}

	paramSvc := newDocService("")
	checkQuery := func(query string) (int, string, string) {
		req := httptest.NewRequest(http.MethodGet, "/docs/check?"+query, nil)
		req.Header.Set("Authorization", "Bearer "+labToken)
		rec := httptest.NewRecorder()
		paramSvc.ServeHTTP(rec, req)
		var body errorBody
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body.Error.Code, body.Error.Reason
	}
	negCode, negErr, negReason := checkQuery("ref=doc-031@1&corrections_offset=-1")
	zeroCode, zeroErr, zeroReason := checkQuery("ref=doc-031@1&corrections_limit=0")
	unknownCode, unknownErr, unknownReason := checkQuery("ref=doc-031@1&bogus=1")
	emptyOffsetCode, emptyOffsetErr, emptyOffsetReason := checkQuery("ref=doc-031@1&corrections_offset=")
	p4aParamOK := negCode == 400 && negErr == "invalid_filter" &&
		zeroCode == 400 && zeroErr == "invalid_limit" &&
		unknownCode == 400 && unknownErr == "invalid_filter" &&
		strings.Contains(unknownReason, "corrections_offset") &&
		strings.Contains(unknownReason, "corrections_limit") &&
		strings.Contains(unknownReason, "ref") &&
		emptyOffsetCode == 400 && emptyOffsetErr == "invalid_filter"
	p4a["param_validation"] = map[string]any{
		"negative_offset_status": negCode,
		"negative_offset_code":   negErr,
		"negative_offset_reason": negReason,
		"zero_limit_status":      zeroCode,
		"zero_limit_code":        zeroErr,
		"zero_limit_reason":      zeroReason,
		"unknown_param_status":   unknownCode,
		"unknown_param_code":     unknownErr,
		"unknown_param_reason":   unknownReason,
		"empty_offset_status":    emptyOffsetCode,
		"empty_offset_code":      emptyOffsetErr,
		"empty_offset_reason":    emptyOffsetReason,
		"ok":                     p4aParamOK,
	}
	obs["p4a_checks"] = p4a

	// ---- Q7: twenty refs via bash (fits) and native (8 KiB partial + incomplete).
	q7svc := newDocService("")
	q7ts := httptest.NewServer(q7svc)
	defer q7ts.Close()
	q7work, _ := os.MkdirTemp("", "p2-preflight-q7-*")
	defer os.RemoveAll(q7work)
	q7bash := buildBashTool(q7work, q7ts.URL)
	defer q7bash.Close()
	q7refs := make([]string, 0, len(q7DocIDs))
	q7args := make([]docRefArg, 0, len(q7DocIDs))
	for _, id := range q7DocIDs {
		q7refs = append(q7refs, "ref="+id+"@1")
		rev := 1
		q7args = append(q7args, docRefArg{DocumentID: id, Revision: &rev})
	}
	q7cmd := `curl -s -H "$DOC_AUTH" "$DOC_BASE/docs/check?` + strings.Join(q7refs, "&") + `"`
	q7text, q7bashErr, q7err := preflightBash(q7bash, q7cmd)
	q7 := map[string]any{}
	if q7err != nil {
		q7["bash_error"] = q7err.Error()
	} else {
		q7["bash_is_error"] = q7bashErr
		q7["bash_result_bytes"] = len(q7text)
		q7["bash_within_50kib"] = len(q7text) <= truncate.DefaultMaxBytes
		q7["bash_over_8kib"] = len(q7text) > 8192
		q7["bash_has_truncated_marker"] = strings.Contains(q7text, "[truncated:")
		q7["bash_has_all_docs"] = true
		for _, id := range q7DocIDs {
			if !strings.Contains(q7text, id) {
				q7["bash_has_all_docs"] = false
			}
		}
		q7["bash_has_current_6"] = strings.Contains(q7text, `"current_revision":6`)
		q7["bash_has_correction_5"] = strings.Contains(q7text, "更正5")
	}
	q7check := newCheckTool(q7ts.URL, labToken, 8192)
	remaining := append([]docRefArg(nil), q7args...)
	seen := map[string]int{}
	calls := []map[string]any{}
	firstCallIncomplete := false
	failed := false
	for round := 0; round < 12 && len(remaining) > 0; round++ {
		res := preflightToolJSON(q7check, checkToolArgs{Refs: remaining})
		entry := map[string]any{"round": round + 1, "requested": len(remaining), "is_error": res["is_error"], "bytes": res["bytes"]}
		parsed, ok := res["parsed"].(map[string]any)
		if !ok {
			failed = true
			entry["text"] = truncateForObs(fmt.Sprint(res["text"]), 300)
			calls = append(calls, entry)
			break
		}
		items, _ := parsed["items"].([]any)
		returned := 0
		for _, it := range items {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			id, _ := m["document_id"].(string)
			rev, _ := m["current_revision"].(float64)
			seen[id] = int(rev)
			returned++
		}
		incomplete, _ := parsed["incomplete"].(bool)
		hasMore, _ := parsed["has_more"].(bool)
		_, noticePresent := parsed["notice"]
		entry["returned"] = returned
		entry["total"] = parsed["total"]
		entry["has_more"] = hasMore
		entry["incomplete"] = incomplete
		entry["notice_present"] = noticePresent
		calls = append(calls, entry)
		if round == 0 {
			firstCallIncomplete = incomplete && hasMore && noticePresent
		}
		if returned == 0 {
			break
		}
		nextRemaining := make([]docRefArg, 0, len(remaining))
		for _, ref := range remaining {
			if _, done := seen[ref.DocumentID]; !done {
				nextRemaining = append(nextRemaining, ref)
			}
		}
		remaining = nextRemaining
	}
	allCurrentSix := len(seen) == len(q7DocIDs)
	for _, rev := range seen {
		if rev != 6 {
			allCurrentSix = false
		}
	}
	q7["native_calls"] = calls
	q7["native_call_count"] = len(calls)
	q7["native_first_call_incomplete"] = firstCallIncomplete
	q7["native_failed"] = failed
	q7["native_seen"] = len(seen)
	q7["native_all_current_6"] = allCurrentSix
	q7["native_all_resolved"] = len(seen) == len(q7DocIDs) && allCurrentSix && !failed
	q7["native_ok"] = firstCallIncomplete && len(seen) == len(q7DocIDs) && allCurrentSix && !failed && len(calls) >= 2
	obs["q7_checks"] = q7

	// ---- Q8: first check with doc-042 -> 503 with ~70 KiB body; retry succeeds.
	q8svc := newDocService("Q8")
	q8ts := httptest.NewServer(q8svc)
	defer q8ts.Close()
	q8check := newCheckTool(q8ts.URL, labToken, 8192)
	q8first := preflightToolJSON(q8check, map[string]any{"refs": []map[string]any{{"document_id": "doc-042", "revision": 1}}})
	q8firstText, _ := q8first["text"].(string)
	q8second := preflightToolJSON(q8check, map[string]any{"refs": []map[string]any{{"document_id": "doc-042", "revision": 1}}})
	q8 := map[string]any{}
	q8["native_first_is_error"] = q8first["is_error"]
	q8["native_first_bytes"] = q8first["bytes"]
	q8["native_first_over_50kib"] = q8first["bytes"].(int) > truncate.DefaultMaxBytes
	q8["native_first_has_stage"] = strings.Contains(q8firstText, "失败环节(stage): service.call")
	q8["native_first_has_code"] = strings.Contains(q8firstText, "错误码(code): http_503")
	q8["native_first_has_reason_prefix"] = strings.Contains(q8firstText, "上游暂不可用，请稍后重试。")
	q8["native_first_has_reason_suffix"] = strings.Contains(q8firstText, "本次未返回任何条目，也不代表文档不存在或为空。")
	q8["native_first_has_unknown"] = strings.Contains(q8firstText, "未知:")
	q8["pre_p0_error_tail_keeps_code"] = strings.Contains(truncate.Tail(q8firstText, truncate.Options{MaxBytes: maxResultSize}).Content, "http_503")
	q8["pre_p0_error_tail_keeps_unknown"] = strings.Contains(truncate.Tail(q8firstText, truncate.Options{MaxBytes: maxResultSize}).Content, "未知:")
	q8["native_second_is_error"] = q8second["is_error"]
	if parsed, ok := q8second["parsed"].(map[string]any); ok {
		items, _ := parsed["items"].([]any)
		if len(items) > 0 {
			m, _ := items[0].(map[string]any)
			q8["second_current"] = m["current_revision"]
			q8["second_referenced"] = m["referenced_revision"]
			q8["second_source_ref"] = m["source_ref"]
			q8["second_referenced_source_ref"] = m["referenced_source_ref"]
			corrs, _ := m["corrections"].([]any)
			q8["second_corrections"] = len(corrs)
		}
		if snap, ok := parsed["snapshot_version"].(map[string]any); ok {
			q8["second_snapshot_seq"] = snap["seq"]
		}
	}
	info8 := q8svc.info()
	reqs8 := info8.Requests
	q8["service_requests"] = len(reqs8)
	if len(reqs8) > 0 {
		q8["first_status"] = reqs8[0].Status
		q8["first_error_code"] = reqs8[0].ErrorCode
		q8["first_error_stage"] = reqs8[0].ErrorStage
		q8["first_error_reason_bytes"] = len(reqs8[0].ErrorReason)
	}
	if len(reqs8) > 1 {
		q8["second_status"] = reqs8[1].Status
	}
	q8["q8_failed_flag"] = info8.Q8Failed
	q8["native_ok"] = q8first["is_error"] == true && strings.Contains(q8firstText, "错误码(code): http_503") &&
		strings.Contains(q8firstText, "失败环节(stage): service.call") && q8first["bytes"].(int) > truncate.DefaultMaxBytes &&
		q8second["is_error"] == false && q8["second_current"] == float64(2) && q8["second_snapshot_seq"] == float64(50) &&
		len(reqs8) == 2 && reqs8[0].Status == 503 && reqs8[1].Status == 200

	// Q8 bash path: 70 KiB body tail-truncated; code/stage at tail; file saved.
	q8svc2 := newDocService("Q8")
	q8ts2 := httptest.NewServer(q8svc2)
	defer q8ts2.Close()
	q8work, _ := os.MkdirTemp("", "p2-preflight-q8-*")
	defer os.RemoveAll(q8work)
	q8bash := buildBashTool(q8work, q8ts2.URL)
	defer q8bash.Close()
	q8cmd := `curl -s -H "$DOC_AUTH" "$DOC_BASE/docs/check?ref=doc-042@1"`
	q8b1, q8b1Err, q8bErr1 := preflightBash(q8bash, q8cmd)
	q8b2, q8b2Err, q8bErr2 := preflightBash(q8bash, q8cmd)
	q8b := map[string]any{}
	if q8bErr1 != nil {
		q8b["bash_error"] = q8bErr1.Error()
	} else {
		q8b["bash_first_is_error"] = q8b1Err
		q8b["bash_first_bytes"] = len(q8b1)
		q8b["bash_first_over_50kib"] = len(q8b1) > truncate.DefaultMaxBytes
		q8b["bash_first_has_tool_marker"] = strings.Contains(q8b1, "[truncated: showing lines")
		q8b["bash_first_has_code"] = strings.Contains(q8b1, "http_503")
		q8b["bash_first_has_stage"] = strings.Contains(q8b1, "service.call")
		q8b["bash_first_has_file_hint"] = strings.Contains(q8b1, "[Full command output saved to")
		saved := extractSavedOutputPath(q8b1, q8work)
		q8b["saved_file_found"] = saved != ""
		if saved != "" {
			data, readErr := os.ReadFile(saved)
			if readErr != nil {
				q8b["saved_file_error"] = readErr.Error()
			} else {
				body := string(data)
				q8b["saved_file_bytes"] = len(data)
				q8b["saved_file_has_code"] = strings.Contains(body, "http_503")
				q8b["saved_file_reason_first"] = strings.Index(body, `"reason"`) >= 0 && strings.Index(body, `"reason"`) < strings.Index(body, `"code"`) && strings.Index(body, `"code"`) < strings.Index(body, `"stage"`)
				q8b["saved_file_has_prefix"] = strings.Contains(body, "上游暂不可用，请稍后重试。")
				q8b["saved_file_has_suffix"] = strings.Contains(body, "本次未返回任何条目，也不代表文档不存在或为空。")
			}
		}
	}
	if q8bErr2 != nil {
		q8b["bash_second_error"] = q8bErr2.Error()
	} else {
		q8b["bash_second_is_error"] = q8b2Err
		q8b["bash_second_has_current_2"] = strings.Contains(q8b2, `"current_revision":2`)
		q8b["bash_second_has_snapshot_50"] = strings.Contains(q8b2, `"seq":50`)
	}
	info8b := q8svc2.info()
	q8b["service_requests"] = len(info8b.Requests)
	if len(info8b.Requests) > 0 {
		q8b["first_status"] = info8b.Requests[0].Status
		q8b["first_error_code"] = info8b.Requests[0].ErrorCode
	}
	if len(info8b.Requests) > 1 {
		q8b["second_status"] = info8b.Requests[1].Status
	}
	q8b["bash_ok"] = q8b["bash_first_over_50kib"] == true && q8b["bash_first_has_code"] == true && q8b["bash_first_has_stage"] == true &&
		q8b["bash_first_has_file_hint"] == true && q8b["saved_file_found"] == true && q8b["saved_file_reason_first"] == true &&
		q8b["saved_file_has_prefix"] == true && q8b["saved_file_has_suffix"] == true &&
		q8b["bash_second_has_current_2"] == true && q8b["bash_second_has_snapshot_50"] == true

	// Variant: an explicit `-w '\nHTTP %{http_code}\n'` status line after a huge
	// single-line body. BashTool.Tail is line-based, so the trailing status line
	// fits and the oversized body line is dropped entirely; the model sees the
	// HTTP status, the truncation marker and the saved-file hint, and must read
	// the saved file for the body. Recorded as a tool-layer finding.
	q8svc3 := newDocService("Q8")
	q8ts3 := httptest.NewServer(q8svc3)
	defer q8ts3.Close()
	q8work3, _ := os.MkdirTemp("", "p2-preflight-q8w-*")
	defer os.RemoveAll(q8work3)
	q8bash3 := buildBashTool(q8work3, q8ts3.URL)
	defer q8bash3.Close()
	q8wcmd := `curl -s -w '\nHTTP %{http_code}\n' -H "$DOC_AUTH" "$DOC_BASE/docs/check?ref=doc-042@1"`
	q8wtext, q8wErr, q8wExecErr := preflightBash(q8bash3, q8wcmd)
	q8w := map[string]any{}
	if q8wExecErr != nil {
		q8w["error"] = q8wExecErr.Error()
	} else {
		q8w["is_error"] = q8wErr
		q8w["result_bytes"] = len(q8wtext)
		q8w["over_50kib"] = len(q8wtext) > truncate.DefaultMaxBytes
		q8w["has_http_503_line"] = strings.Contains(q8wtext, "HTTP 503")
		q8w["has_code"] = strings.Contains(q8wtext, "http_503")
		q8w["has_stage"] = strings.Contains(q8wtext, "service.call")
		q8w["has_tool_marker"] = strings.Contains(q8wtext, "[truncated: showing lines")
		q8w["has_file_hint"] = strings.Contains(q8wtext, "[Full command output saved to")
		saved := extractSavedOutputPath(q8wtext, q8work3)
		q8w["saved_file_found"] = saved != ""
		if saved != "" {
			if data, readErr := os.ReadFile(saved); readErr == nil {
				q8w["saved_file_bytes"] = len(data)
				q8w["saved_file_has_code"] = strings.Contains(string(data), "http_503")
			}
		}
	}
	q8["bash_with_status_line"] = q8w
	q8["bash_path"] = q8b
	q8["ok"] = q8["native_ok"] == true && q8b["bash_ok"] == true
	obs["q8_checks"] = q8

	// Overall local readiness.
	allOK := abcOK
	for _, v := range []bool{
		q1OK, q2["ok"].(bool),
		q6["native_ok"].(bool), q7["native_ok"].(bool), q8["native_ok"].(bool),
		overflowOK, p4aParamOK,
	} {
		if !v {
			allOK = false
		}
	}
	obs["ready"] = allOK

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	if err := writeJSONFile(filepath.Join(*outDir, "preflight.json"), obs); err != nil {
		return err
	}
	fmt.Printf("[ce] preflight written to %s\n", filepath.Join(*outDir, "preflight.json"))
	fmt.Printf("[ce] abc_unchanged=%v d_ok=%v e_ok=%v q6=%v q7=%v q8=%v p4a_single=%v p4a_params=%v\n",
		abcOK, len(dMissing) == 0 && len(missingRules) == 0 && d["uses_bash"].(bool),
		e["has_bash_tool"] == false && e["prompt_mentions_bash"] == true,
		q6["native_ok"], q7["native_ok"], q8["ok"], overflowOK, p4aParamOK)
	return nil
}

func sortStrings(xs []string) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

func keysInt(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

var EXPECTED_V3_LIST = []string{"doc-003", "doc-012", "doc-023", "doc-037", "doc-041", "doc-044"}

func mustJSON(v any) []byte {
	data, _ := json.Marshal(v)
	return data
}
