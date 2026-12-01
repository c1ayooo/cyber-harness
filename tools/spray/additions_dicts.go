package spray

import spraypkg "github.com/chainreactors/spray/pkg"

// namedDictionary says whether a -d value names a built-in or instance
// dictionary rather than a file path. The spray layer resolves such a name
// through pkg.Dicts before touching the disk.
func namedDictionary(name string) bool {
	_, ok := spraypkg.Dicts[name]
	return ok
}
