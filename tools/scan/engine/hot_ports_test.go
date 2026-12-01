package engine

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	fingersresources "github.com/chainreactors/fingers/resources"
	gogocore "github.com/chainreactors/gogo/v2/core"
	gogopkg "github.com/chainreactors/gogo/v2/pkg"
	spraypkg "github.com/chainreactors/spray/pkg"
	"github.com/chainreactors/utils"
	"github.com/chainreactors/utils/parsers"
)

// 4zrcin ticket 37-10. The port table is three process globals in three
// libraries and the workflows are rebuilt from the resource bytes on every
// gogo call. These tests drive the pseudo-command path (gogocore.RunWithArgs)
// and pin that a hot preset is scanned by the next `gogo -p <name>`, a hot
// workflow run by the next `gogo -w <name>`, and that one write reaches all
// three port tables.

// hotPortTarget is an HTTP target on a random port; gogo's OnResult tells the
// test which targets it scanned.
func hotPortTarget(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>hot-port-target</body></html>"))
	}))
	t.Cleanup(server.Close)
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// runGogo runs the pseudo-command the way tools/gogo calls it: RunWithArgs with
// the call's output and result callback.
func runGogo(t *testing.T, args ...string) ([]string, error) {
	t.Helper()
	var buf bytes.Buffer
	var mu sync.Mutex
	var targets []string
	opts := gogocore.RunOptions{
		Output: &buf,
		OnResult: func(result *parsers.GOGOResult) {
			mu.Lock()
			targets = append(targets, result.GetTarget())
			mu.Unlock()
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	err := gogocore.RunWithArgs(ctx, append([]string{"-t", "1", "--timeout", "2", "-q"}, args...), opts)
	return targets, err
}

// A port preset added to the instance layer is scanned by the next
// `gogo -p <name>`; a rewrite moves the scan to the new port, and a removal
// takes the preset out of the layer.
func TestHotPortPresetIsScannedByTheNextGogoCall(t *testing.T) {
	first := hotPortTarget(t)
	AddPortPreset(&utils.PortConfig{Name: "brick-ports", Ports: []string{first}})
	t.Cleanup(func() { RemovePortPreset("brick-ports") })

	targets, err := runGogo(t, "-i", "127.0.0.1", "-p", "brick-ports")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(targets, "127.0.0.1:"+first) {
		t.Fatalf("the call did not scan the added preset (port %s); targets: %v", first, targets)
	}

	// A call with no change in between must still see it: the previous call
	// rebuilt the port table from the resource bytes.
	targets, err = runGogo(t, "-i", "127.0.0.1", "-p", "brick-ports")
	if err != nil {
		t.Fatalf("the repeated call failed: %v", err)
	}
	if !slices.Contains(targets, "127.0.0.1:"+first) {
		t.Fatalf("the preset did not survive the previous call's rebuild; targets: %v", targets)
	}

	// Second change: rewrite the preset onto another port.
	second := hotPortTarget(t)
	AddPortPreset(&utils.PortConfig{Name: "brick-ports", Ports: []string{second}})
	targets, err = runGogo(t, "-i", "127.0.0.1", "-p", "brick-ports")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(targets, "127.0.0.1:"+second) {
		t.Fatalf("the call did not scan the rewritten preset (port %s); targets: %v", second, targets)
	}

	// Removal: the preset is gone from the layer; the name no longer resolves
	// to a port, so nothing is scanned.
	RemovePortPreset("brick-ports")
	if len(InstancePortPresets()) != 0 {
		t.Fatalf("the removed preset is still in the layer: %v", InstancePortPresets())
	}
	targets, _ = runGogo(t, "-i", "127.0.0.1", "-p", "brick-ports")
	if slices.Contains(targets, "127.0.0.1:"+second) || slices.Contains(targets, "127.0.0.1:"+first) {
		t.Fatalf("the call still scanned the removed preset; targets: %v", targets)
	}
}

// A workflow added to the instance layer is what the next `gogo -w <name>`
// runs; a rewrite changes the next run, and a removal takes it out.
func TestHotWorkflowIsRunByTheNextGogoCall(t *testing.T) {
	first := hotPortTarget(t)
	gogopkg.AddInstanceWorkflow(&gogopkg.Workflow{Name: "brick-workflow", Ports: first})
	t.Cleanup(func() { gogopkg.RemoveInstanceWorkflows("brick-workflow") })

	targets, err := runGogo(t, "-i", "127.0.0.1", "-w", "brick-workflow")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(targets, "127.0.0.1:"+first) {
		t.Fatalf("the call did not run the added workflow (port %s); targets: %v", first, targets)
	}

	// Second change: rewrite the workflow onto another port.
	second := hotPortTarget(t)
	gogopkg.RemoveInstanceWorkflows("brick-workflow")
	gogopkg.AddInstanceWorkflow(&gogopkg.Workflow{Name: "brick-workflow", Ports: second})
	targets, err = runGogo(t, "-i", "127.0.0.1", "-w", "brick-workflow")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(targets, "127.0.0.1:"+second) {
		t.Fatalf("the call did not run the rewritten workflow (port %s); targets: %v", second, targets)
	}

	// Removal: the name resolves to no workflow any more.
	gogopkg.RemoveInstanceWorkflows("brick-workflow")
	if got := gogopkg.InstanceWorkflows(); len(got) != 0 {
		t.Fatalf("the removed workflow is still in the layer: %v", got)
	}
	targets, _ = runGogo(t, "-i", "127.0.0.1", "-w", "brick-workflow")
	if slices.Contains(targets, "127.0.0.1:"+second) {
		t.Fatalf("the call still ran the removed workflow; targets: %v", targets)
	}
}

// One write reaches all three port tables: gogo's utils.PrePort, spray's
// pkg.PortPreset and zombie's fingers/resources.PrePort.
func TestOnePortPresetIsReadableInAllThreeEngines(t *testing.T) {
	port := hotPortTarget(t)
	AddPortPreset(&utils.PortConfig{Name: "brick-shared", Ports: []string{port}})
	t.Cleanup(func() { RemovePortPreset("brick-shared") })

	for name, preset := range map[string]*utils.PortPreset{
		"gogo":   utils.PrePort,
		"spray":  spraypkg.PortPreset,
		"zombie": fingersresources.PrePort,
	} {
		if preset == nil {
			t.Fatalf("%s has no port table", name)
		}
		got := preset.ChoicePort("brick-shared")
		if len(got) != 1 || got[0] != port {
			t.Fatalf("%s resolved brick-shared to %v, want [%s]", name, got, port)
		}
	}
}
