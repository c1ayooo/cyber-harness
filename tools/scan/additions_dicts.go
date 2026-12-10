package scan

import spraypkg "github.com/chainreactors/spray/pkg"

// namedDictionary says whether a --dict value names a built-in or instance
// dictionary rather than a file path; the spray stage resolves it through
// pkg.Dicts.
func namedDictionary(name string) bool {
	_, ok := spraypkg.Dicts[name]
	return ok
}

// namedRule says whether a --rule value names a spray rule preset rather than
// a file; the scan is resolved by the same spray package the command reads.
func namedRule(name string) bool {
	_, ok := spraypkg.Rules[name]
	return ok
}

// scanDictionaryFlags and scanRuleFlags are the two name-bearing flag sets.
var (
	scanDictionaryFlags = map[string]bool{"--dict": true}
	scanRuleFlags       = map[string]bool{"--rule": true}
)
