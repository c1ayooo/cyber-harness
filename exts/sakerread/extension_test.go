package sakerread

import (
	"context"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/core/extension"
	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/cyber/pkg/harness"
)

// The extension must mount through the ordinary tool registry used by agent
// sessions, not just expose constructors in the package.
func TestExtensionRegistersTheSixTools(t *testing.T) {
	h, err := harness.New(harness.Config{
		Base:       harness.BaseConfig{Directory: t.TempDir()},
		Extensions: []extension.Extension{New()},
	})
	if err != nil {
		t.Fatalf("construct harness: %v", err)
	}
	t.Cleanup(func() { _ = h.Close(context.Background()) })
	if err := h.Load(t.Context()); err != nil {
		t.Fatalf("load harness: %v", err)
	}
	executor, err := h.Tools()
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	registered := make(map[string]bool)
	for _, definition := range executor.ToolDefinitions() {
		registered[definition.Name] = true
	}
	for _, name := range readToolNames {
		if !registered[name] {
			t.Errorf("tool registry is missing %s", name)
		}
	}

	// A plain (non-Saker) tool call keeps the tool but fails with the explicit
	// environment error rather than running a guessed binary.
	result, err := executor.ExecuteTool(context.Background(), focusToolName, `{}`)
	if err != nil {
		t.Fatalf("ExecuteTool returned error: %v", err)
	}
	if result == nil || !result.IsError {
		t.Fatalf("missing Saker environment was not an error: %#v", result)
	}
	if text := coretool.ResultText(result); !strings.Contains(text, "没有 Saker 只读环境") {
		t.Fatalf("unexpected error text: %q", text)
	}
}
