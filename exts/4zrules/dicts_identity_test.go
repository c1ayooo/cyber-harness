package rules

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	spraypkg "github.com/chainreactors/spray/pkg"
)

// A .TXT dictionary's identity is its file name without the extension, in any
// case: acceptedFile and dictName agree, so `spray -d mixed` reads the words
// of dicts/Mixed.TXT.
func TestDictionaryUpperCaseExtensionKeepsOneIdentity(t *testing.T) {
	dir := t.TempDir()
	brick, set := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() { spraypkg.RemoveInstanceDict("Mixed") })
	word := "hot-dict-upper-4c21"
	server, seen := dictServer(t, word)
	write(t, dir, "dicts/Mixed.TXT", word+"\n")
	brick.Refresh(context.Background())

	record := file(t, readState(t, dir), "dicts/Mixed.TXT")
	if record.Kind != kindDicts || record.Lines != 1 || record.Source != "operator" {
		t.Fatalf("the .TXT dictionary record = %+v", record)
	}
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "Mixed"); err != nil {
		t.Fatalf("spray -d Mixed: %v", err)
	}
	requireDictRequest(t, seen, word)

	if err := os.Remove(filepath.Join(dir, "dicts", "Mixed.TXT")); err != nil {
		t.Fatal(err)
	}
	brick.Refresh(context.Background())
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "Mixed"); err == nil {
		t.Fatal("a deleted .TXT dictionary still resolved")
	}
	requireNoDictRequest(t, seen, word)
}
