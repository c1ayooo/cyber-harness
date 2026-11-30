package scan

import spraypkg "github.com/chainreactors/spray/pkg"

// namedDictionary says whether a --dict value names a built-in or instance
// dictionary rather than a file path; the spray stage resolves it through
// pkg.Dicts.
func namedDictionary(name string) bool {
	_, ok := spraypkg.Dicts[name]
	return ok
}
