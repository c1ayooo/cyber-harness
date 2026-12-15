package resources

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// 4z: a node reloads its rules only for a revision the library says it is
// at; the mark is read exactly as written.
func TestRuleRevisionReadsTheMark(t *testing.T) {
	dir := t.TempDir()
	if _, err := RuleRevision(dir); !errors.Is(err, ErrNoRevision) {
		t.Fatalf("没有版本文件应当报没有版本：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, revisionFile), []byte("  rev-42 \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rev, err := RuleRevision(dir); err != nil || rev != "rev-42" {
		t.Fatalf("RuleRevision = %q, %v", rev, err)
	}
	if err := os.WriteFile(filepath.Join(dir, revisionFile), []byte(" \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RuleRevision(dir); !errors.Is(err, ErrNoRevision) {
		t.Fatalf("空的版本文件应当报没有版本：%v", err)
	}
	// The mark is not a rule: it sits at the library root and the loader
	// reads only fingers/ and pocs/.
	writeRule(t, filepath.Join(dir, ruleDirFingers, "http", "a.yaml"), "- name: a\n  rule:\n    - regexps:\n        body:\n          - a-marker\n")
	fingers, _, _ := loadRuleDir(dir)
	if len(fingers) != 1 {
		t.Fatalf("版本文件被当成了规则：%d", len(fingers))
	}
}
