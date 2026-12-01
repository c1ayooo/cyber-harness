package spray

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	coretool "github.com/chainreactors/cyber/core/tool"
	spraycore "github.com/chainreactors/spray/core"
	spraypkg "github.com/chainreactors/spray/pkg"
)

func captureSprayArgs(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	old := runSprayArgs
	var captured []string
	runSprayArgs = func(_ context.Context, got []string, _ spraycore.RunOptions) error {
		captured = append([]string(nil), got...)
		return nil
	}
	t.Cleanup(func() { runSprayArgs = old })

	cmd := New(nil)
	var out bytes.Buffer
	if _, err := cmd.Run(context.Background(), &coretool.Execution{
		Args: args, Dir: dir, Stdout: &out, Stderr: &out,
	}); err != nil {
		t.Fatalf("spray Run: %v", err)
	}
	return captured
}

func flagValue(args []string, flag string) (string, bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1], true
		}
		if len(args[i]) > len(flag) && args[i][:len(flag)+1] == flag+"=" {
			return args[i][len(flag)+1:], true
		}
	}
	return "", false
}

// The dictionary-name predicate belongs to -d/--dict only. A file flag such as
// -f must keep the resolved path even when the file's name equals a built-in
// dictionary name; restoring it would silently load the dictionary instead.
func TestSprayFileFlagIsNotTreatedAsADictionaryName(t *testing.T) {
	if err := spraypkg.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates: %v", err)
	}
	if _, ok := spraypkg.Dicts["common"]; !ok {
		t.Fatal("the built-in common dictionary is missing")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "common")
	if err := os.WriteFile(file, []byte("file-word\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := captureSprayArgs(t, dir, "-f", "common")
	if value, ok := flagValue(got, "-f"); !ok || value != file {
		t.Fatalf("spray -f = %q (found=%v); want the resolved file %q", value, ok, file)
	}
}

// Rule names are names too: -r/--append-rule keep a value that the spray rule
// table knows; a file path is still resolved.
func TestSprayRuleFlagsKeepRuleNames(t *testing.T) {
	if err := spraypkg.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates: %v", err)
	}
	spraypkg.AddInstanceRule("hotrule", "$h")
	t.Cleanup(func() { spraypkg.RemoveInstanceRule("hotrule") })

	for _, flag := range []string{"-r", "--rules", "-R", "--append-rule"} {
		got := captureSprayArgs(t, t.TempDir(), flag, "hotrule")
		if value, ok := flagValue(got, flag); !ok || value != "hotrule" {
			t.Fatalf("spray %s = %q (found=%v); want the rule name", flag, value, ok)
		}
	}
}

// The dictionary flags themselves keep their names.
func TestSprayDictionaryFlagKeepsDictionaryName(t *testing.T) {
	spraypkg.AddInstanceDict("hotdict", []string{"hot-word"})
	t.Cleanup(func() { spraypkg.RemoveInstanceDict("hotdict") })

	got := captureSprayArgs(t, t.TempDir(), "-d", "hotdict")
	if value, ok := flagValue(got, "-d"); !ok || value != "hotdict" {
		t.Fatalf("spray -d = %q (found=%v); want the dictionary name", value, ok)
	}
}
