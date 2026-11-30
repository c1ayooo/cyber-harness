package tool

import (
	"context"
	"testing"
)

func TestOperatorCommandMarker(t *testing.T) {
	if IsOperatorCommand(context.Background()) {
		t.Fatal("a bare context is marked as operator-issued")
	}
	if IsOperatorCommand(nil) {
		t.Fatal("a nil context is marked as operator-issued")
	}
	ctx := WithOperatorCommand(context.Background())
	if !IsOperatorCommand(ctx) {
		t.Fatal("marked context did not report the operator marker")
	}
	if !IsOperatorCommand(context.WithoutCancel(ctx)) {
		t.Fatal("WithoutCancel dropped the marker")
	}
}
