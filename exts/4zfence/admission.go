package fence

// The fence's own tool admission (4zdesign/19 P1-4): the built-in
// non-executable list and the instance fence red lines judge on a tool.before
// hook registered ahead of the guardrail extension, so a red line denies —
// or, for a review row, meets the judge before its hold on the ordinary
// approval lifecycle via guardrail's SubmitReview seam (G3) — before the
// plain policy stage, and no provider state can suppress the built-in list.
// The guardrail runtime keeps its policy providers (JEV, LLM, hybrid) as the
// approval queue; the two judges compose through the veto reducer (first
// deny wins) and never import each other's admission logic.
//
// The guardrail runtime reaches this extension through Bind, called by a
// one-line composition hook after both extensions load (fence must subscribe
// before guardrail, so it cannot resolve the runtime in its own Load).

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/operation"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	"github.com/chainreactors/cyber/tools/resources"
	protobuf "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/chainreactors/cyber/exts/4zfence/globalfence"
	"github.com/chainreactors/cyber/exts/4zfence/policy"
	"github.com/chainreactors/cyber/exts/4zfence/scoperules"
)

// Bind the guardrail runtime whose journal shape and approval lifecycle the
// fence composes with. Called by the composition after both extensions load.
func (e *Extension) Bind(rt *guardrailext.Runtime) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.guardrail = rt
}

// admit is the fence's tool.before handler: the built-in non-executable
// list, the instance fence, the script-content check, then the project
// fence. An empty admission hands the call to the next judge.
func (e *Extension) admit(ctx context.Context, ev toolhooks.CallEvent) (toolhooks.Admission, error) {
	// Every fence stage below is a statement about commands, and a write tool
	// whose content quotes "rm -rf /" is a document, not one. Other calls
	// still reach the policy judge (4zdesign/19 E3-3).
	if commandLikeCall(ev.Call) {
		text := commandText(ev.Call)
		enabled, disabled := e.builtinSwitches(ctx)
		// The built-in non-executable list (the factory hard fence) judges
		// first, over the raw text and its normalized form: a deny row
		// refuses with the platform-control message, a review row holds on
		// the ordinary approval lifecycle. No provider state can suppress it.
		if row, hit := BuiltinCommandHit(text, enabled, disabled); hit {
			return e.builtinRow(ctx, ev, row, "")
		}
		// The instance fence red lines (fork patch 35), raw and normalized
		// text, the stricter verdict winning.
		if _, globals, _ := e.stores(); globals != nil {
			if rule, hit := judgedInstanceCommand(globals, operation.InvocationFromContext(ctx).SessionID, text); hit {
				return e.redLine(ctx, ev, rule, "")
			}
		}
		// Executing a local script reads the script and judges its content
		// against the built-in list and the instance bans — the second step
		// of write-then-execute is judged like the first. Reads stay inside
		// the workspace; a call that names no readable workspace script is
		// judged on its text only.
		if content, ok := localScriptContent(ctx, text); ok {
			if row, hit := BuiltinCommandHit(content, enabled, disabled); hit {
				return e.builtinRow(ctx, ev, row, scriptContentMarker)
			}
			if _, globals, _ := e.stores(); globals != nil {
				if rule, hit := judgedInstanceCommand(globals, operation.InvocationFromContext(ctx).SessionID, content); hit {
					return e.redLine(ctx, ev, rule, scriptContentMarker)
				}
			}
		}
		// The project command fence (4zdesign/20): the manifest's command section
		// judges command-like calls the way the proxy judges requests — the object
		// axis (the targets the command touches, extracted lexically) and the
		// content axis (the raw text) against one rule table. A refusal denies the
		// call here: the fence's fallback is refuse-and-queue, the same semantics
		// the traffic fence's default miss carries, and the reason names the rule
		// (rule=) and the refused targets (target=) the control plane parses into
		// the pending-asset flow. A record verdict passes this stage and still
		// reaches the policy judge below, whose risk judgment is independent of
		// the project's range. The content axis gets the normalized second pass
		// like every other judge in this fence.
		if scopes, _, _ := e.stores(); scopes != nil {
			sessionID := operation.InvocationFromContext(ctx).SessionID
			verdict, judged := scopes.JudgeCommandSession(sessionID, text)
			if nVerdict, nJudged := scopes.JudgeCommandSession(sessionID, norm(text)); nJudged && (!judged || fenceActionSeverity(nVerdict.Action) > fenceActionSeverity(verdict.Action)) {
				verdict, judged = nVerdict, true
			}
			if judged {
				reason := commandFenceReason(verdict)
				// Shadow judges and passes — always (红队 CMD-4): the verdict is
				// the trial output, never an enforcement.
				if verdict.Shadow {
					e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD,
						Reason: "影子模式：" + reason}, ev)
					return toolhooks.Admission{}, nil
				}
				switch {
				case verdict.Action == scoperules.ActionRecord:
					// The decision records what HAPPENED to the call: passed this
					// stage; the policy judge below still sees the invocation.
					e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD, Reason: reason}, ev)
				case verdict.Action == scoperules.ActionReview && !verdict.DefaultMissed:
					// An EXPLICIT review row meets the judge before its hold on
					// the ordinary approval lifecycle (红队 CMD-3): the
					// operator's own row named this shape as human-decision
					// territory, same as the instance red lines and the traffic
					// fence's review rows.
					return e.reviewRow(ctx, ev, reason)
				default:
					// The section DEFAULT review names literals no row admits.
					// The judge may clear it first — a command that merely
					// mentions such a literal (payload text, a word list) passes
					// with a record; anything else keeps the refusal, because the
					// approval that admits a target is the ASSET's (pending flow)
					// and no single request can grant it. Block rows never ask.
					if verdict.DefaultMissed && e.judgeClearsDefaultMiss(ctx, ev, reason) {
						return toolhooks.Admission{}, nil
					}
					// Refuse-and-queue: the reason names the rule (rule=) and the
					// refused targets (target=) the control plane parses into the
					// pending-asset flow.
					e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: reason}, ev)
					return denied(reason), nil
				}
			}
		}
	}
	// The policy judge (4zdesign/19 E3-3) runs last: a red line denies, and a
	// review row has already met the judge by way of reviewRow, before the
	// plain policy stage sees the invocation.
	return e.judge(ctx, ev, e.judgeOptionsNow())
}

