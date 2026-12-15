package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chainreactors/cyber/core/telemetry"
	"github.com/chainreactors/cyber/tools/resources"
)

// 4z: generations are swapped whole. A user holding the old one keeps it
// until it lets go; the old one is dropped when nobody holds it.
func generation(t *testing.T, dir string) *Engines {
	t.Helper()
	gen, err := InitWithOptions(context.Background(), resources.Options{RuleDir: dir}, telemetry.NopLogger())
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func ruleDir(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	sub := filepath.Join(dir, "fingers", "http")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "- name: " + name + "\n  rule:\n    - regexps:\n        body:\n          - " + name + "-marker\n"
	if err := os.WriteFile(filepath.Join(sub, "a.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSetSwapKeepsAHeldGenerationUntilReleased(t *testing.T) {
	first := generation(t, ruleDir(t, "one"))
	second := generation(t, ruleDir(t, "two"))
	s := NewSet(first)

	// Nobody holds the first: the swap drops it at once.
	s.Swap(second)
	if s.Current() != second {
		t.Fatal("交换后当前一代应当是新的")
	}
	s.mu.Lock()
	_, kept := s.held[first]
	s.mu.Unlock()
	if kept {
		t.Fatal("没人持有的旧一代应当在交换时被丢弃")
	}

	// A holder keeps the old generation across a swap.
	held := s.Acquire()
	third := generation(t, ruleDir(t, "three"))
	s.Swap(third)
	if held != second || s.Current() != third {
		t.Fatal("持有者手里的应当还是交换前的那一代")
	}
	s.mu.Lock()
	_, kept = s.held[second]
	s.mu.Unlock()
	if !kept {
		t.Fatal("还被持有的旧一代不应当在交换时被丢弃")
	}
	// Another holder of the same generation: released only when both let go.
	held2 := s.Acquire()
	s.Release(held2)
	if s.Current() != third || held2 != third {
		t.Fatal("新持有者拿到的应当是当前一代")
	}
	s.mu.Lock()
	_, kept = s.held[second]
	s.mu.Unlock()
	if !kept {
		t.Fatal("还有持有者时旧一代不应当被丢弃")
	}
	s.Release(held)
	s.mu.Lock()
	_, kept = s.held[second]
	s.mu.Unlock()
	if kept {
		t.Fatal("最后一个持有者放手后旧一代应当被丢弃")
	}
	s.Release(held) // a second release of the same hold is harmless

	// Close drops what nobody holds and what is held as it is released.
	last := s.Acquire()
	s.Close()
	if s.Acquire() != nil || s.Current() != nil {
		t.Fatal("关闭后的集合不再给出一代")
	}
	s.Release(last)
	s.mu.Lock()
	n := len(s.held)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("关闭并放手后不应再有留着的代：%d", n)
	}
	// A nil set and a nil generation are safe to touch.
	var none *Set
	none.Swap(nil)
	none.Close()
	none.Release(nil)
	if none.Acquire() != nil || none.Current() != nil {
		t.Fatal("空集合应当什么也不给")
	}
}
