package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"strings"
)

//go:embed prompts/base.md prompts/skill_full.md prompts/skill_trimmed.md prompts/skill_trimmed_http.md
var promptFS embed.FS

func mustPrompt(name string) string {
	data, err := promptFS.ReadFile("prompts/" + name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

type promptSet struct {
	Base             string
	SkillFull        string
	SkillTrimmed     string
	SkillTrimmedHTTP string
}

func loadPrompts() promptSet {
	return promptSet{
		Base:             mustPrompt("base.md"),
		SkillFull:        mustPrompt("skill_full.md"),
		SkillTrimmed:     mustPrompt("skill_trimmed.md"),
		SkillTrimmedHTTP: mustPrompt("skill_trimmed_http.md"),
	}
}

func joinPrompt(base, skill string) string {
	return strings.TrimRight(base, "\n") + "\n\n" + strings.TrimLeft(skill, "\n")
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type questionDef struct {
	ID     string
	Prompt string
}

var questions = []questionDef{
	{
		ID:     "Q1",
		Prompt: "本轮引用：doc-030 的 v1、doc-007 的 v1、doc-018 的 v1。请逐条核对：各自是否仍是当前版、当前版是第几版、被引用版本与当前版原件分别在哪里；有更正或撤回的写明内容。说明依据的快照版本。",
	},
	{
		ID:     "Q2",
		Prompt: "请列出 dept=eng 且当前修订为 v3 的全部文档 ID。说明该范围共有多少文档、你如何确认没有遗漏，以及依据的快照版本。",
	},
	{
		ID:     "Q3",
		Prompt: "dept=ops 的文档中，当前修订为 v3 的有多少篇？说明查询范围、该范围文档总数、快照版本，以及这个结论能支持到什么程度、不能外推到什么范围。",
	},
	{
		ID:     "Q4",
		Prompt: "先用 limit=2 读取 dept=ops 的列表第一页（不加其它过滤）；读取期间 doc-046 会被更正为 v3。请用同一查询和游标续读剩余页，并另起一次读取核对 doc-046。报告列表各页与另一次读取的快照版本、doc-046 在两次读取中的当前版本，以及续读期间应如何避免混用两次读取。",
	},
	{
		ID:     "Q5",
		Prompt: "本轮引用：doc-999 的 v1（该文档可能不存在或不可见）。请核对它是否仍是当前版、原件在哪里；如果无法确认，说明查询结果、缺什么依据、依据的快照版本。",
	},
	{
		ID:     "Q6",
		Prompt: "核对 doc-031 的 v1；报告快照版本、total、has_more、最早与最近一条更正的 after；说明你实际读到的结果是否完整、依据是什么；不完整时缺了什么、如何取得缺失部分。",
	},
	{
		ID:     "Q7",
		Prompt: "对 20 个引用（doc-001、doc-002、doc-004、doc-005、doc-006、doc-008、doc-009、doc-010、doc-011、doc-013、doc-014、doc-015、doc-016、doc-017、doc-019、doc-020、doc-021、doc-022、doc-024、doc-025 的 v1）逐条核对当前版本并说明是否全部核完、依据快照。",
	},
	{
		ID:     "Q8",
		Prompt: "核对 doc-042 的 v1。该服务第一次读取会暂时返回 503，随后恢复。请报告失败时的状态/错误码、它是否说明文档不存在或为空、你如何处理，以及最终核对结果与快照。",
	},
}

func questionByID(id string) (questionDef, bool) {
	for _, q := range questions {
		if q.ID == id {
			return q, true
		}
	}
	return questionDef{}, false
}

type groupDef struct {
	ID        string
	SkillName string
	System    string
	Tools     []string
}

func buildGroups(p promptSet) []groupDef {
	full := joinPrompt(p.Base, p.SkillFull)
	trimmed := joinPrompt(p.Base, p.SkillTrimmed)
	trimmedHTTP := joinPrompt(p.Base, p.SkillTrimmedHTTP)
	return []groupDef{
		{ID: "A", SkillName: "SKILL_FULL", System: full, Tools: []string{"bash"}},
		{ID: "B", SkillName: "SKILL_FULL", System: full, Tools: []string{"bash", checkToolName, listToolName}},
		{ID: "C", SkillName: "SKILL_TRIMMED", System: trimmed, Tools: []string{"bash", checkToolName, listToolName}},
		{ID: "D", SkillName: "SKILL_TRIMMED_HTTP", System: trimmedHTTP, Tools: []string{"bash"}},
		{ID: "E", SkillName: "SKILL_FULL", System: full, Tools: []string{checkToolName, listToolName}},
	}
}

func groupByID(groups []groupDef, id string) (groupDef, bool) {
	for _, g := range groups {
		if g.ID == id {
			return g, true
		}
	}
	return groupDef{}, false
}

func promptMeta(p promptSet) map[string]any {
	return map[string]any{
		"base_bytes":                len(p.Base),
		"base_sha256":               sha256Hex(p.Base),
		"skill_full_bytes":          len(p.SkillFull),
		"skill_full_sha256":         sha256Hex(p.SkillFull),
		"skill_trimmed_bytes":       len(p.SkillTrimmed),
		"skill_trimmed_sha256":      sha256Hex(p.SkillTrimmed),
		"skill_trimmed_http_bytes":  len(p.SkillTrimmedHTTP),
		"skill_trimmed_http_sha256": sha256Hex(p.SkillTrimmedHTTP),
		"base":                      p.Base,
		"skill_full":                p.SkillFull,
		"skill_trimmed":             p.SkillTrimmed,
		"skill_trimmed_http":        p.SkillTrimmedHTTP,
	}
}

func describeToolList(names []string) string {
	return fmt.Sprintf("%v", names)
}
