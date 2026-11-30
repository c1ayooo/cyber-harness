package engine

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	spraycore "github.com/chainreactors/spray/core"
	"github.com/chainreactors/utils/parsers"
)

// The model-facing spray pseudo-command runs spraycore.RunWithArgs, the same
// path tools/spray uses: option.Prepare -> LoadDynamicFingers -> pkg.LoadFingers.
// The sdk injects the live finger engine, but that rebuild used to throw it
// away. The command must see the instance engine, and every later change must
// be visible on the next call: Reload replaces the sdk container, so the runtime
// source must read the current container, not a snapshot.
const (
	sprayHotFingerA = "spray-hot-finger-a"
	sprayHotFingerB = "spray-hot-finger-b"
	sprayHotFingerC = "spray-hot-custom"
	sprayMarkerA    = "spray-command-marker-a-4f2d"
	sprayMarkerB    = "spray-command-marker-b-8c1e"
	sprayMarkerC    = "spray-command-marker-c-6a9d"
)

func sprayFingerRule(name, marker string) string {
	return "- name: " + name + "\n  rule:\n    - regexps:\n        body:\n          - " + marker + "\n"
}

func sprayMarkerServer(t *testing.T, marker string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html><body>"+marker+"</body></html>")
	}))
	t.Cleanup(server.Close)
	return server
}

// runSprayCommand drives the pseudo-command's path: install the resource
// provider, keep the engine's defaults, and collect the JSON result lines the
// command writes.
func runSprayCommand(t *testing.T, set *Set, url string, extra ...string) []string {
	t.Helper()
	args := append([]string{"-u", url, "--finger", "-j", "--no-bar", "--no-stat", "--client", "req"}, extra...)
	var out bytes.Buffer
	var mu sync.Mutex
	opts := spraycore.RunOptions{
		Output:        &out,
		DefaultConfig: ".spray.yaml",
		BeforePrepare: func(option *spraycore.Option) error {
			if set.Spray != nil {
				set.Spray.InstallResourceProvider()
			}
			if option != nil {
				option.Quiet = true
			}
			return nil
		},
		AfterPrepare: func(_ *spraycore.Option) error {
			if set.Spray != nil {
				return set.Spray.Init()
			}
			return nil
		},
		OnResult: func(result *parsers.SprayResult) {
			if result == nil {
				return
			}
			mu.Lock()
			out.WriteString(result.ToJson())
			out.WriteByte('\n')
			mu.Unlock()
		},
	}
	if err := spraycore.RunWithArgs(context.Background(), args, opts); err != nil {
		t.Fatalf("spray pseudo-command: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	text := strings.TrimSpace(out.String())
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func hasSprayFramework(lines []string, name string) bool {
	for _, line := range lines {
		if strings.Contains(line, name) {
			return true
		}
	}
	return false
}

func TestSprayCommandSeesInstanceFingerChanges(t *testing.T) {
	set := hotSet(t)
	ctx := context.Background()

	// 1. First change: a finger added to the running engine is visible to the
	// next pseudo-command. Before the fix this fails because LoadFingers
	// rebuilds from the resource bytes and overwrites the injected engine.
	if err := set.Fingers.AddFingersFile(hotRuleFile(t, sprayFingerRule(sprayHotFingerA, sprayMarkerA))); err != nil {
		t.Fatalf("AddFingersFile: %v", err)
	}
	if err := set.Fingers.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	serverA := sprayMarkerServer(t, sprayMarkerA)
	if lines := runSprayCommand(t, set, serverA.URL); !hasSprayFramework(lines, sprayHotFingerA) {
		t.Fatalf("spray command did not report %s after the first add; output=%q", sprayHotFingerA, lines)
	}

	// 2. Second change: adding another finger after the first Reload must work
	// too; a snapshot taken at the first change would miss it.
	if err := set.Fingers.AddFingersFile(hotRuleFile(t, sprayFingerRule(sprayHotFingerB, sprayMarkerB))); err != nil {
		t.Fatalf("second AddFingersFile: %v", err)
	}
	if err := set.Fingers.Reload(ctx); err != nil {
		t.Fatalf("second Reload: %v", err)
	}
	serverB := sprayMarkerServer(t, sprayMarkerB)
	if lines := runSprayCommand(t, set, serverB.URL); !hasSprayFramework(lines, sprayHotFingerB) {
		t.Fatalf("spray command did not report %s after the second add; output=%q", sprayHotFingerB, lines)
	}

	// 3. Delete: the finger stops matching on the next call.
	if err := set.Fingers.RemoveFingers(sprayHotFingerB); err != nil {
		t.Fatalf("RemoveFingers: %v", err)
	}
	if err := set.Fingers.Reload(ctx); err != nil {
		t.Fatalf("delete Reload: %v", err)
	}
	if lines := runSprayCommand(t, set, serverB.URL); hasSprayFramework(lines, sprayHotFingerB) {
		t.Fatalf("spray command still reported %s after the delete; output=%q", sprayHotFingerB, lines)
	}

	// 4. Rewrite: the same name with a new rule matches the new marker. The
	// server serves only the new marker, so a stale rule cannot match.
	if err := set.Fingers.RemoveFingers(sprayHotFingerA); err != nil {
		t.Fatalf("rewrite RemoveFingers: %v", err)
	}
	if err := set.Fingers.AddFingersFile(hotRuleFile(t, sprayFingerRule(sprayHotFingerA, sprayMarkerC))); err != nil {
		t.Fatalf("rewrite AddFingersFile: %v", err)
	}
	if err := set.Fingers.Reload(ctx); err != nil {
		t.Fatalf("rewrite Reload: %v", err)
	}
	serverC := sprayMarkerServer(t, sprayMarkerC)
	if lines := runSprayCommand(t, set, serverC.URL); !hasSprayFramework(lines, sprayHotFingerA) {
		t.Fatalf("spray command did not report the rewritten %s; output=%q", sprayHotFingerA, lines)
	}

	// 5. --finger-file still stacks its per-call finger on the runtime engine,
	// next to the instance finger.
	custom := hotRuleFile(t, sprayFingerRule(sprayHotFingerC, sprayMarkerC))
	lines := runSprayCommand(t, set, serverC.URL, "--finger-file", custom)
	if !hasSprayFramework(lines, sprayHotFingerC) {
		t.Fatalf("--finger-file did not add its finger; output=%q", lines)
	}
	if !hasSprayFramework(lines, sprayHotFingerA) {
		t.Fatalf("--finger-file dropped the instance finger; output=%q", lines)
	}

	// 6. The custom file is per-call: the next call without the flag must not
	// see it, while the instance finger stays. The live sdk container must not
	// be written by a per-call flag.
	lines = runSprayCommand(t, set, serverC.URL)
	if hasSprayFramework(lines, sprayHotFingerC) {
		t.Fatalf("--finger-file leaked into the next call; output=%q", lines)
	}
	if !hasSprayFramework(lines, sprayHotFingerA) {
		t.Fatalf("the instance finger disappeared after the --finger-file call; output=%q", lines)
	}
}
