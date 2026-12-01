package rules

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/tools/scan/engine"
	"github.com/chainreactors/sdk/gogo"
)

// withGogo adds the engine the scanner builds over the same fingers and
// neutron engines, the way tools/scan/engine/set.go composes them.
func withGogo(t *testing.T, set *engine.Set) {
	t.Helper()
	config := gogo.NewConfig()
	config.WithResourceProvider(set.Resources.GogoConfig)
	config.WithFingersEngine(set.Fingers)
	config.WithNeutronEngine(set.Neutron)
	eng, err := gogo.NewEngine(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	set.Gogo = eng
}

// serveMarked answers every request with the marker in a page body.
func serveMarked(t *testing.T, marker string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>" + marker + "</body></html>"))
	}))
	t.Cleanup(server.Close)
	return server
}

// gogoFingers runs one gogo scan against the server and returns the
// fingerprints its results carry, with the number of results, so a negative
// assertion cannot pass on a scan that reported nothing.
func gogoFingers(t *testing.T, set *engine.Set, server *httptest.Server) ([]string, int) {
	t.Helper()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	results, err := engine.GogoScanStream(ctx, set.Gogo, engine.GogoOptions{Target: host, Ports: port, Threads: 1, Timeout: 10})
	if err != nil {
		t.Fatalf("GogoScanStream: %v", err)
	}
	var names []string
	count := 0
	for result := range results {
		if result == nil {
			continue
		}
		count++
		for name := range result.Frameworks {
			names = append(names, name)
		}
	}
	return names, count
}

// pocForExploit is a POC that asks the target for one path, tagged http so
// the gogo exploit scan selects it for every HTTP target.
func pocForExploit(id, path string) string {
	return "id: " + id + "\ninfo:\n  name: " + id + "\n  severity: info\n  tags: http\nhttp:\n  - method: GET\n    path:\n      - \"{{BaseURL}}" + path + "\"\n    matchers:\n      - type: status\n        status:\n          - 200\n"
}

// pocPaths is the fake target of an exploit run: it answers every request and
// remembers the paths, so a test can tell "the scan ran and tried this POC"
// from "the scan reported nothing".
type pocPaths struct {
	mu    sync.Mutex
	paths []string
}

func (p *pocPaths) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	p.mu.Lock()
	p.paths = append(p.paths, request.URL.Path)
	p.mu.Unlock()
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte("<html><body>gogo-exploit-target</body></html>"))
}

func (p *pocPaths) hit(path string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.paths, path)
}

func (p *pocPaths) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.paths...)
}

// gogoExploit runs one gogo exploit pass (the mode `gogo -e` and the gogo
// stage of `scan` use) against the server and returns the result count.
func gogoExploit(t *testing.T, set *engine.Set, server *httptest.Server) int {
	t.Helper()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	results, err := engine.GogoScanStream(ctx, set.Gogo, engine.GogoOptions{Target: host, Ports: port, Threads: 1, Timeout: 10, Exploit: "auto"})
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

// Drafting a POC file into the directory is the whole operator action: the
// second file reaches the next gogo exploit run, not just the first. gogo
// keeps its own template map and chain executor, built once when the engine
// was created, so the brick has to hand it what the neutron engine holds now.
func TestASecondPocFileReachesTheNextGogoExploit(t *testing.T) {
	dir := t.TempDir()
	// The gogo engine is built while the directory is empty, which is when a
	// node starts: from then on only the files change.
	set, brick, _ := started(t, dir)
	withGogo(t, set)
	recorder := &pocPaths{}
	server := httptest.NewServer(recorder)
	t.Cleanup(server.Close)

	write(t, dir, "pocs/one.yaml", pocForExploit("brick-gogo-poc-one", "/brick-gogo-poc-one"))
	check(brick)
	if count := gogoExploit(t, set, server); count == 0 || !recorder.hit("/brick-gogo-poc-one") {
		t.Fatalf("the exploit run after the first file reported %d results and requests %v; want /brick-gogo-poc-one", count, recorder.seen())
	}

	write(t, dir, "pocs/two.yaml", pocForExploit("brick-gogo-poc-two", "/brick-gogo-poc-two"))
	check(brick)
	if count := gogoExploit(t, set, server); count == 0 || !recorder.hit("/brick-gogo-poc-two") {
		t.Fatalf("the exploit run after the second file reported %d results and requests %v; want /brick-gogo-poc-two", count, recorder.seen())
	}
}

// Dropping a fingerprint file into the directory is the whole operator
// action: the second file reaches the next gogo scan, not just the first.
// The brick reloads the sdk engine in place, which builds a new native
// implementation, so it has to hand that one to gogo after every reload.
func TestASecondFingerprintFileReachesTheNextGogoScan(t *testing.T) {
	dir := t.TempDir()
	// The gogo engine is built while the directory is empty, which is when a
	// node starts: from then on only the files change.
	set, brick, _ := started(t, dir)
	withGogo(t, set)

	write(t, dir, "fingers/custom/first.yaml", fingerNamed("brick-gogo-finger-one", "gogo-brick-marker-51c7"))
	check(brick)
	if names, count := gogoFingers(t, set, serveMarked(t, "gogo-brick-marker-51c7")); count == 0 || !slices.Contains(names, "brick-gogo-finger-one") {
		t.Fatalf("the gogo scan after the first file reported %v over %d results; want brick-gogo-finger-one", names, count)
	}

	write(t, dir, "fingers/custom/second.yaml", fingerNamed("brick-gogo-finger-two", "gogo-brick-marker-8e2b"))
	check(brick)
	if names, count := gogoFingers(t, set, serveMarked(t, "gogo-brick-marker-8e2b")); count == 0 || !slices.Contains(names, "brick-gogo-finger-two") {
		t.Fatalf("the gogo scan after the second file reported %v over %d results; want brick-gogo-finger-two", names, count)
	}
}