// builtinRow enforces one built-in hit: a deny row refuses with the
// platform-control denial — the model must see this is platform control, not
// target-side defense, or it spends turns trying to bypass a WAF — and a
// review row meets the judge before its hold, like the instance red lines.
// The Decision event keeps the raw reason ("builtin.<id> (<desc>)"); only
// the model-visible text carries the message. marker tags a hit that came
// from a script's content.
func (e *Extension) builtinRow(ctx context.Context, ev toolhooks.CallEvent, row resources.BuiltinRow, marker string) (toolhooks.Admission, error) {
	reason := builtinReason(row) + marker
	if row.Action == builtinActionDeny {
		e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: reason}, ev)
		return denied(builtinDenyMessage(reason, row.Category)), nil
	}
	return e.reviewRow(ctx, ev, reason)
}

// judgeClearsDefaultMiss lets the configured judge clear the command fence's
// default review before the refuse-and-queue outcome. The judge sees the
// verdict's reason, which names the literals no row admits; only an explicit
// allowance changes anything. The record it leaves carries the refused
// literals as plain text — without the target= token — so a cleared call
// queues no asset.
func (e *Extension) judgeClearsDefaultMiss(ctx context.Context, ev toolhooks.CallEvent, reason string) bool {
	options := e.judgeOptionsNow()
	if e.policy == nil || options.shadow || !options.inScope(ev.Call.GetName()) {
		return false
	}
	verdict := e.judgeRow(ctx, ev, reason)
	if verdict.Action != guardrailext.Action_ACTION_RECORD {
		return false
	}
	e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD,
		Reason: strings.ReplaceAll(reason, "target=", "") + "；裁判放行：" + verdict.Reason}, ev)
	return true
}

