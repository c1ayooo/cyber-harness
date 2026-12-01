package engine

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	sdktypes "github.com/chainreactors/sdk/pkg/types"
	"gopkg.in/yaml.v3"
)

// 4zrcin docs/rules.md step 1 and ticket 37-03. gogo keeps two copies of the
// template set: the map the exploit scan selects from and the chain executor
// it walks, both built once in Init from the sdk neutron engine. These tests
// pin that a POC changed in the sdk engine reaches the next gogo exploit run —
// `gogo -e`/`-E` and the gogo stage of `scan` read these copies.

// hotPocForPath is a POC that asks the target for one path and matches the
// status, tagged http so the exploit scan selects it for every HTTP target.
func hotPocForPath(id, path string) string {
	return "id: " + id + "\ninfo:\n  name: " + id + "\n  severity: info\n  tags: http\nhttp:\n  - method: GET\n    path:\n      - \"{{BaseURL}}" + path + "\"\n    matchers:\n      - type: status\n        status:\n          - 200\n"
}

// hotRecorder is the fake target: it answers every request and remembers the
// paths it was asked for, so a test can tell "the scan ran and tried this POC"
// from "the scan reported nothing".
type hotRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *hotRecorder) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	r.paths = append(r.paths, request.URL.Path)
	r.mu.Unlock()
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte("<html><body>" + hotMarker + "</body></html>"))
}

func (r *hotRecorder) hit(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.paths, path)
}

func (r *hotRecorder) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.paths...)
}

func (r *hotRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = nil
}

func hotRecorderServer(t *testing.T) (*hotRecorder, *httptest.Server) {
	t.Helper()
	recorder := &hotRecorder{}
	server := httptest.NewServer(recorder)
	t.Cleanup(server.Close)
	return recorder, server
}

// reapplyTemplates is the call the rule hot-reload brick makes after a POC
// change: the sdk engine already holds the new set, and gogo has to take it
// before the next exploit run.
func reapplyTemplates(t *testing.T, set *Set) {
	t.Helper()
	if err := set.Gogo.ReapplyNeutron(); err != nil {
		t.Fatalf("ReapplyNeutron: %v", err)
	}
}

// hotGogoExploit runs one gogo exploit pass (the mode `gogo -e` and the gogo
// stage of `scan` use) against the server and returns the number of results.
func hotGogoExploit(t *testing.T, set *Set, server *httptest.Server) int {
	t.Helper()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	results, err := GogoScanStream(ctx, set.Gogo, GogoOptions{Target: host, Ports: port, Threads: 1, Timeout: 10, Exploit: "auto"})
	if err != nil {
		t.Fatalf("GogoScanStream: %v", err)
	}
	count := 0
	for result := range results {
		if result != nil {
			count++
		}
	}
	return count
}

// firstBuiltInPocID names a POC the node started with, for the cover case.
func firstBuiltInPocID(t *testing.T, set *Set) string {
	t.Helper()
	var builtins []*sdktypes.Template
	if err := yaml.Unmarshal(set.Resources.GogoConfig("neutron"), &builtins); err != nil {
		t.Fatal(err)
	}
	for _, tpl := range builtins {
		if tpl != nil && tpl.Id != "" {
			return tpl.Id
		}
	}
	t.Fatal("the node started without POCs")
	return ""
}

// A POC added to the running neutron engine is tried by the next gogo exploit
// run. gogo built its template map and chain executor in Init, before the POC
// existed, so nothing would carry it there without the hand-off.
func TestHotPocIsTriedByTheNextGogoExploit(t *testing.T) {
	set := hotSet(t)
	if set.Gogo == nil {
		t.Fatal("the gogo engine is not available")
	}
	recorder, server := hotRecorderServer(t)
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, hotPocForPath("hot-poc-exploit", "/hot-poc-exploit"))); err != nil {
		t.Fatalf("AddPocsFile: %v", err)
	}
	reapplyTemplates(t, set)
	if count := hotGogoExploit(t, set, server); count == 0 {
		t.Fatal("the gogo exploit run reported no result for an open target")
	}
	if !recorder.hit("/hot-poc-exploit") {
		t.Fatalf("the gogo exploit run did not try the added POC; requests: %v", recorder.seen())
	}
}

