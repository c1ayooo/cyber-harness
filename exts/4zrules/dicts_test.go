package rules

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/tools/scan/engine"
	sdkSpray "github.com/chainreactors/sdk/spray"
	spraycore "github.com/chainreactors/spray/core"
	spraypkg "github.com/chainreactors/spray/pkg"
	"gopkg.in/yaml.v3"
)

// requestLog records every path the fake target was asked for. The proof that
// a dictionary reached the next spray call is the request list: spray asks
// for every word of the named dictionary, and a dictionary it cannot resolve
// never produces those requests. (spray's result callback can deliver a late
// result after RunWithArgs returns, so it is not a reliable assertion.)
type requestLog struct {
	mu    sync.Mutex
	paths map[string]bool
}

func (l *requestLog) add(path string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.paths == nil {
		l.paths = make(map[string]bool)
	}
	l.paths[path] = true
}

func (l *requestLog) reset() {
	l.mu.Lock()
	l.paths = make(map[string]bool)
	l.mu.Unlock()
}

func (l *requestLog) seen(path string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.paths[path]
}

func (l *requestLog) contains(part string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for path := range l.paths {
		if strings.Contains(path, part) {
			return true
		}
	}
	return false
}

func (l *requestLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, 0, len(l.paths))
	for path := range l.paths {
		out = append(out, path)
	}
	return out
}

