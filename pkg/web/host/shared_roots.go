package host

import (
	"reflect"
	"sort"

	cfg "github.com/chainreactors/cyber/pkg/config"
)

// SharedRootKeys names the document roots the Hub's own configuration accepts:
// every tagged section on cfg.Option plus whatever the shared codec declares
// (the gateway section). A root outside this set is a node-only product
// section — legal in the node document, foreign to the Hub's. The control
// plane uses this to strip product sections from the Hub document and to say
// which side a rejected root belongs to, instead of keeping a hand-copied
// list that drifts when the engine declares a new section.
func SharedRootKeys() []string {
	keys := map[string]bool{}
	t := reflect.TypeFor[cfg.Option]()
	for i := range t.NumField() {
		if tag := t.Field(i).Tag.Get("config"); tag != "" && tag != "-" {
			keys[tag] = true
		}
	}
	for _, key := range SharedConfigCodec().Sections.Keys() {
		keys[key] = true
	}
	out := make([]string, 0, len(keys))
	for key := range keys {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
