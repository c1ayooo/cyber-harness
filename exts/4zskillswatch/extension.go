// Package skillswatch keeps the skill Store in step with the directories it
// was loaded from. The library (exts/skills) snapshots the skill directories
// once at graph load; this brick re-runs the library's own scan on change and
// Store.Replaces the result, so an uploaded skill reaches the next turn
// without a restart (4zrcin 39 号 §5). Extension bundles contributed through
// Store.Add are resource handles and survive every Replace.
//
// Fork-owned brick: no upstream file is touched beyond the one registered
// Provide hook. The poll cadence follows the 4zrules hot-reload brick (no new
// dependency, no inotify); the rescan and the directory set stay owned by
// exts/skills, which is where the architecture test pins agent/skills
// installation.
package skillswatch

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/telemetry"
	skillsext "github.com/chainreactors/cyber/exts/skills"
)

const (
	defaultInterval = time.Second
	defaultDebounce = 500 * time.Millisecond
	// settleLimit bounds the whole debounce window: a writer that keeps
	// touching the directory for minutes still gets one reload when it stops.
	settleLimit = 10 * time.Second
)

// Config carries only the poll cadence. The directories, CLI paths and exclude
// list are the library's inputs and stay there — the watcher re-runs exactly
// the scan the library performed, through skillsext.Reloader.
type Config struct {
	// Interval is the poll cadence; Debounce is the settle window after a
	// detected change. Zero selects the defaults.
	Interval time.Duration
	Debounce time.Duration
}

type Extension struct {
	cfg      Config
	reloader skillsext.Reloader
	logger   telemetry.Logger

	roots []string

	mu      sync.Mutex
	signed  map[string]stamp
	stopped bool
	stop    chan struct{}
	done    chan struct{}
}

func New(config Config) *Extension {
	if config.Interval <= 0 {
		config.Interval = defaultInterval
	}
	if config.Debounce <= 0 {
		config.Debounce = defaultDebounce
	}
	return &Extension{cfg: config}
}

func (e *Extension) Load(scope *extension.Scope) error {
	if err := scope.Init().Err(); err != nil {
		return err
	}
	// The library loads ahead of this brick in the base set, so its reloader
	// handle is already published.
	reloader, err := extension.Use[skillsext.Reloader](scope)
	if err != nil {
		return err
	}
	logger, err := extension.Use[telemetry.Logger](scope)
	if err != nil {
		return err
	}
	e.reloader, e.logger = reloader, logger

	e.roots = e.watchRoots()
	e.mu.Lock()
	if len(e.roots) > 0 && !e.stopped {
		e.stop, e.done = make(chan struct{}), make(chan struct{})
	}
	if e.stop != nil {
		e.signed = e.snapshot()
	}
	e.mu.Unlock()
	if e.stop == nil {
		// Nothing to watch (no workdir, no CLI paths): the brick stays inert
		// exactly like a rules brick without a directory.
		return nil
	}
	lifetime := scope.Lifetime()
	stop, done := e.stop, e.done
	go e.watch(lifetime, stop, done)
	return nil
}

// watchRoots resolves the library's inputs into absolute watch roots: the
// project dirs under the profile workdir and the CLI skill paths (relative
// ones workdir-relative, matching the library's resolution).
func (e *Extension) watchRoots() []string {
	workDir, projectDirs, cliPaths := e.reloader.WatchRoots()
	if workDir == "" && len(cliPaths) == 0 {
		return nil
	}
	roots := make([]string, 0, len(projectDirs)+len(cliPaths))
	for _, rel := range projectDirs {
		if workDir == "" {
			continue
		}
		roots = append(roots, filepath.Join(workDir, rel.Dir))
	}
	for _, p := range cliPaths {
		if !filepath.IsAbs(p) && workDir != "" {
			p = filepath.Join(workDir, p)
		}
		roots = append(roots, p)
	}
	return roots
}

// Close stops the watcher. It mirrors the 4zrules brick's teardown so the
// extension set's Close path releases the goroutine.
func (e *Extension) Close(ctx context.Context) error {
	e.mu.Lock()
	if e.stop == nil || e.stopped {
		e.mu.Unlock()
		return nil
	}
	e.stopped = true
	close(e.stop)
	done := e.done
	e.stop, e.done = nil, nil
	e.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Extension) watch(lifetime context.Context, stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(e.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-lifetime.Done():
			return
		case <-stop:
			return
		case <-ticker.C:
			e.poll()
		}
	}
}

// poll compares the directory signature with the last one and, on a change,
// waits out the settle window and re-scans through the library. The library
// keeps the previous contents on a failed scan and reports the diagnostics, so
// a broken read never silently empties the skill list.
func (e *Extension) poll() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.signed == nil || e.stop == nil {
		return
	}
	current := e.snapshot()
	if same(e.signed, current) {
		return
	}
	deadline := time.Now().Add(settleLimit)
	for time.Now().Before(deadline) {
		time.Sleep(e.cfg.Debounce)
		next := e.snapshot()
		if same(current, next) {
			break
		}
		current = next
	}
	e.signed = current
	count, diagnostics := e.reloader.Reload()
	if e.logger != nil {
		e.logger.Infof("skills: reloaded %d skills from watched directories (%d diagnostics)", count, len(diagnostics))
	}
}

// stamp is one watched path's identity: existence, size and mtime.
type stamp struct {
	exists bool
	size   int64
	mod    time.Time
}

// snapshot walks the watch roots. A missing root still gets a row (with
// exists=false), so its creation is a change; an existing directory adds a row
// per skill SKILL.md plus the directory itself (subdirectory removal shows in
// the parent's mtime).
func (e *Extension) snapshot() map[string]stamp {
	out := map[string]stamp{}
	for _, root := range e.roots {
		stampPath(out, root)
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			entries, err := os.ReadDir(root)
			if err != nil {
				continue
			}
			for _, de := range entries {
				if de.IsDir() {
					stampPath(out, filepath.Join(root, de.Name(), "SKILL.md"))
				}
			}
		}
	}
	return out
}

func stampPath(out map[string]stamp, path string) {
	info, err := os.Stat(path)
	if err != nil {
		out[path] = stamp{}
		return
	}
	out[path] = stamp{exists: true, size: info.Size(), mod: info.ModTime()}
}

func same(a, b map[string]stamp) bool {
	if len(a) != len(b) {
		return false
	}
	for path, sa := range a {
		sb, ok := b[path]
		if !ok || sa != sb {
			return false
		}
	}
	return true
}

var _ extension.Extension = (*Extension)(nil)
