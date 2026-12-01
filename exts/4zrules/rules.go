// Package rules is the rule hot-reload brick (4zrcin docs/rules.md). It watches a
// directory of instance rules and adds what changed to the scanner's live
// engines, so a node picks up new fingerprints, POCs and dictionaries on the next tool call
// instead of on the next start.
//
// The engines are mutated in place and carry no lock of their own, so a
// change is applied only while no scan is in flight: tool.started records a
// native scan call by id and tool.completed releases it; command.started and
// command.completed do the same for scan-like pseudo-commands, so a scan
// started through bash (or the command channel) is counted too. The executor
// pairs the two (Completed is emitted from a defer that covers every exit), so
// the count cannot leak, and a call the fence denied never counts because it
// never started. What the sdk cannot apply in place is reported, never guessed:
// AddPocs appends, so a rewritten POC and a removed file take effect after a
// node restart and the state file says so.
package rules

import (
	"context"
	"sync"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/resource"
	"github.com/chainreactors/cyber/core/telemetry"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	rulesconfig "github.com/chainreactors/cyber/exts/4zrules/config"
	cfg "github.com/chainreactors/cyber/pkg/config"
	"github.com/chainreactors/cyber/tools/scan/engine"
)

const (
	// source names the brick's hook subscriptions.
	source = "4zrules"
	// checkInterval is how often an idle node looks for a change, so a rule
	// saved while nothing runs is applied without waiting for the next call.
	checkInterval = time.Second
)

// scanCommands are the scan-like calls that read the shared engines. The same
// set covers model tool calls and command-registry executions: a scan-like
// pseudo-command started through bash (or the command channel) counts exactly
// like a native call.
var scanCommands = map[string]bool{
	"gogo": true, "neutron": true, "scan": true, "spray": true, "zombie": true, "proton": true,
}

// Extension is the rule hot-reload brick.
type Extension struct {
	config rulesconfig.Config

	mu       sync.Mutex
	logger   telemetry.Logger
	set      *engine.Set
	subs     []*hooks.Subscription
	inflight map[string]struct{}
	applied  map[string]fileRecord
	// signature is the directory state the records describe. known is false
	// until the first apply, so an empty library is reported at load instead
	// of looking unchanged.
	signature string
	known     bool
	// builtin counts what the node started with, before any instance rule.
	builtin Counts
	pending bool
	errText string
	updated time.Time
	stop    chan struct{}
	done    chan struct{}
	// handoffs holds the consumers that did not take the last change, keyed
	// by engine: gogo_fingers, gogo_pocs, zombie.
	handoffs map[string]HandoffState
	// handoffRetryAt gates the next retry of a failed hand-off; the delay
	// starts at handoffRetryInterval and doubles on every failed retry.
	handoffRetryAt    time.Time
	handoffRetryDelay time.Duration
}

var _ extension.Extension = (*Extension)(nil)

// New builds the brick without loading it. An empty directory leaves it inert.
func New(config rulesconfig.Config) *Extension {
	return &Extension{
		config:   config,
		inflight: make(map[string]struct{}),
		applied:  make(map[string]fileRecord),
		handoffs: make(map[string]HandoffState),
	}
}

// Declare registers the rule directory section.
func Declare(resources *resource.Registry) error {
	_, err := resource.Add[cfg.Section](resources, rulesconfig.Section())
	return err
}

