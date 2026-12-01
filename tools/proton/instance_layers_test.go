package proton_test

import (
	"fmt"
	"strings"
	"testing"

	sdkproton "github.com/chainreactors/sdk/proton"
)

// protonTemplate builds one instance template that matches marker in any file
// and reports the match. The id is the instance identity.
func protonTemplate(id, name, marker string) []byte {
	return []byte(fmt.Sprintf(`id: %s
info:
  name: %s
  severity: info
  tags: keys
file:
  - extensions:
      - all
    matchers:
      - type: word
        words:
          - %s
`, id, name, marker))
}

// The proton command merges the instance template layer (4zgears proton/
// additions.go) on top of the engine's found_keys/found_spray bytes: an added
// template runs on the next call, a rewrite wins, a delete restores the
// absence, and a second change is seen.
func TestE2E_ProtonInstanceKeyTemplateChanges(t *testing.T) {
	bash, dir := e2eBash(t)
	t.Cleanup(func() { _ = sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil) })
	path := writeFile(t, dir, "hot-secret.txt",
		"hot-key-marker-a hot-key-marker-b hot-key-marker-c\n")

	add := func(marker string) {
		t.Helper()
		if err := sdkproton.AddInstanceTemplate(sdkproton.CategoryKeys, "hot-key",
			protonTemplate("hot-key", "Hot Instance Key", marker)); err != nil {
			t.Fatalf("AddInstanceTemplate: %v", err)
		}
	}

	add("hot-key-marker-a")
	out := run(t, bash, "proton -i "+path+" --id hot-key")
	if !strings.Contains(out, "Hot Instance Key") || !strings.Contains(out, "hot-key-marker-a") {
		t.Fatalf("proton did not run the instance template:\n%s", out)
	}

	// Rewrite: the new marker wins and the old one is no longer matched.
	add("hot-key-marker-b")
	out = run(t, bash, "proton -i "+path+" --id hot-key")
	if !strings.Contains(out, "hot-key-marker-b") || strings.Contains(out, "hot-key-marker-a") {
		t.Fatalf("proton did not use the rewritten instance template:\n%s", out)
	}

	// Delete: the template is gone.
	sdkproton.RemoveInstanceTemplate(sdkproton.CategoryKeys, "hot-key")
	out = run(t, bash, "proton -i "+path+" --id hot-key")
	if !strings.Contains(out, "no rules loaded") {
		t.Fatalf("a deleted instance template still resolved:\n%s", out)
	}

	// Second change: add it back with a third marker.
	add("hot-key-marker-c")
	out = run(t, bash, "proton -i "+path+" --id hot-key")
	if !strings.Contains(out, "hot-key-marker-c") {
		t.Fatalf("proton did not see the second instance template change:\n%s", out)
	}
}

// The extension filter layer is installed into the proton file package before
// the walk: an added `.hotx` deny makes the next directory scan skip that
// file, and removing the entry scans it again.
func TestE2E_ProtonInstanceExtFilter(t *testing.T) {
	bash, dir := e2eBash(t)
	t.Cleanup(func() { sdkproton.SetInstanceFilterExts(nil) })
	writeFile(t, dir, "hot-secret.conf", "hot-ext-filter-marker\n")
	tplDir := t.TempDir()
	writeFile(t, tplDir, "hot-filter.yaml", string(protonTemplate("hot-filter", "Hot Filter Rule", "hot-ext-filter-marker")))

	scan := func() string {
		t.Helper()
		return run(t, bash, "proton -i "+dir+" -t "+tplDir+" --id hot-filter")
	}

	if out := scan(); !strings.Contains(out, "hot-ext-filter-marker") {
		t.Fatalf("the .hotx file was not scanned before the filter:\n%s", out)
	}

	sdkproton.AddInstanceFilterExt(".conf")
	if out := scan(); strings.Contains(out, "hot-ext-filter-marker") {
		t.Fatalf("the instance extension filter did not skip the .conf file:\n%s", out)
	}

	sdkproton.RemoveInstanceFilterExt(".conf")
	if out := scan(); !strings.Contains(out, "hot-ext-filter-marker") {
		t.Fatalf("removing the instance extension filter did not restore the scan:\n%s", out)
	}

	// Whole-layer replacement, then a reset.
	sdkproton.SetInstanceFilterExts([]string{".conf"})
	if out := scan(); strings.Contains(out, "hot-ext-filter-marker") {
		t.Fatalf("the whole-layer extension filter did not apply:\n%s", out)
	}
	sdkproton.SetInstanceFilterExts(nil)
	if out := scan(); !strings.Contains(out, "hot-ext-filter-marker") {
		t.Fatalf("the whole-layer extension reset did not restore the scan:\n%s", out)
	}
}

