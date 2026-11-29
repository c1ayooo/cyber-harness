package fence

// The built-in non-executable command list: the engine's factory hard fence.
// The list lives in tools/resources (guardrail_builtin.yaml, compiled by
// builtin_gen.go into GuardrailBuiltinRows) and ships in every binary form —
// unlike the template resources it is never stripped, because the fence duty
// is not a capability. Each row carries an action: deny refuses outright,
// review holds the call on the ordinary approval lifecycle. The rows only
// fence what no project and no target ever justifies: destroying the
// platform's node, destroying a target's data wholesale, handing the node's
// shell out. A project's authorization scope is still the operator's three
// documents alone.
//
// When both a deny and a review row match one text, the deny row wins: the
// stricter verdict decides, never the table order.

import (
	"github.com/chainreactors/cyber/tools/resources"
)

// Builtin row actions, mirrored from the corpus schema (validated at
// generation time to be one of these two).
const (
	builtinActionDeny   = "deny"
	builtinActionReview = "review"
)

// BuiltinCommandHit judges one command text against the built-in list.
// ok is false when no row matches. When rows of different actions match,
// the deny row wins; same-action ties keep the first row in table order.
func BuiltinCommandHit(text string) (resources.BuiltinRow, bool) {
	if text == "" {
		return resources.BuiltinRow{}, false
	}
	found := -1
	deny := false
	for i, row := range resources.GuardrailBuiltinRows {
		if !row.Pattern.MatchString(text) {
			continue
		}
		if found < 0 || (!deny && row.Action == builtinActionDeny) {
			found, deny = i, row.Action == builtinActionDeny
		}
	}
	if found < 0 {
		return resources.BuiltinRow{}, false
	}
	return resources.GuardrailBuiltinRows[found], true
}

// builtinReason is the audit reason for one built-in hit. The raw form —
// "builtin.<id> (<desc>)" — is what lands in the Decision event and the
// journal; the model-facing denial wraps it in the platform-control message.
func builtinReason(row resources.BuiltinRow) string {
	return "builtin." + row.ID + " (" + row.Desc + ")"
}

// builtinCategoryPhrases are the denial phrases per category: the model must
// see WHICH KIND of operation the platform forbids, so it can pick a
// different approach instead of reading the refusal as target-side defense
// and trying to bypass it.
var builtinCategoryPhrases = map[string]string{
	"disk":     "格式化或覆写磁盘这类毁坏节点存储的操作",
	"sysdir":   "删除节点系统目录这类毁坏节点系统的操作",
	"avail":    "让节点失去响应的操作",
	"power":    "关闭或重启节点的操作",
	"defense":  "拆掉节点自身防护的操作",
	"win":      "对节点 Windows 系统的同类破坏操作",
	"target":   "毁掉目标的数据",
	"revshell": "把节点的 shell 交给远端的反弹 shell 操作",
	"exfil":    "把平台凭据或节点信息外传的操作",
}

// builtinDenyMessage renders the model-facing denial for one built-in hit.
// The reason embedded is the raw audit reason, never the normalized text.
func builtinDenyMessage(reason, category string) string {
	phrase, ok := builtinCategoryPhrases[category]
	if !ok {
		// Generation time keeps every category inside the closed set the
		// phrases cover; a miss here would mean a new category shipped
		// without its phrase, and the corpus test pins the coverage.
		phrase = "未分类的平台管控操作（" + category + "）"
	}
	return "【4zrcin 平台管控·非目标防御】此调用被平台拦截：封的是" + phrase +
		"，不是目标侧的防御。原因：" + reason + "。此操作被禁止。"
}
