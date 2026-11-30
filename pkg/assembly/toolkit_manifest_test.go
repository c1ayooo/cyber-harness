package assembly

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	crtm "github.com/chainreactors/crtm/pkg"
)

const testCatalog = `- name: alpha
  version: 1.0.0
  repo: example/alpha
  asset_pattern: alpha_{version}_{os}_{arch}.zip
  platforms:
    linux/amd64: {}
    windows/amd64: {}
- name: beta
  version: 2.0.0
  repo: example/beta
  asset_pattern: beta_{version}_{os}_{arch}.zip
  platforms:
    linux/amd64: {}
    windows/amd64: {}
- name: winonly
  version: 3.0.0
  repo: example/winonly
  asset_pattern: winonly_{version}_{os}_{arch}.zip
  platforms:
    windows/amd64: {}
`

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture writes the catalog and one manifest into a temp directory and returns
// both paths. Every test gets its own files: a shared fixture would hide the
// per-manifest validation this package exists for.
func fixture(t *testing.T, manifest string) (catalog, manifestPath string) {
	t.Helper()
	dir := t.TempDir()
	catalog = filepath.Join(dir, "catalog.yaml")
	manifestPath = filepath.Join(dir, "tools.yaml")
	writeFile(t, catalog, testCatalog)
	writeFile(t, manifestPath, manifest)
	return catalog, manifestPath
}

func TestLoadCommonSelectionForBothTargets(t *testing.T) {
	catalog, manifest := fixture(t, "id: standard\ntools: [alpha, beta]\n")
	for _, target := range []crtm.Target{{GOOS: "linux", GOARCH: "amd64"}, {GOOS: "windows", GOARCH: "amd64"}} {
		plan, err := LoadToolkitManifest(manifest, catalog, target)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if got, want := len(plan.Tools), 2; got != want {
			t.Fatalf("%s: %d tools, want %d", target, got, want)
		}
		if plan.Tools[0].Name != "alpha" || plan.Tools[0].Version != "1.0.0" {
			t.Fatalf("%s: first tool %+v", target, plan.Tools[0])
		}
		if plan.Target != target.String() {
			t.Fatalf("target %q, want %q", plan.Target, target)
		}
	}
}

// A tool the catalog only publishes for Windows must be explicitly scoped to
// that platform: a Linux build that silently drops it would ship a node whose
// manifest promised a tool it does not carry.
func TestLoadPlatformScopedTool(t *testing.T) {
	catalog, manifest := fixture(t, `id: full
tools: [alpha, beta]
platforms:
  windows/amd64: [winonly]
`)
	linux, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if len(linux.Tools) != 2 {
		t.Fatalf("linux plan: %+v", linux.Tools)
	}
	windows, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "windows", GOARCH: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if len(windows.Tools) != 3 || windows.Tools[2].Name != "winonly" {
		t.Fatalf("windows plan: %+v", windows.Tools)
	}
}

// Selecting a Windows-only tool for everyone is a manifest error, and the error
// must name every unavailable tool instead of failing on the first download.
func TestLoadNamesEveryUnavailableTool(t *testing.T) {
	catalog, manifest := fixture(t, "id: broken\ntools: [alpha, winonly]\n")
	_, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"})
	if err == nil {
		t.Fatal("expected an unsupported-platform error")
	}
	if !strings.Contains(err.Error(), "winonly") || !strings.Contains(err.Error(), "linux/amd64") {
		t.Fatalf("error should name the tool and target: %v", err)
	}
	if strings.Contains(err.Error(), "alpha") {
		t.Fatalf("error should not blame the supported tool: %v", err)
	}
}

func TestLoadRejectsUnknownTool(t *testing.T) {
	catalog, manifest := fixture(t, "id: bad\ntools: [alpha, nope]\n")
	if _, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown tool should be named: %v", err)
	}
}

func TestLoadRejectsEmptySelection(t *testing.T) {
	catalog, manifest := fixture(t, "id: empty\n")
	if _, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"}); err == nil {
		t.Fatal("an empty manifest must not produce an empty bundle")
	}
}

func TestLoadRejectsManifestCatalog(t *testing.T) {
	catalog, manifest := fixture(t, "id: custom\ncatalog: ./other.yaml\ntools: [alpha]\n")
	if _, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"}); err == nil {
		t.Fatal("the operator manifest must not override the engine catalog")
	}
}

func TestLoadSupportsAddingAndRemovingTools(t *testing.T) {
	catalog, manifest := fixture(t, "id: one\ntools: [alpha]\n")
	one, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Tools) != 1 {
		t.Fatalf("one-tool plan: %+v", one.Tools)
	}
	writeFile(t, manifest, "id: two\ntools: [alpha, beta]\n")
	two, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if len(two.Tools) != 2 {
		t.Fatalf("two-tool plan: %+v", two.Tools)
	}
}

func TestLoadHonorsVersionOverride(t *testing.T) {
	catalog, manifest := fixture(t, "id: pinned\ntools:\n  alpha: 1.5.0\n")
	plan, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Tools[0].Version != "1.5.0" {
		t.Fatalf("version override ignored: %+v", plan.Tools[0])
	}
}

// The generated spec is what crtm-bundle consumes; it must resolve on its own
// (absolute catalog path) and carry exactly the planned versions.
func TestWriteSpecRoundTrips(t *testing.T) {
	catalog, manifest := fixture(t, "id: roundtrip\ntools: [alpha, beta]\n")
	plan, err := LoadToolkitManifest(manifest, catalog, crtm.Target{GOOS: "linux", GOARCH: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "bundle.yaml")
	if err := plan.WriteSpec(out); err != nil {
		t.Fatal(err)
	}
	spec, err := crtm.LoadBundleSpec(out)
	if err != nil {
		t.Fatal(err)
	}
	if spec.ID != "roundtrip" {
		t.Fatalf("id %q", spec.ID)
	}
	got := spec.ToolsFor(crtm.Target{GOOS: "linux", GOARCH: "amd64"})
	if len(got) != 2 || got["alpha"] != "1.0.0" || got["beta"] != "2.0.0" {
		t.Fatalf("resolved selection: %+v", got)
	}
}
