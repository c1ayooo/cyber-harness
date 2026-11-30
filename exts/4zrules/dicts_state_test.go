package rules

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The brick's report is the contract the shell reads (37 号 D5 补充): the
// kind is the directory name, the source is operator or generated, a
// dictionary reports its non-empty line count, a generated file passes its
// source sidecar through, and the built-in dictionaries arrive as a
// names-and-counts manifest next to the fingerprint and POC dumps.
func TestDictionaryStateAndBuiltinManifest(t *testing.T) {
	dir := t.TempDir()
	_, brick, _ := started(t, dir)

	// The manifest is written at load, from the engine's spray_dict resource.
	data, err := os.ReadFile(filepath.Join(dir, NodeDir, "builtin-dicts.json"))
	if err != nil {
		t.Fatalf("builtin-dicts.json: %v", err)
	}
	var manifest struct {
		Items []struct {
			Name  string `json:"name"`
			Lines int    `json:"lines"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("builtin-dicts.json: %v", err)
	}
	seen := map[string]int{}
	for _, item := range manifest.Items {
		if item.Name == "" || item.Lines <= 0 {
			t.Fatalf("manifest item = %+v; want a name and a positive line count", item)
		}
		seen[item.Name] = item.Lines
	}
	if seen["common"] == 0 || seen["k8s"] == 0 {
		t.Fatalf("manifest = %v; want the built-in common and k8s dictionaries", seen)
	}
	for name := range seen {
		if strings.HasSuffix(name, ".txt") {
			t.Fatalf("manifest name %q kept the file extension", name)
		}
	}

	// The operator's dictionary: kind, source, line count.
	write(t, dir, "dicts/words.txt", "one\ntwo\n")
	check(brick)
	state := readState(t, dir)
	if state.Brick != 3 {
		t.Fatalf("brick = %d, want 3", state.Brick)
	}
	if state.FallbackKinds == nil || len(state.FallbackKinds) != 0 {
		t.Fatalf("fallback_kinds = %v; the engine compiles these resources, so none is a fallback", state.FallbackKinds)
	}
	if state.Builtin.Dicts != len(manifest.Items) {
		t.Fatalf("builtin dicts = %d, want %d", state.Builtin.Dicts, len(manifest.Items))
	}
	record := file(t, state, "dicts/words.txt")
	if record.Kind != "dicts" || record.Source != "operator" || record.Lines != 2 || record.State != stateApplied || record.Compiled != 2 {
		t.Fatalf("operator dictionary record = %+v", record)
	}

	// A generated dictionary passes the sidecar through, and a rewrite
	// updates the line count.
	write(t, dir, "dicts/gen/made.txt", "alpha\nbeta\ngamma\n")
	write(t, dir, "dicts/gen/made.txt.json", `{"project":"p1","intent":"in_1","run":"r_1","node":"local","at":"2026-12-01T00:00:00Z"}`)
	check(brick)
	state = readState(t, dir)
	record = file(t, state, "dicts/gen/made.txt")
	if record.Kind != "dicts" || record.Source != "generated" || record.Lines != 3 {
		t.Fatalf("generated dictionary record = %+v", record)
	}
	if record.GeneratedBy == nil || record.GeneratedBy.Project != "p1" || record.GeneratedBy.Intent != "in_1" ||
		record.GeneratedBy.Run != "r_1" || record.GeneratedBy.Node != "local" || record.GeneratedBy.At == "" {
		t.Fatalf("generated_by = %+v", record.GeneratedBy)
	}

	rewrite(t, dir, "dicts/words.txt", "one\n")
	check(brick)
	state = readState(t, dir)
	if record = file(t, state, "dicts/words.txt"); record.Lines != 1 || record.State != stateApplied {
		t.Fatalf("rewritten dictionary record = %+v", record)
	}

	// A generated file without a sidecar has no source block, not a guess.
	write(t, dir, "dicts/gen/plain.txt", "only\n")
	check(brick)
	state = readState(t, dir)
	if record = file(t, state, "dicts/gen/plain.txt"); record.Source != "generated" || record.GeneratedBy != nil {
		t.Fatalf("generated dictionary without a sidecar = %+v", record)
	}
}

// An empty dictionary is refused the way the shell refuses it, and the
// refusal is visible with its reason.
func TestAnEmptyDictionaryIsRefused(t *testing.T) {
	dir := t.TempDir()
	_, brick, _ := started(t, dir)
	write(t, dir, "dicts/empty.txt", "\n \n")
	check(brick)
	state := readState(t, dir)
	record := file(t, state, "dicts/empty.txt")
	if record.State != stateFailed || !strings.Contains(record.Reason, "empty") {
		t.Fatalf("empty dictionary record = %+v", record)
	}
}

func TestBuiltinDictItemsReadTheResourceShape(t *testing.T) {
	items, err := builtinDictItems([]byte("k8s.txt: |\n  first\n  second\n  \ncommon.txt: one\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].Name != "common" || items[0].Lines != 1 || items[1].Name != "k8s" || items[1].Lines != 2 {
		t.Fatalf("items = %+v; want sorted names and non-empty line counts", items)
	}
}
