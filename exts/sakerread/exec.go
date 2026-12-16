package sakerread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/operation"
	coretool "github.com/chainreactors/cyber/core/tool"
)

const (
	// defaultTimeout bounds one read verb. The CLI's own HTTP timeout is 30s
	// and its output is capped (16 KiB, wake 32 KiB), so a CLI process that
	// outlives 60s is not going to answer; kill it instead of holding the turn.
	defaultTimeout = 60 * time.Second

	// toolEnvBinKey is the per-turn variable the Saker session supplies with the
	// absolute path of the saker executable. The host process environment is
	// deliberately not consulted for it: a non-Saker session must get the
	// explicit "no Saker environment" error rather than run an unrelated binary.
	toolEnvBinKey = "SAKER_BIN"
)

// commandRequest is one resolved CLI invocation: the executable and flags built
// from the tool arguments, plus the per-turn environment and workspace. It
// carries no secret of its own; the environment is only handed to the child.
type commandRequest struct {
	path string
	args []string
	env  []string
	dir  string
}

// processResult keeps the CLI's two streams and how the process ended. exitCode
// is meaningful only when startErr is nil; a non-zero exit may follow a partial
// stdout and/or stderr, and both are kept for the model.
type processResult struct {
	stdout   string
	stderr   string
	exitCode int
	startErr error
}

// commandRunner is the replaceable process boundary. Production uses
// defaultCommandRunner (exec.CommandContext); tests substitute it to observe
// the exact argv, environment and directory without launching Saker.
type commandRunner func(context.Context, commandRequest) processResult

// defaultCommandRunner runs the real Saker read verb under the turn context.
// Per-turn ToolEnv is layered over os.Environ and handed to the child only; it
// is never logged, copied into the result, or written back to the process.
func defaultCommandRunner(ctx context.Context, req commandRequest) processResult {
	cmd := exec.CommandContext(ctx, req.path, req.args...)
	cmd.Env = req.env
	cmd.Dir = req.dir
	// Read verbs never read stdin; leaving it nil gives the child an empty
	// stream instead of the host's, so a stuck read cannot wait on the turn.
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := processResult{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		return result
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.exitCode = exitErr.ExitCode()
		return result
	}
	// Anything that is not an exit status (missing binary, permission, invalid
	// working directory) is a start failure: there is no CLI error text.
	result.startErr = err
	return result
}

// executor holds the process boundary and the per-call deadline. It is
// stateless between calls, so one instance can serve concurrent tool calls.
type executor struct {
	run     commandRunner
	timeout time.Duration
}

func newExecutor(run commandRunner, timeout time.Duration) *executor {
	if run == nil {
		run = defaultCommandRunner
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &executor{run: run, timeout: timeout}
}

// execute resolves the Saker environment for this turn and runs one read verb.
// The bin path comes from the per-turn ToolEnv only. On failure the returned
// text carries the exit status and the CLI's stderr (and stdout when non-empty)
// so the failure cause survives; nothing from the environment is echoed.
func (e *executor) execute(ctx context.Context, tool, verb string, flags []string) *aop.ToolResult {
	if ctx == nil {
		ctx = context.Background()
	}
	perTurn := operation.ToolEnvFromContext(ctx)
	bin := toolEnvValue(perTurn, toolEnvBinKey)
	if bin == "" {
		return coretool.ErrorResult(fmt.Sprintf(
			"%s 无法执行：当前会话没有 Saker 只读环境（%s 未设置或为空）。本工具只在 Saker 会话中可用；非 Saker 会话请改用已有 CLI 兜底。本次未读取任何数据。\n",
			tool, toolEnvBinKey))
	}
	request := commandRequest{
		path: bin,
		args: append([]string{verb}, flags...),
		env:  mergedEnvironment(os.Environ(), perTurn),
		dir:  operation.WorkDirFromContext(ctx, ""),
	}
	runCtx := ctx
	if e.timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, e.timeout)
		defer cancel()
	}
	result := e.run(runCtx, request)
	return e.interpret(ctx, runCtx, tool, result)
}

// interpret turns the process outcome into the model-visible result. Context
// cancellation and the per-call deadline are checked before the exit status:
// exec.CommandContext kills the child when either fires, and the resulting
// non-zero exit status is not a CLI answer.
func (e *executor) interpret(parent, runCtx context.Context, tool string, result processResult) *aop.ToolResult {
	if err := parent.Err(); err != nil {
		return failureResult(tool, "执行未完成："+contextFailureLabel(err)+"。", result)
	}
	if err := runCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return failureResult(tool, fmt.Sprintf("执行超时（%s），已终止 CLI 进程，本次读取未完成。", e.timeout), result)
		}
		return failureResult(tool, "执行已取消（context canceled），本次读取未完成。", result)
	}
	if result.startErr != nil {
		return coretool.ErrorResult(fmt.Sprintf("%s 无法启动 Saker 只读 CLI：%v。本次未读取任何数据。\n", tool, result.startErr))
	}
	if result.exitCode != 0 {
		return failureResult(tool, fmt.Sprintf("执行失败（exit code %d）。", result.exitCode), result)
	}
	return coretool.TextResult(result.stdout)
}

func contextFailureLabel(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "上下文已到期（context deadline exceeded）"
	case errors.Is(err, context.Canceled):
		return "已取消（context canceled）"
	default:
		return "已中断（" + err.Error() + "）"
	}
}

// failureResult keeps the CLI's own error text. The headline says what went
// wrong; stderr and (when non-empty) stdout are appended verbatim so an
// `error=…` line or a partial `truncated=…` trailer is not lost. A silent
// non-zero exit still returns an error because the exit code is in the
// headline.
func failureResult(tool, headline string, result processResult) *aop.ToolResult {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", tool, headline)
	appendStream(&b, "stderr", result.stderr)
	appendStream(&b, "stdout", result.stdout)
	if strings.TrimSpace(result.stderr) == "" && strings.TrimSpace(result.stdout) == "" {
		b.WriteString("CLI 没有输出。\n")
	}
	return coretool.ErrorResult(b.String())
}

func appendStream(b *strings.Builder, name, text string) {
	text = strings.TrimRight(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	fmt.Fprintf(b, "%s:\n%s\n", name, text)
}

// toolEnvValue returns the last value for key in a KEY=VALUE list, trimmed.
// Later entries win, matching how os/exec resolves duplicate names when the
// child is started; an explicit empty value clears an earlier one.
func toolEnvValue(env []string, key string) string {
	value := ""
	for _, item := range env {
		name, val, ok := strings.Cut(item, "=")
		if !ok || name != key {
			continue
		}
		value = val
	}
	return strings.TrimSpace(value)
}

// mergedEnvironment returns os.Environ with per-turn ToolEnv layered on top
// (same-name keys replaced), sorted for a deterministic child environment. It
// copies what it needs and never mutates either input. Windows environment
// names are case-insensitive, so PATH and Path are the same key there.
func mergedEnvironment(ambient, perTurn []string) []string {
	type binding struct{ key, value string }
	bindings := make(map[string]binding, len(ambient)+len(perTurn))
	canonical := func(key string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(key)
		}
		return key
	}
	add := func(items []string) {
		for _, item := range items {
			key, value, ok := strings.Cut(item, "=")
			if !ok || key == "" {
				continue
			}
			bindings[canonical(key)] = binding{key: key, value: value}
		}
	}
	add(ambient)
	add(perTurn)
	keys := make([]string, 0, len(bindings))
	for key := range bindings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		item := bindings[key]
		out = append(out, item.key+"="+item.value)
	}
	return out
}