// The directory filter layer works the same way on the walk: a hot-added
// basename skips the subtree, and removing it restores the scan.
func TestE2E_ProtonInstanceDirFilter(t *testing.T) {
	bash, dir := e2eBash(t)
	t.Cleanup(func() { sdkproton.SetInstanceFilterDirs(nil) })
	writeFile(t, dir, "hotdir/hot-secret.txt", "hot-dir-filter-marker\n")
	tplDir := t.TempDir()
	writeFile(t, tplDir, "hot-filter.yaml", string(protonTemplate("hot-filter", "Hot Filter Rule", "hot-dir-filter-marker")))

	scan := func() string {
		t.Helper()
		return run(t, bash, "proton -i "+dir+" -t "+tplDir+" --id hot-filter")
	}

	if out := scan(); !strings.Contains(out, "hot-dir-filter-marker") {
		t.Fatalf("the hotdir subtree was not scanned before the filter:\n%s", out)
	}

	sdkproton.AddInstanceFilterDir("hotdir")
	if out := scan(); strings.Contains(out, "hot-dir-filter-marker") {
		t.Fatalf("the instance directory filter did not skip hotdir:\n%s", out)
	}

	sdkproton.RemoveInstanceFilterDir("hotdir")
	if out := scan(); !strings.Contains(out, "hot-dir-filter-marker") {
		t.Fatalf("removing the instance directory filter did not restore the scan:\n%s", out)
	}
}

// -t is per-call: its template is visible for that invocation and gone from
// the next one, which then sees the instance layer instead.
func TestE2E_ProtonTemplatePathPerCallNoResidue(t *testing.T) {
	bash, dir := e2eBash(t)
	t.Cleanup(func() { _ = sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil) })
	path := writeFile(t, dir, "hot-secret.txt", "hot-call-marker-xyz\n")
	tplDir := t.TempDir()
	writeFile(t, tplDir, "hot-call.yaml",
		string(protonTemplate("hot-call", "Hot Per-Call Rule", "hot-call-marker-xyz")))

	out := run(t, bash, "proton -i "+path+" -t "+tplDir+" --id hot-call")
	if !strings.Contains(out, "Hot Per-Call Rule") {
		t.Fatalf("the per-call -t template did not run:\n%s", out)
	}

	out = run(t, bash, "proton -i "+path)
	if strings.Contains(out, "hot-call-marker-xyz") {
		t.Fatalf("-t leaked into the next call:\n%s", out)
	}

	// The same template as an instance entry is visible without -t.
	if err := sdkproton.AddInstanceTemplate(sdkproton.CategoryKeys, "hot-call",
		protonTemplate("hot-call", "Hot Instance Rule", "hot-call-marker-xyz")); err != nil {
		t.Fatalf("AddInstanceTemplate: %v", err)
	}
	out = run(t, bash, "proton -i "+path+" --id hot-call")
	if !strings.Contains(out, "Hot Instance Rule") {
		t.Fatalf("the instance template did not run without -t:\n%s", out)
	}
}

// The proton command's built-in templates come from the engine resource set
// (tools/proton/resources), not from a library fallback: the rules repo's
// found_keys corpus has four ids the spray library's embedded snapshot does
// not (kubeconfig among them), and found_spray has no library fallback at all.
func TestE2E_ProtonBuiltinCategoriesFromEngineResources(t *testing.T) {
	bash, _ := e2eBash(t)

	out := run(t, bash, "proton --template-list -c keys")
	if !strings.Contains(out, "kubeconfig") {
		t.Fatalf("the engine found_keys corpus is not what -c keys lists:\n%s", out)
	}

	out = run(t, bash, "proton --template-list -c spray")
	if !strings.Contains(out, "spray-aws-access-key") {
		t.Fatalf("the engine found_spray corpus is not what -c spray lists:\n%s", out)
	}
}
