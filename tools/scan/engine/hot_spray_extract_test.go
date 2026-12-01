package engine

import (
	"testing"

	spraypkg "github.com/chainreactors/spray/pkg"
)

// The extract layer is what the rule brick writes into the spray library's
// ExtractRegexps (4zrcin 37 #11a). The pseudo-command resolves a preset name
// through the proton set; an instance preset registers custom-<name>, so
// `spray --extract <name>` extracts with the preset's regexps on the next
// call, a rewrite wins, a delete extracts nothing, and a second change is
// seen.
func TestSprayExtractInstanceChanges(t *testing.T) {
	set := hotSet(t)
	t.Cleanup(func() { spraypkg.SetInstanceExtracts(nil) })

	const name = "hotextract"
	body := "<html><body>hot-extract-a-11111 hot-extract-b-22222 hot-extract-c-33333</body></html>"
	rec := newPathRecorder()
	server := resourceServer(t, body, rec)

	add := func(pattern string) {
		t.Helper()
		doc := []byte("- name: " + name + "\n  regexps:\n    - " + pattern + "\n")
		if _, err := spraypkg.AddInstanceExtract(doc); err != nil {
			t.Fatalf("AddInstanceExtract: %v", err)
		}
	}

	add(`hot-extract-a-[0-9]{5}`)
	lines, err := runSprayResources(t, set, server.URL, "--extract", name)
	if err != nil {
		t.Fatalf("spray --extract: %v", err)
	}
	if !outputHas(lines, "hot-extract-a-11111") {
		t.Fatalf("spray --extract did not run the instance preset; output=%q", lines)
	}

	// Rewrite: the new regexp extracts the new value, not the old one.
	add(`hot-extract-b-[0-9]{5}`)
	lines, err = runSprayResources(t, set, server.URL, "--extract", name)
	if err != nil {
		t.Fatalf("spray --extract after rewrite: %v", err)
	}
	if outputHas(lines, "hot-extract-a-11111") || !outputHas(lines, "hot-extract-b-22222") {
		t.Fatalf("spray --extract did not use the rewritten preset; output=%q", lines)
	}

	// Delete: the name is no longer resolvable and nothing is extracted.
	spraypkg.RemoveInstanceExtract(name)
	lines, err = runSprayResources(t, set, server.URL, "--extract", name)
	if err != nil {
		t.Fatalf("spray --extract after delete: %v", err)
	}
	if outputHas(lines, "hot-extract-a-11111") || outputHas(lines, "hot-extract-b-22222") {
		t.Fatalf("a deleted instance preset still extracted; output=%q", lines)
	}

	// Second change: add it back with a third regexp.
	add(`hot-extract-c-[0-9]{5}`)
	lines, err = runSprayResources(t, set, server.URL, "--extract", name)
	if err != nil {
		t.Fatalf("spray --extract after the second change: %v", err)
	}
	if !outputHas(lines, "hot-extract-c-33333") {
		t.Fatalf("spray --extract did not use the second instance preset; output=%q", lines)
	}
}
