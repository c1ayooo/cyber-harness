package tool

import (
	"context"
	"testing"
)

// The marker is the only thing that tells an operator's direct command from a
// model tool call, and only this process can set it: a bare context, a nil
// context and a context carrying an unrelated value all read as "not the
// operator".
func TestOperatorCommandMarker(t *testing.T) {
	if IsOperatorCommand(context.Background()) {
		t.Fatal("a bare context reads as an operator command")
	}
	// A nil parent is the case under test; staticcheck flags the nil literal.
	var nilContext context.Context
	if IsOperatorCommand(nilContext) {
		t.Fatal("a nil context reads as an operator command")
	}
	type otherKey struct{}
	other := context.WithValue(context.Background(), otherKey{}, true)
	if IsOperatorCommand(other) {
		t.Fatal("an unrelated context value reads as the operator marker")
	}
	marked := WithOperatorCommand(context.Background())
	if !IsOperatorCommand(marked) {
		t.Fatal("a marked context does not read as an operator command")
	}
	// A derived context inherits the marker, like any other value.
	if !IsOperatorCommand(context.WithValue(marked, otherKey{}, true)) {
		t.Fatal("a context derived from a marked one lost the marker")
	}
}
