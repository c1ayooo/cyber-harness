package rulescmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	coretool "github.com/chainreactors/cyber/core/tool"
)

func runRulesStdin(t *testing.T, commands *coretool.CommandRegistry, workDir, stdin string, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	_, err := commands.Run(context.Background(), append([]string{"rules"}, args...), &coretool.Execution{
		Dir: workDir, Stdout: &buf, Stderr: &buf, Stdin: strings.NewReader(stdin),
	})
	return buf.String(), err
}

func dirEntries(t *testing.T, root string) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel != "." {
			entries = append(entries, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return entries
}

func TestPreviewCountsAMaskAtTheLimit(t *testing.T) {
	rulesDir := t.TempDir()
	_, commands, _ := commandEnv(t, rulesDir)
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "mask.txt"), "{?d#6}\n")
	before := dirEntries(t, rulesDir)

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "1000000 entries") {
		t.Fatalf("preview = %q; want 1000000 entries", out)
	}
	if after := dirEntries(t, rulesDir); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("preview changed the rules directory: before=%v after=%v", before, after)
	}
	if _, err := os.Stat(filepath.Join(rulesDir, "dicts")); !os.IsNotExist(err) {
		t.Fatalf("preview created dicts/: %v", err)
	}
}

func TestPreviewReportsAMaskOverTheLimit(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "mask.txt"), "{?d#7}\n")

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "over 1000000 entries") {
		t.Fatalf("preview = %q; want over 1000000 entries", out)
	}
	if strings.Contains(out, "10000000") {
		t.Fatalf("preview printed the exact expansion past the limit: %q", out)
	}
}

func TestPreviewCountsAMaskWithLiteralText(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "mask.txt"), "/admin/{?d#4}/index\n")

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "10000 entries") {
		t.Fatalf("preview = %q; want 10000 entries", out)
	}
}

func TestPreviewCountsAGreedyMask(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "mask.txt"), "{$d#3}\n")

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "1110 entries") {
		t.Fatalf("preview = %q; want 1110 entries (10+100+1000)", out)
	}
}

func TestPreviewRejectsADictionaryReference(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "mask.txt"), "{?0}\n")

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
	if err == nil {
		t.Fatalf("preview of a dictionary reference returned nil error (%s)", out)
	}
	if !strings.Contains(err.Error(), "-d") {
		t.Fatalf("error = %v; want it to say preview has no -d context", err)
	}
}

func TestPreviewCountsARuleFileAtTheLimit(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "rules.rule"), strings.Repeat(":\n", 1_000_000))

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "rules.rule")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "1000000 rules") {
		t.Fatalf("preview = %q; want 1000000 rules", out)
	}
}

func TestPreviewReportsARuleFileOverTheLimit(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "rules.rule"), strings.Repeat(":\n", 1_000_001))

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "rules.rule")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "over 1000000 rules") {
		t.Fatalf("preview = %q; want over 1000000 rules", out)
	}
}

func TestPreviewCountsAWordList(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "words.txt"), "alpha\nbeta\n\ngamma\n")

	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "words.txt")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "3 lines") {
		t.Fatalf("preview = %q; want 3 lines", out)
	}
}

func TestPreviewReadsStandardInput(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	out, err := runRulesStdin(t, commands, t.TempDir(), "alpha\nbeta\n", "preview", "dicts")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "2 lines") {
		t.Fatalf("preview = %q; want 2 lines", out)
	}
}

func TestPreviewRejectsAnUnsupportedKind(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	out, err := runRules(t, commands, t.TempDir(), "preview", "fingers", "--file", "x.yaml")
	if err == nil {
		t.Fatalf("preview of an unsupported kind returned nil error (%s)", out)
	}
	if !strings.Contains(err.Error(), "dicts") {
		t.Fatalf("error = %v; want it to name the supported kind", err)
	}
}
