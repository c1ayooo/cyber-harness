package scan

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	coretool "github.com/chainreactors/cyber/core/tool"
	spraypkg "github.com/chainreactors/spray/pkg"
)

func captureScanArgs(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	old := executeScan
	var captured []string
	executeScan = func(_ *Command, _ context.Context, got []string, _ io.Writer) (string, error) {
		captured = append([]string(nil), got...)
		return "", nil
	}
	t.Cleanup(func() { executeScan = old })

	cmd := New(nil)
	var out bytes.Buffer
	if _, err := cmd.Run(context.Background(), &coretool.Execution{
		Args: args, Dir: dir, Stdout: &out, Stderr: &out,
	}); err != nil {
		t.Fatalf("scan Run: %v", err)
	}
	return captured
}

func scanFlagValue(args []string, flag string) (string, bool) {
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

// --file is a file path; a file named like a dictionary must stay the path.
func TestScanFileFlagIsNotTreatedAsADictionaryName(t *testing.T) {
	if err := spraypkg.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates: %v", err)
	}
	if _, ok := spraypkg.Dicts["common"]; !ok {
		t.Fatal("the built-in common dictionary is missing")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "common")
	if err := os.WriteFile(file, []byte("list-entry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := captureScanArgs(t, dir, "--file", "common")
	if value, ok := scanFlagValue(got, "--file"); !ok || value != file {
		t.Fatalf("scan --file = %q (found=%v); want the resolved file %q", value, ok, file)
	}
}

// --rule is a rule name when the spray rule table knows it.
func TestScanRuleFlagKeepsRuleName(t *testing.T) {
	if err := spraypkg.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates: %v", err)
	}
	spraypkg.AddInstanceRule("hotrule", "$h")
	t.Cleanup(func() { spraypkg.RemoveInstanceRule("hotrule") })

	got := captureScanArgs(t, t.TempDir(), "--rule", "hotrule")
	if value, ok := scanFlagValue(got, "--rule"); !ok || value != "hotrule" {
		t.Fatalf("scan --rule = %q (found=%v); want the rule name", value, ok)
	}
}

// --dict keeps a dictionary name.
func TestScanDictionaryFlagKeepsDictionaryName(t *testing.T) {
	spraypkg.AddInstanceDict("hotdict", []string{"hot-word"})
	t.Cleanup(func() { spraypkg.RemoveInstanceDict("hotdict") })

	got := captureScanArgs(t, t.TempDir(), "--dict", "hotdict")
	if value, ok := scanFlagValue(got, "--dict"); !ok || value != "hotdict" {
		t.Fatalf("scan --dict = %q (found=%v); want the dictionary name", value, ok)
	}
}
