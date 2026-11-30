package toolargs

import "strings"

// PreserveFlagValues puts back the values ResolveRelativePaths rewrote for the
// flags whose value may be a name instead of a path. Both "-flag value" and
// "-flag=value" are handled; keep decides whether the original value has to be
// restored (for a known name) or stays the resolved path (for a file).
func PreserveFlagValues(original, resolved []string, flags map[string]bool, keep func(string) bool) []string {
	if len(original) != len(resolved) {
		return resolved
	}
	out := append([]string(nil), resolved...)
	for i := 0; i < len(original); i++ {
		if key, value, ok := strings.Cut(original[i], "="); ok && flags[key] {
			if keep(value) {
				out[i] = original[i]
			}
			continue
		}
		if flags[original[i]] && i+1 < len(original) {
			i++
			if keep(original[i]) {
				out[i] = original[i]
			}
		}
	}
	return out
}
