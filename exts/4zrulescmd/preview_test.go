package rulescmd

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/words/mask"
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
	beforeWork := dirEntries(t, work)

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
	if after := dirEntries(t, work); strings.Join(after, "\n") != strings.Join(beforeWork, "\n") {
		t.Fatalf("preview changed the working directory: before=%v after=%v", beforeWork, after)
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
	for _, input := range []string{"{?0}", "{?d|0}", "{$d|01}"} {
		t.Run(input, func(t *testing.T) {
			writeFile(t, filepath.Join(work, "mask.txt"), input)
			out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
			if err == nil {
				t.Fatalf("preview of %q returned nil error (%s)", input, out)
			}
			if !strings.Contains(err.Error(), "-d") {
				t.Fatalf("error = %v; want it to say preview has no -d context", err)
			}
			// The words lexer prints "index N out of dicts" to stdout when it
			// sees a dictionary index; the guard must reject before that.
			if strings.Contains(out, "out of dicts") {
				t.Fatalf("the words lexer wrote to stdout: %q", out)
			}
		})
	}
}

// An unclosed mask would spin forever in the words lexer (readMask has no EOF
// exit). The guard must return an error in bounded time; each subtest fails
// instead of hanging the test process if it does not.
func TestPreviewRefusesUnclosedMasks(t *testing.T) {
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	for _, input := range []string{"{?d", "{?", "{?d|", "{?d\\"} {
		t.Run(input, func(t *testing.T) {
			writeFile(t, filepath.Join(work, "mask.txt"), input)
			done := make(chan error, 1)
			go func() {
				out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
				if err == nil {
					err = fmt.Errorf("no error (output %q)", out)
				}
				done <- err
			}()
			select {
			case err := <-done:
				if !strings.Contains(err.Error(), "not closed") {
					t.Fatalf("error = %v; want it to say the mask is not closed", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("preview hung on an unclosed mask")
			}
		})
	}
}

// A keyword reference is a character set from the node's loaded keyword table,
// not a dictionary index: {?@name#1} expands to the keyword's values.
func TestPreviewCountsAKeywordMask(t *testing.T) {
	old, had := mask.SpecialWords["accept-kw"]
	mask.SpecialWords["accept-kw"] = []string{"one", "two"}
	t.Cleanup(func() {
		if had {
			mask.SpecialWords["accept-kw"] = old
		} else {
			delete(mask.SpecialWords, "accept-kw")
		}
	})
	_, commands, _ := commandEnv(t, t.TempDir())
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "mask.txt"), "{?@accept-kw#1}")
	out, err := runRules(t, commands, work, "preview", "dicts", "--file", "mask.txt")
	if err != nil {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	if !strings.Contains(out, "2 entries") {
		t.Fatalf("preview = %q; want 2 entries", out)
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
