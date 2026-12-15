package scanner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/core/telemetry"
	"github.com/chainreactors/cyber/tools/resources"
	"github.com/chainreactors/cyber/tools/scan/engine"
)

// 4z: a rule reload builds a new generation from the library on disk and
// swaps it in; a scan that holds the old one finishes on it. The revision
// asked for has to be the one the library says it is at, or nothing moves.
func writeLibrary(t *testing.T, dir, revision string, names ...string) {
	t.Helper()
	sub := filepath.Join(dir, "fingers", "http")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	for _, name := range names {
		body.WriteString("- name: " + name + "\n  rule:\n    - regexps:\n        body:\n          - " + name + "-marker\n")
	}
	if err := os.WriteFile(filepath.Join(sub, "a.yaml"), []byte(body.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".revision"), []byte(revision), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReloadRulesSwapsInTheRevisionTheLibraryIsAt(t *testing.T) {
	dir := t.TempDir()
	writeLibrary(t, dir, "rev-1", "one")
	e := New(Config{Resources: resources.Options{RuleDir: dir}}, t.TempDir())
	e.engines = engine.NewSet(nil)
	e.logger = telemetry.NopLogger()
	first, err := engine.InitWithOptions(context.Background(), e.config.Resources, e.logger)
	if err != nil {
		t.Fatal(err)
	}
	e.engines.Swap(first)
	base := first.Fingers.Count()

	if err := e.ReloadRules(context.Background(), "rev-2"); err == nil || !strings.Contains(err.Error(), "rev-1") {
		t.Fatalf("库还在 rev-1 时不该按 rev-2 重载：%v", err)
	}
	if e.engines.Current() != first {
		t.Fatal("被拒绝的重载动了当前的一代")
	}

	// A scan in flight holds the first generation.
	held := e.engines.Acquire()
	writeLibrary(t, dir, "rev-2", "one", "two")
	if err := e.ReloadRules(context.Background(), "rev-2"); err != nil {
		t.Fatal(err)
	}
	next := e.engines.Current()
	if next == first {
		t.Fatal("重载后当前的一代应当是新建的")
	}
	if got := next.Fingers.Count(); got != base+1 {
		t.Fatalf("新的一代应当多一条指纹：得到 %d，原来 %d", got, base)
	}
	if got := held.Fingers.Count(); got != base {
		t.Fatalf("进行中的扫描应当还在旧的一代上：得到 %d，原来 %d", got, base)
	}
	e.engines.Release(held)

	// Without a revision, the library is loaded as it is.
	writeLibrary(t, dir, "rev-3", "one", "two", "three")
	if err := e.ReloadRules(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if got := e.engines.Current().Fingers.Count(); got != base+2 {
		t.Fatalf("不点名版本时应当按磁盘上的内容重载：得到 %d", got)
	}
	// The same revision asked for again is just another load.
	if err := e.ReloadRules(context.Background(), "rev-3"); err != nil {
		t.Fatal(err)
	}
	e.engines.Close()
}

// A library without a revision mark cannot satisfy a revision.
func TestReloadRulesRefusesARevisionForAnUnmarkedLibrary(t *testing.T) {
	dir := t.TempDir()
	writeLibrary(t, dir, "", "one")
	e := New(Config{Resources: resources.Options{RuleDir: dir}}, t.TempDir())
	e.engines = engine.NewSet(nil)
	e.logger = telemetry.NopLogger()
	if err := e.ReloadRules(context.Background(), "rev-1"); err == nil {
		t.Fatal("没有版本标记的库不该满足任何版本")
	}
	if err := (e).ReloadRules(context.Background(), ""); err != nil {
		t.Fatalf("不点名版本时没有标记也能重载：%v", err)
	}
	e.engines.Close()
	var absent *Extension
	if err := absent.ReloadRules(context.Background(), ""); err == nil {
		t.Fatal("空的扩展应当报不可用")
	}
}
