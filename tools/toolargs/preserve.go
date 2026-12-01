package toolargs

import "strings"

// PreserveFlagValues restores flag values that are names rather than paths
// after ResolveRelativePaths turned them into workdir-absolute paths. The
// predicate says which original values are names; positions are preserved by
// the resolver, so the original value goes back at the same index.
func PreserveFlagValues(original, resolved []string, flags map[string]bool, keep func(string) bool) []string {
	if keep == nil || len(original) != len(resolved) {
		return resolved
	}
	out := append([]string(nil), resolved...)
	for i := 0; i < len(original); i++ {
		arg := original[i]
		if key, value, ok := strings.Cut(arg, "="); ok {
			if flags[key] && keep(value) {
				out[i] = key + "=" + value
			}
			continue
		}
		if !flags[arg] || i+1 >= len(original) {
			continue
		}
		if keep(original[i+1]) {
			out[i+1] = original[i+1]
		}
		i++
	}
	return out
}