// The same holds for a change after another one: every POC added later reaches
// the exploit run, not just the first.
func TestHotSecondPocIsTriedByTheNextGogoExploit(t *testing.T) {
	set := hotSet(t)
	if set.Gogo == nil {
		t.Fatal("the gogo engine is not available")
	}
	recorder, server := hotRecorderServer(t)
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, hotPocForPath("hot-poc-one", "/hot-poc-one"))); err != nil {
		t.Fatalf("AddPocsFile: %v", err)
	}
	reapplyTemplates(t, set)
	if count := hotGogoExploit(t, set, server); count == 0 || !recorder.hit("/hot-poc-one") {
		t.Fatalf("the first exploit run reported %d results and requests %v; want /hot-poc-one", count, recorder.seen())
	}
	recorder.reset()
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, hotPocForPath("hot-poc-two", "/hot-poc-two"))); err != nil {
		t.Fatalf("AddPocsFile: %v", err)
	}
	reapplyTemplates(t, set)
	if count := hotGogoExploit(t, set, server); count == 0 || !recorder.hit("/hot-poc-two") {
		t.Fatalf("the exploit run after the second add reported %d results and requests %v; want /hot-poc-two", count, recorder.seen())
	}
}

// A POC taken out of the running engine is not tried by the next exploit run.
func TestHotRemovedPocIsNotTriedByTheNextGogoExploit(t *testing.T) {
	set := hotSet(t)
	if set.Gogo == nil {
		t.Fatal("the gogo engine is not available")
	}
	recorder, server := hotRecorderServer(t)
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, hotPocForPath("hot-poc-removed", "/hot-poc-removed"))); err != nil {
		t.Fatalf("AddPocsFile: %v", err)
	}
	reapplyTemplates(t, set)
	if count := hotGogoExploit(t, set, server); count == 0 || !recorder.hit("/hot-poc-removed") {
		t.Fatalf("the first exploit run reported %d results and requests %v; want /hot-poc-removed", count, recorder.seen())
	}
	if err := set.Neutron.RemovePocs("hot-poc-removed"); err != nil {
		t.Fatalf("RemovePocs: %v", err)
	}
	reapplyTemplates(t, set)
	recorder.reset()
	if count := hotGogoExploit(t, set, server); count == 0 {
		t.Fatal("the exploit run after the removal reported no result for an open target")
	}
	if recorder.hit("/hot-poc-removed") {
		t.Fatalf("the exploit run still tried the removed POC; requests: %v", recorder.seen())
	}
}

// Covering a built-in id runs the instance version in the next exploit run:
// the brick takes the built-in out before it adds the file, so the engine
// holds one template with that id.
func TestHotCoveredPocRunsTheInstanceVersionInTheNextGogoExploit(t *testing.T) {
	set := hotSet(t)
	if set.Gogo == nil {
		t.Fatal("the gogo engine is not available")
	}
	builtin := firstBuiltInPocID(t, set)
	recorder, server := hotRecorderServer(t)
	if err := set.Neutron.RemovePocs(builtin); err != nil {
		t.Fatalf("RemovePocs: %v", err)
	}
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, hotPocForPath(builtin, "/hot-poc-cover"))); err != nil {
		t.Fatalf("AddPocsFile: %v", err)
	}
	reapplyTemplates(t, set)
	if count := hotGogoExploit(t, set, server); count == 0 {
		t.Fatal("the gogo exploit run reported no result for an open target")
	}
	if !recorder.hit("/hot-poc-cover") {
		t.Fatalf("the exploit run did not run the instance version covering %q; requests: %v", builtin, recorder.seen())
	}
}
