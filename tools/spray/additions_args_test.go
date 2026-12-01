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

// --append is a file flag (spray's AppendFile), not a rule name. A file named
// after a built-in rule must stay the resolved path; restoring the bare name
// would make LoadFileToSlice read a rule instead of the file. This is the
// same class as the -f common regression, on the flag set the rule-name
// preserve used to cover.
func TestSprayAppendFlagStaysAFile(t *testing.T) {
	if err := spraypkg.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates: %v", err)
	}
	if _, ok := spraypkg.Rules["filebak"]; !ok {
		t.Fatal("the built-in filebak rule is missing")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "filebak")
	if err := os.WriteFile(file, []byte("word\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := captureSprayArgs(t, dir, "--append", "filebak")
	if value, ok := flagValue(got, "--append"); !ok || value != file {
		t.Fatalf("spray --append = %q (found=%v); want the resolved file %q", value, ok, file)
	}
}

// A name is only a name when it is written bare. ./name and an absolute path
// are explicit files and stay paths even when the bare value is a known
// dictionary or rule name.
func TestSprayNameFlagsKeepExplicitPaths(t *testing.T) {
	spraypkg.AddInstanceDict("hotdict", []string{"hot-word"})
	t.Cleanup(func() { spraypkg.RemoveInstanceDict("hotdict") })
	spraypkg.AddInstanceRule("hotrule", "$h")
	t.Cleanup(func() { spraypkg.RemoveInstanceRule("hotrule") })

	dir := t.TempDir()
	for _, tc := range []struct {
		flag  string
		value string
		want  string
	}{
		{"-d", "./hotdict", filepath.Join(dir, "hotdict")},
		{"-d", "/abs/hotdict", "/abs/hotdict"},
		{"-r", "./hotrule", filepath.Join(dir, "hotrule")},
		{"-r", "/abs/hotrule", "/abs/hotrule"},
	} {
		got := captureSprayArgs(t, dir, tc.flag, tc.value)
		if value, ok := flagValue(got, tc.flag); !ok || value != tc.want {
			t.Fatalf("spray %s %s = %q (found=%v); want the explicit path %q", tc.flag, tc.value, value, ok, tc.want)
		}
	}
}