// Load borrows the live engine set and starts watching. Without a directory
// the brick is inert: it borrows nothing and subscribes to nothing, so a node
// that was not given a directory is exactly as it was.
func (e *Extension) Load(scope *extension.Scope) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	// The command surface is available even when no directory is configured:
	// it answers "not configured" instead of the node failing to assemble.
	if err := extension.Provide[Runtime](scope, e); err != nil {
		return err
	}
	if err := extension.Provide[Sync](scope, e); err != nil {
		return err
	}
	if e.config.Dir == "" {
		return nil
	}
	if err := scope.Init().Err(); err != nil {
		return err
	}
	logger, err := extension.Use[telemetry.Logger](scope)
	if err != nil {
		return err
	}
	set, err := extension.Use[*engine.Set](scope)
	if err != nil {
		return err
	}
	registry, err := extension.Use[*hooks.Registry](scope)
	if err != nil {
		return err
	}
	e.logger, e.set = logger, set
	if e.ready() {
		e.builtin = Counts{Fingers: set.Fingers.Count(), Pocs: len(set.Neutron.Get())}
		e.writeBuiltins()
	}
	// Nothing can be in flight while the extensions load, so the directory is
	// applied here and a restarted node starts from what is on disk.
	e.refreshLocked(scope.Init())
	e.subs = append(e.subs,
		toolhooks.Started.On(registry, source, e.scanStarted),
		toolhooks.Completed.On(registry, source, e.scanCompleted),
		toolhooks.CommandStarted.On(registry, source, e.commandStarted),
		toolhooks.CommandCompleted.On(registry, source, e.commandCompleted),
	)
	e.stop, e.done = make(chan struct{}), make(chan struct{})
	go e.watch(scope.Lifetime(), e.stop, e.done)
	return nil
}

// scanStarted runs before a scan call reads the engines. The change is
// applied first and the call is recorded after it: the call that is about to
// run must see the change, and must not run while a later one is applied.
func (e *Extension) scanStarted(ctx context.Context, event toolhooks.CallEvent) (struct{}, error) {
	if !busy(event.Call) {
		return struct{}{}, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLocked(ctx)
	e.inflight[event.Call.Id] = struct{}{}
	return struct{}{}, nil
}

// scanCompleted runs after a scan call has left the engines. What waited for
// this call is applied as soon as it has gone.
func (e *Extension) scanCompleted(ctx context.Context, event toolhooks.Completion) (struct{}, error) {
	if !busy(event.Call) {
		return struct{}{}, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.inflight, event.Call.Id)
	e.refreshLocked(ctx)
	return struct{}{}, nil
}

// busy reports whether a native tool call reads the engines.
func busy(call *aop.ToolCall) bool {
	return call != nil && scanCommands[call.Name]
}

// commandStarted runs before a scan-like command reads the engines. A change
// waiting at that moment is applied first, the same way the tool-call hook
// does it; the command is then counted until commandCompleted.
func (e *Extension) commandStarted(ctx context.Context, event toolhooks.CommandEvent) (struct{}, error) {
	if !scanCommands[event.Name] {
		return struct{}{}, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLocked(ctx)
	e.inflight[commandKey(event)] = struct{}{}
	return struct{}{}, nil
}

// commandCompleted releases a scan-like command and applies what arrived while
// it ran.
func (e *Extension) commandCompleted(ctx context.Context, event toolhooks.CommandCompletion) (struct{}, error) {
	if !scanCommands[event.Command.Name] {
		return struct{}{}, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.inflight, commandKey(event.Command))
	e.refreshLocked(ctx)
	return struct{}{}, nil
}

// commandKey pairs a command's start and completion; the registry's operation
// id is the stable identity, with the call id and the name as fallbacks.
func commandKey(event toolhooks.CommandEvent) string {
	if id := event.Operation.GetOperationId(); id != "" {
		return "command:" + id
	}
	if id := event.Operation.GetCallId(); id != "" {
		return "command:" + id
	}
	return "command:" + event.Name
}

// watch looks for a change while the node is idle.
func (e *Extension) watch(lifetime context.Context, stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-lifetime.Done():
			return
		case <-stop:
			return
		case <-ticker.C:
			e.mu.Lock()
			e.refreshLocked(context.Background())
			e.mu.Unlock()
		}
	}
}

// Close releases the hook subscriptions and stops watching.
func (e *Extension) Close(ctx context.Context) error {
	e.mu.Lock()
	for _, sub := range e.subs {
		_ = sub.Close(context.WithoutCancel(ctx))
	}
	e.subs = nil
	var done chan struct{}
	if e.stop != nil {
		close(e.stop)
		e.stop = nil
		done = e.done
	}
	e.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