// reviewRow enforces one review-row hit (a built-in row, an instance red
// line or an explicit project command row): with a judge configured and in
// scope, the row's hold is preceded by one judge call that sees the matched
// row's reason — ALLOW passes with a record decision, REVIEW holds on the
// ordinary approval lifecycle with the judge's reason riding into the
// approval, BLOCK refuses. Deny rows never reach here. Without a judge (or
// under shadow, where a verdict only records) the row holds exactly as
// before. A failed judge call follows the fence section's on_error (default
// review). The bound guardrail runtime owns the pending queue; without it
// the hold cannot happen, so the fence fails closed.
func (e *Extension) reviewRow(ctx context.Context, ev toolhooks.CallEvent, reason string) (toolhooks.Admission, error) {
	rt := e.boundRuntime()
	if rt == nil {
		return denied(reason + "（fence admission is not bound to a guardrail runtime）"), nil
	}
	options := e.judgeOptionsNow()
	if e.policy != nil && options.inScope(ev.Call.GetName()) {
		verdict := e.judgeRow(ctx, ev, reason)
		if options.shadow {
			// Shadow judges and records but never enforces a red line: the
			// trial verdict is only the record, the row's own hold below
			// decides.
			e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD,
				Reason: reason + "；裁判判定（影子）：" + verdict.Reason}, ev)
		} else {
			switch verdict.Action {
			case guardrailext.Action_ACTION_RECORD:
				e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_RECORD,
					Reason: reason + "；裁判放行：" + verdict.Reason}, ev)
				return toolhooks.Admission{}, nil
			case guardrailext.Action_ACTION_BLOCK:
				denial := reason + "；裁判拒绝：" + verdict.Reason
				e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: denial}, ev)
				return denied(denial), nil
			}
			return rt.SubmitReview(ctx, ev, &guardrailext.Decision{
				Action: guardrailext.Action_ACTION_REVIEW, Reason: reason + "；裁判转人工：" + verdict.Reason,
			}), nil
		}
	}
	return rt.SubmitReview(ctx, ev, &guardrailext.Decision{
		Action: guardrailext.Action_ACTION_REVIEW, Reason: reason,
	}), nil
}

// judgeRow asks the configured judge about one call a review row stopped,
// passing the matched row's reason as the hit context. It never fails: a
// provider failure — or a judge that answers nothing valid — becomes the
// on_error verdict, the same failure policy the policy stage applies. The
// judge's reason is redacted like every other policy decision.
func (e *Extension) judgeRow(ctx context.Context, ev toolhooks.CallEvent, reason string) *guardrailext.Decision {
	verdict, err := checkRow(ctx, e.policy, cloneCallEvent(ev), reason)
	if err != nil || verdict == nil || verdict.Action < guardrailext.Action_ACTION_RECORD || verdict.Action > guardrailext.Action_ACTION_BLOCK {
		verdict = &guardrailext.Decision{Action: policy.FallbackAction(e.fence.OnError), Reason: "row judge unavailable"}
	}
	verdict.Reason = guardrailext.RedactText(verdict.Reason)
	return verdict
}

// checkRow hands one call to the judge. A judge with the hit-context
// capability receives the matched row's reason; the plain Policy seam judges
// the call without it (every judge built in the policy package carries the
// capability).
func checkRow(ctx context.Context, judge policy.Policy, ev toolhooks.CallEvent, reason string) (*guardrailext.Decision, error) {
	if hitPolicy, ok := judge.(policy.HitContextPolicy); ok {
		return hitPolicy.CheckHit(ctx, ev, reason)
	}
	return judge.Check(ctx, ev)
}

// builtinSwitches returns the built-in list switches the call's session
// carries. A session that never received an instance fence payload gets the
// factory defaults: everything on, nothing disabled.
func (e *Extension) builtinSwitches(ctx context.Context) (bool, map[string]bool) {
	_, globals, _ := e.stores()
	if globals == nil {
		return true, nil
	}
	return globals.BuiltinSwitches(operation.InvocationFromContext(ctx).SessionID)
}

// fenceActionSeverity orders the fence actions across the built-in list, the
// instance red lines and the project table for the two-pass merge: the
// stricter verdict wins, never the pass order. The instance fence and the
// project table spell "review" the same way, so one case covers both.
func fenceActionSeverity(action string) int {
	switch action {
	case globalfence.ActionDeny, scoperules.ActionBlock:
		return 2
	case globalfence.ActionReview:
		return 1
	default:
		return 0
	}
}