// dictServer answers 200 only for the marker paths, so a requested marker is
// a hit at the HTTP level.
func dictServer(t *testing.T, markers ...string) (*httptest.Server, *requestLog) {
	t.Helper()
	seen := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.add(r.URL.Path)
		for _, marker := range markers {
			if strings.Contains(r.URL.Path, marker) {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html><body>found " + marker + "</body></html>"))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server, seen
}

// runSprayDict is the model-facing pseudo-command path (tools/spray/spray.go):
// spraycore.RunWithArgs with the sdk spray engine's resource provider and the
// same default flags. "spray -u <target> -d <name>" is exactly the call.
func runSprayDict(t *testing.T, set *engine.Set, target, dict string) error {
	t.Helper()
	config := sdkSpray.NewConfig().WithResourceProvider(set.Resources.SprayConfig)
	engine, err := sdkSpray.NewEngine(config)
	if err != nil {
		t.Fatalf("spray engine: %v", err)
	}
	// Close at return, not at test end: the next call writes the instance
	// layers, and a lingering runner goroutine would race with it.
	defer func() { _ = engine.Close() }()
	opts := spraycore.RunOptions{
		Output:        io.Discard,
		DefaultConfig: filepath.Join(t.TempDir(), "no-spray-config.yaml"),
		BeforePrepare: func(option *spraycore.Option) error {
			engine.InstallResourceProvider()
			if option != nil {
				option.Quiet = true
				option.NoBar = true
				option.Threads = 1
				option.Timeout = 5
			}
			return nil
		},
		AfterPrepare: func(*spraycore.Option) error { return engine.Init() },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	args := []string{"-u", target, "-d", dict, "--no-bar", "--no-stat", "--client", "req"}
	return spraycore.RunWithArgs(ctx, args, opts)
}

func requireDictRequest(t *testing.T, seen *requestLog, marker string) {
	t.Helper()
	if !seen.contains(marker) {
		t.Fatalf("the dictionary word %q was not requested; requests = %v", marker, seen.snapshot())
	}
}

func requireNoDictRequest(t *testing.T, seen *requestLog, marker string) {
	t.Helper()
	if seen.contains(marker) {
		t.Fatalf("the dictionary word %q was still requested; requests = %v", marker, seen.snapshot())
	}
}

// An instance dictionary dropped into dicts/ is what the next spray pseudo
// command reads. A rewrite is read next, a deletion makes the name
// unavailable, and a second addition works again. The gen/ subdirectory
// behaves the same.
func TestAnInstanceDictionaryReachesTheNextSprayCommand(t *testing.T) {
	dir := t.TempDir()
	set, brick, _ := started(t, dir)
	alpha := "hot-dict-alpha-7f31"
	beta := "hot-dict-beta-8e42"
	gamma := "hot-dict-gamma-9d53"
	gen := "hot-dict-gen-1a64"
	server, seen := dictServer(t, alpha, beta, gamma, gen)

	name := "instance-paths"
	write(t, dir, "dicts/"+name+".txt", alpha+"\n")
	check(brick)
	seen.reset()
	if err := runSprayDict(t, set, server.URL, name); err != nil {
		t.Fatalf("spray -d %s: %v", name, err)
	}
	requireDictRequest(t, seen, alpha)

	// The second change: a rewritten dictionary replaces the first version.
	rewrite(t, dir, "dicts/"+name+".txt", beta+"\n")
	check(brick)
	seen.reset()
	if err := runSprayDict(t, set, server.URL, name); err != nil {
		t.Fatalf("spray -d %s after rewrite: %v", name, err)
	}
	requireDictRequest(t, seen, beta)
	requireNoDictRequest(t, seen, alpha)

	// Deleting the file removes the name: spray cannot resolve it and the old
	// word is never requested again.
	if err := os.Remove(filepath.Join(dir, "dicts", name+".txt")); err != nil {
		t.Fatal(err)
	}
	check(brick)
	seen.reset()
	if err := runSprayDict(t, set, server.URL, name); err == nil {
		t.Fatal("a deleted dictionary still resolved; want the name unavailable")
	}
	requireNoDictRequest(t, seen, alpha)

	// A second addition after the deletion works like the first.
	write(t, dir, "dicts/"+name+".txt", gamma+"\n")
	check(brick)
	seen.reset()
	if err := runSprayDict(t, set, server.URL, name); err != nil {
		t.Fatalf("spray -d %s after the second addition: %v", name, err)
	}
	requireDictRequest(t, seen, gamma)

	// gen/ entries are dictionaries too: the next call reads them.
	write(t, dir, "dicts/gen/generated-paths.txt", gen+"\n")
	check(brick)
	if got := spraypkg.InstanceDicts(); len(got["generated-paths"]) != 1 {
		t.Fatalf("the brick did not add the generated dictionary: %v", got)
	}
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "generated-paths"); err != nil {
		t.Fatalf("spray -d generated-paths: %v", err)
	}
	requireDictRequest(t, seen, gen)
}

// An instance dictionary with a built-in name covers it; deleting the file
// puts the built-in back. The built-in words are read from the engine's own
// spray_dict resource, so the test proves the real list ran.
func TestAnInstanceDictionaryCoversAndRestoresTheBuiltin(t *testing.T) {
	dir := t.TempDir()
	set, brick, _ := started(t, dir)
	marker := "hot-dict-cover-2b75"
	server, seen := dictServer(t, marker)

	const name = "k8s"
	write(t, dir, "dicts/"+name+".txt", marker+"\n")
	check(brick)
	seen.reset()
	if err := runSprayDict(t, set, server.URL, name); err != nil {
		t.Fatalf("spray -d %s: %v", name, err)
	}
	requireDictRequest(t, seen, marker)

	if err := os.Remove(filepath.Join(dir, "dicts", name+".txt")); err != nil {
		t.Fatal(err)
	}
	check(brick)
	seen.reset()
	if err := runSprayDict(t, set, server.URL, name); err != nil {
		t.Fatalf("the built-in dictionary did not come back: %v", err)
	}
	requireNoDictRequest(t, seen, marker)
	word := firstBuiltinDictWord(t, set.Resources.SprayConfig("spray_dict"), name)
	if !seen.contains(word) {
		t.Fatalf("the built-in dictionary word %q was not requested after the instance file was deleted; requests = %v", word, seen.snapshot())
	}
}

// firstBuiltinDictWord returns one simple word of the named built-in
// dictionary, read from the engine's spray_dict resource (a YAML map of file
// name to the file's text).
func firstBuiltinDictWord(t *testing.T, data []byte, name string) string {
	t.Helper()
	var dicts map[string]string
	if err := yaml.Unmarshal(data, &dicts); err != nil {
		t.Fatalf("parse the built-in dictionaries: %v", err)
	}
	content, ok := dicts[name+".txt"]
	if !ok {
		content, ok = dicts[name]
	}
	if !ok {
		t.Fatalf("the built-in dictionary %q is not in the resource", name)
	}
	for _, word := range strings.Split(content, "\n") {
		word = strings.TrimSpace(word)
		if word == "" || strings.ContainsAny(word, "/ ?#&=%") {
			continue
		}
		return word
	}
	t.Fatalf("the built-in dictionary %q has no simple word", name)
	return ""
}
