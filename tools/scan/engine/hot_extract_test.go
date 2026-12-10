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

	gogocore "github.com/chainreactors/gogo/v2/core"
	gogopkg "github.com/chainreactors/gogo/v2/pkg"
	"github.com/chainreactors/utils/parsers"
)

// 4zrcin ticket 37-11b. The extract presets are loaded into gogo only on
// demand upstream (-P extract); the sdk path never loads them, so
// `--extract <preset name>` compiled the name as a regular expression. These
// tests drive the pseudo-command path (gogocore.RunWithArgs) and pin that the
// presets are there for the next call, that an instance preset is used, and
// that a per-call literal does not outlive its call.

// hotExtractTarget is an HTTP target with a given body; gogo's OnResult
// carries what each result extracted.
func hotExtractTarget(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// runGogoExtracts runs the pseudo-command the way tools/gogo calls it and
// returns the extracts of every result, keyed the way gogo keys them (the
// extractor's name).
func runGogoExtracts(t *testing.T, args ...string) (map[string][]string, []string, error) {
	t.Helper()
	var buf bytes.Buffer
	var mu sync.Mutex
	extracts := map[string][]string{}
	var targets []string
	opts := gogocore.RunOptions{
		Output: &buf,
		OnResult: func(result *parsers.GOGOResult) {
			mu.Lock()
			defer mu.Unlock()
			targets = append(targets, result.GetTarget())
			for name, values := range result.Extracteds {
				extracts[name] = append(extracts[name], values...)
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	err := gogocore.RunWithArgs(ctx, append([]string{"-t", "1", "--timeout", "2", "-q"}, args...), opts)
	return extracts, targets, err
}

// A built-in extract preset resolves by name on the next gogo call: the sdk
// path never called LoadExtractor, so without the auto-load the name was
// compiled as a regular expression and nothing was extracted.
func TestBuiltinExtractPresetIsLoadedForTheNextGogoCall(t *testing.T) {
	port := hotExtractTarget(t, "<html><body>contact: hot@example.com</body></html>")
	extracts, targets, err := runGogoExtracts(t, "-i", "127.0.0.1", "-p", port, "--extract", "mail")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(targets, "127.0.0.1:"+port) {
		t.Fatalf("the scan did not reach the target; targets: %v", targets)
	}
	if !slices.Contains(extracts["mail"], "hot@example.com") {
		t.Fatalf("the call did not extract with the built-in 'mail' preset; extracts: %v", extracts)
	}
}

// An instance extract preset is what the next `gogo --extract <name>` uses; a
// rewrite, a rebuild (the -P extract pass reloads the presets) and a removal
// each take effect on the call after.
func TestHotExtractPresetIsUsedByTheNextGogoCall(t *testing.T) {
	port := hotExtractTarget(t, "<html><body>id=brick1234 and brick5678</body></html>")
	if err := gogopkg.AddInstanceExtract(&parsers.Extractor{Name: "brick-extract", Regexps: []string{"brick[0-9]{4}"}}); err != nil {
		t.Fatalf("AddInstanceExtract: %v", err)
	}
	t.Cleanup(func() { gogopkg.RemoveInstanceExtract("brick-extract") })

	extracts, _, err := runGogoExtracts(t, "-i", "127.0.0.1", "-p", port, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(extracts["brick-extract"], "brick1234") {
		t.Fatalf("the call did not use the added preset; extracts: %v", extracts)
	}

	// Second change: rewrite the preset in place.
	if err := gogopkg.AddInstanceExtract(&parsers.Extractor{Name: "brick-extract", Regexps: []string{"brick[0-9]{3}"}}); err != nil {
		t.Fatalf("AddInstanceExtract: %v", err)
	}
	extracts, _, err = runGogoExtracts(t, "-i", "127.0.0.1", "-p", port, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(extracts["brick-extract"], "brick567") || slices.Contains(extracts["brick-extract"], "brick1234") {
		t.Fatalf("the rewritten preset did not take effect; extracts: %v", extracts)
	}

	// A preset reload (what the -P extract pass does) must keep the instance
	// entry: it lives in the layer, not in the resource bytes.
	if _, _, err := runGogoExtracts(t, "-P", "extract"); err != nil {
		t.Fatalf("the -P extract pass failed: %v", err)
	}
	extracts, _, err = runGogoExtracts(t, "-i", "127.0.0.1", "-p", port, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(extracts["brick-extract"], "brick567") {
		t.Fatalf("the instance preset did not survive the preset reload; extracts: %v", extracts)
	}

	// Removal: the name no longer resolves to a preset, so the call extracts
	// nothing under it.
	gogopkg.RemoveInstanceExtract("brick-extract")
	extracts, _, err = runGogoExtracts(t, "-i", "127.0.0.1", "-p", port, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if len(extracts["brick-extract"]) != 0 {
		t.Fatalf("the removed preset still extracted; extracts: %v", extracts)
	}
}

// A per-call literal --extract regexp does not outlive its call.
func TestExtractSelectionDoesNotOutliveTheCall(t *testing.T) {
	port := hotExtractTarget(t, "<html><body>token=hotliteral123</body></html>")
	first, _, err := runGogoExtracts(t, "-i", "127.0.0.1", "-p", port, "--extract", "hotliteral[0-9]{3}")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if !slices.Contains(first["hotliteral[0-9]{3}"], "hotliteral123") {
		t.Fatalf("the literal --extract did not extract; extracts: %v", first)
	}

	second, _, err := runGogoExtracts(t, "-i", "127.0.0.1", "-p", port)
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("the literal selection outlived its call; extracts: %v", second)
	}
}
