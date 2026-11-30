package rules

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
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
