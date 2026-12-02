package skillswatch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent/skills"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/telemetry"
	skillsext "github.com/chainreactors/cyber/exts/skills"
)

const probeSkill = "---\nname: %s\ndescription: fixture\n---\nbody"

// The watcher re-scans the library's directories on change: a skill dropped
// into .cyber/skills reaches the store without a restart, a removed one
// leaves it, and a bundle contribution survives every replace (39 号 §5).
func TestWatcherReplacesStoreOnDirectoryChange(t *testing.T) {
	workdir := t.TempDir()
	writeSkill := func(name string) error {
		path := filepath.Join(workdir, ".cyber", "skills", name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, []byte("---\nname: "+name+"\ndescription: fixture\n---\nbody"), 0o644)
	}
	if err := writeSkill("first"); err != nil {
		t.Fatal(err)
	}

	library, err := skillsext.NewLibrary(skillsext.LibraryConfig{Directory: workdir})
	if err != nil {
		t.Fatal(err)
	}
	// The watcher borrows the library's own scan and directory set through
	// Reloader; the config only carries the poll cadence.
	watcher := New(Config{Interval: 20 * time.Millisecond, Debounce: 10 * time.Millisecond})
	set, err := extension.New(
		extension.Provided[telemetry.Logger](telemetry.NopLogger()),
		library, watcher,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := set.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := set.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	store := library.Store()
	if _, found := store.ByName("first"); !found {
		t.Fatal("initial skill missing")
	}

	// A bundle contribution is a resource handle: the watcher's Replace must
	// not drop it.
	bundle := skills.Bundle{Skills: []skills.Skill{{Name: "bundled", Description: "fixture", Internal: true}}}
	if _, err := store.Add(bundle); err != nil {
		t.Fatal(err)
	}

	if err := writeSkill("second"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, found := store.ByName("second")
		return found
	}, "uploaded skill never reached the store")

	if _, found := store.ByName("bundled"); !found {
		t.Fatal("bundle contribution lost across replace")
	}

	if err := os.RemoveAll(filepath.Join(workdir, ".cyber", "skills", "first")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, found := store.ByName("first")
		return !found
	}, "removed skill never left the store")
	if _, found := store.ByName("second"); !found {
		t.Fatal("replace dropped an unrelated skill")
	}
}

func waitFor(t *testing.T, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(message)
}