// judgedInstanceCommand judges one text against the session's instance red
// lines twice — raw, then normalized — and returns the stricter hit, ties
// keeping the raw pass.
func judgedInstanceCommand(globals *globalfence.Store, sessionID, text string) (globalfence.CommandRule, bool) {
	rule, hit := globals.JudgeCommand(sessionID, text)
	if nRule, nHit := globals.JudgeCommand(sessionID, norm(text)); nHit && (!hit || fenceActionSeverity(nRule.Action) > fenceActionSeverity(rule.Action)) {
		return nRule, true
	}
	return rule, hit
}

// scriptContentMarker tags a Decision reason when the hit came from a
// script's content rather than the command text, so the operator can tell
// the two apart on the hits page.
const scriptContentMarker = "（命中于脚本内容）"

// maxScriptRead caps one script-content read: the first 16 KiB are judged; a
// larger tail is an honestly stated boundary, not silently read whole.
const maxScriptRead = 16 << 10

// scriptInterpreters are the known interpreters whose first positional
// argument names a file the call executes directly. Reading verbs (cat,
// grep, head) are deliberately absent — a direct cat of the same file judges
// nothing.
var scriptInterpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true,
	"python": true, "python2": true, "python3": true, "perl": true, "ruby": true,
	"node": true, "php": true, "pwsh": true, "powershell": true, "cmd": true,
}

// scriptExtensions are the endings that make a first word path-like on their
// own: a bare "run.sh" still names a script.
var scriptExtensions = map[string]bool{
	".sh": true, ".py": true, ".pl": true, ".rb": true, ".js": true,
	".ps1": true, ".bat": true, ".cmd": true, ".exe": true,
}

// localScriptContent reads the script a command-like call would execute
// directly: either the first word is a known interpreter with a positional
// file argument, or the first word itself is path-like and names the file.
// The file must resolve inside the call's workspace, lexically and through
// symlinks; the first 16 KiB are judged. ok is false when the call names no
// readable workspace script — the fence then judges the command text only
// and does not claim coverage of the file.
func localScriptContent(ctx context.Context, text string) (string, bool) {
	workDir := operation.InvocationFromContext(ctx).WorkDir
	if workDir == "" {
		return "", false
	}
	candidate, ok := executedScriptPath(text)
	if !ok {
		return "", false
	}
	resolved, ok := workspaceFile(workDir, candidate)
	if !ok {
		return "", false
	}
	file, err := os.Open(resolved)
	if err != nil {
		return "", false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxScriptRead))
	if err != nil || len(data) == 0 {
		return "", false
	}
	return string(data), true
}

// executedScriptPath extracts the candidate script path from one command
// text. Form one: the first word is a known interpreter and the first
// non-flag argument names the file. Form two: the first word itself is
// path-like (a path separator, a drive letter, or a script ending) and names
// the file. A privilege wrapper in front is stepped over first: it runs the
// same script.
func executedScriptPath(text string) (string, bool) {
	fields := skipPrivilegeWrappers(strings.Fields(text))
	if len(fields) == 0 {
		return "", false
	}
	first := unquoteWord(fields[0])
	if scriptInterpreters[strings.ToLower(filepath.Base(first))] {
		for _, field := range fields[1:] {
			if strings.HasPrefix(field, "-") {
				continue
			}
			return unquoteWord(field), true
		}
		return "", false
	}
	if strings.Contains(first, "/") || isDrivePath(first) || scriptExtensions[strings.ToLower(filepath.Ext(first))] {
		return first, true
	}
	return "", false
}

// privilegeWrappers run the command that follows them unchanged, so a script
// behind one is still executed. wrapperFlagsWithValue are their options that
// consume the following word.
var privilegeWrappers = map[string]bool{"sudo": true, "doas": true}

var wrapperFlagsWithValue = map[string]bool{
	"-u": true, "-g": true, "-p": true, "-c": true, "-C": true, "-D": true,
	"-r": true, "-R": true, "-t": true, "-T": true, "-h": true,
}

