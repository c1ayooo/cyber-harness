package spray

import spraypkg "github.com/chainreactors/spray/pkg"

// namedDictionary says whether a -d value names a built-in or instance
// dictionary rather than a file path. The spray layer resolves such a name
// through pkg.Dicts before touching the disk.
func namedDictionary(name string) bool {
	_, ok := spraypkg.Dicts[name]
	return ok
}

// namedRule says whether a rule flag value names a spray rule preset rather
// than a file. -r/--rules and -R/--append-rule take either; a value the rules
// table knows stays a name after the per-turn path resolution.
func namedRule(name string) bool {
	_, ok := spraypkg.Rules[name]
	return ok
}

// sprayDictionaryFlags and sprayRuleFlags are the two name-bearing flag sets.
// Keeping them separate is the point: a file flag whose value happens to equal
// a dictionary name must stay a path.
var (
	sprayDictionaryFlags = map[string]bool{"-d": true, "--dict": true}
	sprayRuleFlags       = map[string]bool{
		"-r": true, "--rules": true, "-R": true, "--append-rule": true, "--append": true,
	}
)
