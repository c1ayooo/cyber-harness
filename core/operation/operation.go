// Package operation owns execution identity and cooperative cancellation.
// It is intentionally independent from agents, concrete tools, observation
// extensions and resource managers.
package operation

import (
	"context"
	"errors"

	aop "github.com/chainreactors/cyber/aop"
	operationpb "github.com/chainreactors/cyber/aop/operation"
	"google.golang.org/protobuf/types/known/anypb"
)

var (
	ErrDenied      = errors.New("operation denied")
	ErrStartFailed = errors.New("operation start failed")
	ErrPanicked    = errors.New("operation panicked")
)

type panicError struct {
	kind string
	name string
}

func (e panicError) Error() string { return e.kind + " " + e.name + " failed unexpectedly" }
func (e panicError) Unwrap() error { return ErrPanicked }

// PanicError exposes a stable failure without leaking the recovered value or
// stack. The boundary logs those diagnostics privately before returning it.
func PanicError(kind, name string) error { return panicError{kind: kind, name: name} }

type invocationKey struct{}
type operationKey struct{}

// Invocation carries caller-owned correlation that must never become model or
// protocol arguments. Empty SessionID and TurnID are valid for direct calls.
type Invocation struct {
	WorkDir   string
	CallID    string
	SessionID string
	TurnID    string
	Emitter   string
	Progress  func([]byte)
}

func ContextWithInvocation(ctx context.Context, invocation Invocation) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, invocationKey{}, invocation)
}

func InvocationFromContext(ctx context.Context) Invocation {
	if ctx == nil {
		return Invocation{}
	}
	invocation, _ := ctx.Value(invocationKey{}).(Invocation)
	return invocation
}

func WorkDirFromContext(ctx context.Context, fallback string) string {
	if workDir := InvocationFromContext(ctx).WorkDir; workDir != "" {
		return workDir
	}
	return fallback
}

type toolEnvKey struct{}

// ContextWithToolEnv attaches the environment a control plane wants every tool
// subprocess of this turn to inherit, as an explicit list of KEY=VALUE. It is a
// separate context value rather than an Invocation field because tool
// boundaries rebuild Invocation for their own correlation and must not drop the
// environment on the way. Empty is a no-op: a turn without it inherits nothing
// extra, so a previous turn's values can never bleed into this one.
func ContextWithToolEnv(ctx context.Context, env []string) context.Context {
	if ctx == nil || len(env) == 0 {
		return ctx
	}
	return context.WithValue(ctx, toolEnvKey{}, env)
}

// ToolEnvFromContext returns the per-turn tool environment, or nil.
func ToolEnvFromContext(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	env, _ := ctx.Value(toolEnvKey{}).([]string)
	return env
}

type turnExtensionsKey struct{}

// ContextWithTurnExtensions attaches the extensions a control plane sent on
// this turn's request, so a node extension can read per-turn control-plane
// state at a boundary it already owns (tool.before, for one). It is the same
// hand-off the per-turn tool environment uses, for the same reason: tool
// boundaries rebuild Invocation and must not drop the value on the way. Empty
// is a no-op — a turn that sent none inherits nothing, so a previous turn's
// extensions can never bleed into this one. Only extension code in this
// process reads it; no tool subprocess is given it.
func ContextWithTurnExtensions(ctx context.Context, extensions []*anypb.Any) context.Context {
	if ctx == nil || len(extensions) == 0 {
		return ctx
	}
	return context.WithValue(ctx, turnExtensionsKey{}, extensions)
}

// TurnExtensionsFromContext returns the current turn's control-plane
// extensions, or nil for a turn that sent none.
func TurnExtensionsFromContext(ctx context.Context) []*anypb.Any {
	if ctx == nil {
		return nil
	}
	extensions, _ := ctx.Value(turnExtensionsKey{}).([]*anypb.Any)
	return extensions
}

// Info identifies one real operation. ResourceID addresses a concrete native
// resource such as a retained PTY session and is distinct from OperationID.
type Info struct {
	OperationID       string
	ParentOperationID string
	ResourceID        string
	Kind              string
	Name              string
	Invocation        Invocation
}

type control struct {
	info   Info
	cancel context.CancelCauseFunc
}

func FromContext(ctx context.Context) Info {
	if ctx != nil {
		if current, ok := ctx.Value(operationKey{}).(control); ok {
			return current.info
		}
	}
	return Info{Invocation: InvocationFromContext(ctx)}
}

// Begin creates a child operation and a cooperative cancellation scope. The
// caller finishes it when the real execution boundary ends; resources retain
// ownership of OS processes, files and network flows.
func Begin(ctx context.Context, kind, name string) (context.Context, context.CancelCauseFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	parent := FromContext(ctx)
	call, cancel := context.WithCancelCause(ctx)
	info := Info{
		OperationID: aop.EnvelopeID(), ParentOperationID: parent.OperationID,
		Kind: kind, Name: name, Invocation: InvocationFromContext(ctx),
	}
	return context.WithValue(call, operationKey{}, control{info: info, cancel: cancel}), cancel
}

// ContextWithResource returns a context whose operation points at the native
// resource created for it without changing the local cancellation handle.
func ContextWithResource(ctx context.Context, resourceID string) context.Context {
	if ctx == nil {
		return context.Background()
	}
	current, ok := ctx.Value(operationKey{}).(control)
	if !ok {
		return ctx
	}
	current.info.ResourceID = resourceID
	return context.WithValue(ctx, operationKey{}, current)
}

// RequestCancel signals only the nearest managed operation. The actual owner
// performs resource-specific cancellation after hook callbacks return.
func RequestCancel(ctx context.Context, cause error) bool {
	if ctx == nil {
		return false
	}
	current, ok := ctx.Value(operationKey{}).(control)
	if !ok || current.cancel == nil {
		return false
	}
	current.cancel(cause)
	return true
}

// Correlation snapshots transport-safe operation identity. It never exposes the
// local cancel handle and never guesses a newer invocation for old activity.
func Correlation(ctx context.Context) *operationpb.Ref {
	current := FromContext(ctx)
	correlation := operationpb.Correlation_CORRELATION_UNATTRIBUTED
	if current.OperationID != "" || current.Invocation.CallID != "" {
		correlation = operationpb.Correlation_CORRELATION_EXPLICIT
	}
	return &operationpb.Ref{
		CallId: current.Invocation.CallID, OperationId: current.OperationID,
		ParentOperationId: current.ParentOperationID, ResourceId: current.ResourceID,
		Correlation: correlation,
	}
}