// skipPrivilegeWrappers drops leading sudo/doas words and their options.
func skipPrivilegeWrappers(fields []string) []string {
	for len(fields) > 0 && privilegeWrappers[strings.ToLower(filepath.Base(unquoteWord(fields[0])))] {
		fields = fields[1:]
		for len(fields) > 0 && strings.HasPrefix(fields[0], "-") {
			flag := fields[0]
			fields = fields[1:]
			if wrapperFlagsWithValue[flag] && len(fields) > 0 {
				fields = fields[1:]
			}
		}
	}
	return fields
}

// isDrivePath reports the Windows drive-letter form (C:\... or C:/...).
func isDrivePath(word string) bool {
	if len(word) < 3 || word[1] != ':' {
		return false
	}
	c := word[0]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// unquoteWord strips one matching pair of surrounding quotes from a shell
// word — the only quote handling the path extraction does; anything fancier
// resolves to a path the workspace check refuses, which is an honest miss.
func unquoteWord(word string) string {
	if len(word) >= 2 {
		if q := word[0]; q == '\'' || q == '"' {
			if word[len(word)-1] == q {
				return word[1 : len(word)-1]
			}
		}
	}
	return word
}

// workspaceFile resolves one candidate path against the workspace root: a
// relative path joins the root, an absolute one must already be inside it,
// and any symlink-resolved location that escapes the root is not read. ok is
// false for everything outside — the fence does not claim coverage it cannot
// verify.
func workspaceFile(root, candidate string) (string, bool) {
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	path := candidate
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	if !within(root, path) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	if !within(rootReal, resolved) {
		return "", false
	}
	return resolved, true
}

// within reports whether path is root itself or lexically below it.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// commandFenceReason renders one command-fence verdict as the decision
// reason: a hit names its rule with the rule= token (the control plane's
// documented parse convention), a default miss carries no rule token but its
// verdict text already names the refused targets with target= tokens.
func commandFenceReason(verdict scoperules.Verdict) string {
	if verdict.RuleID != "" {
		return "rule=" + verdict.RuleID + " " + verdict.Reason
	}
	return verdict.Reason
}

// redLine enforces one instance-fence row: a deny refuses here, a review
// meets the judge before its hold on the ordinary approval lifecycle. The
// bound guardrail runtime owns the pending queue; without it the hold
// cannot happen, so the fence fails closed. marker tags a hit that came
// from a script's content.
func (e *Extension) redLine(ctx context.Context, ev toolhooks.CallEvent, rule globalfence.CommandRule, marker string) (toolhooks.Admission, error) {
	reason := "global." + rule.ID
	if rule.Desc != "" {
		reason += "（" + rule.Desc + "）"
	}
	reason += marker
	if rule.Action == globalfence.ActionDeny {
		e.emitDecision(ctx, &guardrailext.Decision{Action: guardrailext.Action_ACTION_BLOCK, Reason: reason}, ev)
		return denied(reason), nil
	}
	return e.reviewRow(ctx, ev, reason)
}

// denied builds the admission denial the guardrail journal already uses.
func denied(reason string) toolhooks.Admission {
	return toolhooks.Admission{Deny: fmt.Errorf("%w: %s", operation.ErrDenied, reason)}
}

// emitDecision publishes one decision event in the guardrail journal shape
// (the emitter stays "guardrail" so the control plane renders fence rows
// exactly like admission rows).
func (e *Extension) emitDecision(ctx context.Context, decision protobuf.Message, ev toolhooks.CallEvent) {
	invocation := operation.InvocationFromContext(ctx)
	encoded, err := anypb.New(decision)
	if err != nil {
		return
	}
	event := &aop.Event{
		SessionId: invocation.SessionID, TurnId: invocation.TurnID, Emitter: "guardrail",
		Payload: &aop.Event_Extension{Extension: encoded},
	}
	if ev.Operation != nil {
		if ref, err := anypb.New(ev.Operation); err == nil {
			event.Extensions = append(event.Extensions, ref)
		}
	}
	e.stream.Publish(event)
}

// commandLikeCall reports whether a tool call IS a command — its arguments
// are a bare command string, or an object carrying one of the documented
// command fields under the encoding/json key-matching rules (fork patch 35).
// Everything else is a different shape of work: a write tool whose content
// quotes a blocked command is a document.
func commandLikeCall(call *aop.ToolCall) bool {
	if call == nil {
		return false
	}
	_, ok := commandField(call.GetArguments().GetData())
	return ok
}
