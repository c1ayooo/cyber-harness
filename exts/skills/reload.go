package skills

import (
	"github.com/chainreactors/cyber/agent/skills"
)

// Reloader re-runs the library's own scan and replaces the store's base set.
//
// Fork-owned (4zrcin 39 号 §5, FORK.md #58). The architecture test pins
// agent/skills installation — NewStore/LoadFrom — to this package, so the
// hot-reload brick borrows this interface instead of re-implementing the scan.
// Bundle contributions are resource handles and survive every replace.
type Reloader interface {
	Reload() (count int, diagnostics []skills.Diagnostic)
	// WatchRoots reports the inputs the last load scanned: the profile workdir
	// the project-relative dirs resolve against, those dirs, and the CLI skill
	// paths. The watcher's change signature walks exactly these.
	WatchRoots() (workDir string, projectDirs []skills.SkillDir, cliPaths []string)
}

// Reload mirrors the Load scan (same directory set, same CLI paths, same
// exclude list) and Store.Replaces the result. A failed scan surfaces as
// diagnostics and keeps the previous contents.
func (e *Library) Reload() (int, []skills.Diagnostic) {
	projectDirs := e.config.ProjectDirs
	if projectDirs == nil {
		projectDirs = []skills.SkillDir{
			{Dir: ".cyber/skills", Source: skills.SourceProject},
			{Dir: ".agent/skills", Source: skills.SourceAgent},
		}
	}
	loaded, diagnostics := skills.LoadFrom(e.config.Directory, projectDirs, e.config.Paths)
	values := loaded.All()
	if len(e.config.Exclude) > 0 {
		excluded := make(map[string]bool, len(e.config.Exclude))
		for _, name := range e.config.Exclude {
			excluded[name] = true
		}
		filtered := values[:0]
		for _, value := range values {
			if !excluded[value.Name] {
				filtered = append(filtered, value)
			}
		}
		values = filtered
	}
	e.store.Replace(values, diagnostics)
	return len(values), diagnostics
}

// WatchRoots reports the directory set the load scanned, with the same
// project-dir defaults the load applied.
func (e *Library) WatchRoots() (string, []skills.SkillDir, []string) {
	projectDirs := e.config.ProjectDirs
	if projectDirs == nil {
		projectDirs = []skills.SkillDir{
			{Dir: ".cyber/skills", Source: skills.SourceProject},
			{Dir: ".agent/skills", Source: skills.SourceAgent},
		}
	}
	return e.config.Directory, projectDirs, e.config.Paths
}

var _ Reloader = (*Library)(nil)
