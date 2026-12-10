//go:build arsenal_embed

package assembly

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	crtm "github.com/chainreactors/crtm/pkg"
	arsenalext "github.com/chainreactors/cyber/exts/arsenal"
)

// TestEmbeddedToolsRunOffline releases every tool the bundle selected for this
// target and runs a version command on each. The bundle is the build input; no
// download happens here, and the test disables Go's HTTP transport as a guard.
// Run it in a network namespace (unshare -n) to prove the subprocesses need no
// network either: every tool is a local executable and a version flag touches
// nothing remote.
func TestEmbeddedToolsRunOffline(t *testing.T) {
	old := http.DefaultTransport
	http.DefaultTransport = offlineTransport{}
	t.Cleanup(func() { http.DefaultTransport = old })

	bundle, err := EmbeddedBundle()
	if err != nil {
		t.Fatal(err)
	}
	if bundle == nil {
		t.Skip("this build does not embed a bundle")
	}
	arsenal, err := arsenalext.New(filepath.Join(t.TempDir(), "arsenal"), ToolSpec.ManagerOption(bundle))
	if err != nil {
		t.Fatal(err)
	}
	if err := arsenal.Manager.Prepare(context.Background()); err != nil {
		t.Fatalf("release the bundle: %v", err)
	}
	selection := ToolSpec.ToolsFor(crtm.CurrentTarget())
	if len(selection) == 0 {
		t.Fatal("bundle selected no tools for this target")
	}
	for name := range selection {
		path := filepath.Join(arsenal.BinPath(), crtm.BinaryName(name))
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("%s was not released: %v", name, err)
		}
		if info.Size() == 0 {
			t.Fatalf("%s was released empty", name)
		}
		out, err := versionOutput(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%s: %s", name, strings.TrimSpace(out))
	}
}

// versionOutput tries the long flag first, then the single-dash forms a few
// tools (radare2/rizin) use. A version run is the minimum proof that the
// released executable actually starts.
func versionOutput(path string) (string, error) {
	var last string
	for _, flag := range []string{"--version", "-version", "-v"} {
		out, err := exec.Command(path, flag).CombinedOutput()
		if err == nil && strings.TrimSpace(string(out)) != "" {
			return string(out), nil
		}
		last = strings.TrimSpace(string(out))
	}
	return "", &versionError{path: path, last: last}
}

type versionError struct {
	path string
	last string
}

func (e *versionError) Error() string {
	if e.last == "" {
		return e.path + ": no version output from --version, -version or -v"
	}
	return e.path + ": no version command succeeded; last output: " + e.last
}
