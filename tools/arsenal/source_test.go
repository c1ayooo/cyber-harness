package arsenal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	crtm "github.com/chainreactors/crtm/pkg"
)

// The listing must say where an installed binary came from: a tool restored
// from the application's embedded bundle is not the same fact as one the
// operator installed from GitHub at runtime. The manager keeps that
// provenance in the install manifest, not in its public API, so the command
// reads the same state file the manager writes.
func TestListMarksEmbeddedAndRuntimeInstalls(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Installed binaries exist for both rows; only the manifest tells them apart.
	for _, name := range []string{"rg", "gogo"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("binary"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{
		"rg":   {"version": "15.2.0", "source": "bundle", "managed_by": "cyber-scan"},
		"gogo": {"version": "2.15.0", "source": "github"}
	}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(dir, crtm.ManagerOption{})
	if err != nil {
		t.Fatal(err)
	}

	out := run(t, &command{mgr: mgr}, "list")
	lines := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		for _, name := range []string{"rg", "gogo", "nuclei"} {
			if strings.Contains(line, " "+name+" ") {
				lines[name] = line
			}
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(lines["rg"]), "# v15.2.0") {
		t.Fatalf("bundle-managed rg should carry the embedded marker: %q", lines["rg"])
	}
	if !strings.HasPrefix(strings.TrimSpace(lines["gogo"]), "* v2.15.0") {
		t.Fatalf("runtime-installed gogo should carry the installed marker: %q", lines["gogo"])
	}
	if strings.HasPrefix(strings.TrimSpace(lines["nuclei"]), "#") || strings.HasPrefix(strings.TrimSpace(lines["nuclei"]), "*") {
		t.Fatalf("a tool with no installed binary has no source marker: %q", lines["nuclei"])
	}
	if !strings.Contains(out, "2/") || !strings.Contains(out, " installed") {
		t.Fatalf("both markers still count as installed: %q", out)
	}
}

// A missing or malformed manifest must not turn every tool into "embedded":
// the listing falls back to the plain installed marker.
func TestListWithoutManifestKeepsInstalledMarker(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "rg"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(dir, crtm.ManagerOption{})
	if err != nil {
		t.Fatal(err)
	}
	out := run(t, &command{mgr: mgr}, "list")
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, " rg ") && !strings.HasPrefix(strings.TrimSpace(line), "*") {
			t.Fatalf("rg should keep the installed marker: %q", line)
		}
	}
}
