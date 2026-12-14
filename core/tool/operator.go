package tool

import "context"

// OperatorCommand marks an execution that entered through the operator's
// direct command channel rather than a model tool call. The command registry
// deliberately has no caller-role field; a command that must never be
// reachable from model bash (for example a request that the control plane
// already checked for scope) checks this structural marker instead of a
// session title or any other caller-supplied string.
//
// The marker is a private context key: only code in this process can set it,
// and model tool calls never pass through the direct command channel.
type operatorCommandKey struct{}

// WithOperatorCommand marks ctx as an operator direct-command execution. A
// nil context is a programming error, as with the standard context package.
func WithOperatorCommand(ctx context.Context) context.Context {
	return context.WithValue(ctx, operatorCommandKey{}, true)
}

// IsOperatorCommand reports whether ctx came from the operator's direct
// command channel. A model tool call always returns false.
func IsOperatorCommand(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(operatorCommandKey{}).(bool)
	return marked
}
