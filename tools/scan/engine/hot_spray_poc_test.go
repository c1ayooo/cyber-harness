package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// The model-facing spray pseudo-command loads its POC set in BuildPlugin
// (--poc): option.Prepare's pkg.Load() is a no-op once the sdk installed its
// resource loader, and BuildPlugin calls pkg.LoadNeutron /
// LoadNeutronTemplatesFromDir from the resource bytes. The instance POCs live
// in the sdk neutron engine (set.Neutron.Get()); the command must use that
// live set, and a --poc-config directory must be a per-call overlay that never
// writes the sdk set.
const (
	sprayHotPocA      = "hot-spray-poc-a"
	sprayHotPocB      = "hot-spray-poc-b"
	sprayHotPocConfig = "hot-spray-poc-config"
	sprayPocPathA     = "/hot-poc-a"
	sprayPocPathB     = "/hot-poc-b"
	sprayPocPathCfg   = "/hot-poc-config"
	sprayPocPathOver  = "/hot-poc-override"
)

func sprayPocYAML(id, finger, path string) string {
	return "id: " + id + "\n" +
		"info:\n  name: " + id + "\n  severity: info\n" +
		"finger:\n  - " + finger + "\n" +
		"http:\n  - method: GET\n    path:\n      - \"{{BaseURL}}" + path + "\"\n" +
		"    matchers:\n      - type: status\n        status:\n          - 200\n"
}

type pathRecorder struct {
	mu    sync.Mutex
	paths map[string]int
}

func newPathRecorder() *pathRecorder {
	return &pathRecorder{paths: make(map[string]int)}
}

func (r *pathRecorder) record(path string) {
	r.mu.Lock()
	r.paths[path]++
	r.mu.Unlock()
}

func (r *pathRecorder) reset() {
	r.mu.Lock()
	r.paths = make(map[string]int)
	r.mu.Unlock()
}

func (r *pathRecorder) has(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paths[path] > 0
}

func (r *pathRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	paths := make([]string, 0, len(r.paths))
	for path := range r.paths {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func pocServer(t *testing.T, rec *pathRecorder) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r.URL.Path)
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html><body>"+hotMarker+"</body></html>")
	}))
	t.Cleanup(server.Close)
	return server
}

// pocPathCount counts how many templates request path (first or later), so the
// override phase can pick a built-in whose path no other POC shares; otherwise
// "the old path did not run" would be ambiguous.
func pocPathCount(set *Set, path string) int {
	n := 0
	for _, tpl := range set.Neutron.Get() {
		if tpl == nil {
			continue
		}
		for _, req := range tpl.GetRequests() {
			for _, candidate := range req.Path {
				p := strings.TrimPrefix(candidate, "{{BaseURL}}")
				p = strings.SplitN(p, "?", 2)[0]
				if p == path {
					n++
				}
			}
		}
	}
	return n
}

// pickBuiltinCheckPoc finds a built-in check template with a finger and a
// simple, unique path, so the test can override it by id and watch the
// per-command request path.
func pickBuiltinCheckPoc(t *testing.T, set *Set) (id, finger, path string) {
	t.Helper()
	for _, tpl := range set.Neutron.Get() {
		if tpl == nil || tpl.Info.Zombie != "" || len(tpl.Fingers) == 0 {
			continue
		}
		reqs := tpl.GetRequests()
		if len(reqs) == 0 || len(reqs[0].Path) == 0 || len(reqs[0].Payloads) > 0 {
			continue
		}
		p := strings.TrimPrefix(reqs[0].Path[0], "{{BaseURL}}")
		p = strings.SplitN(p, "?", 2)[0]
		if p == "" || p == "/" || strings.Contains(p, "{{") {
			continue
		}
		if pocPathCount(set, p) != 1 {
			continue
		}
		return tpl.Id, tpl.Fingers[0], p
	}
	t.Fatalf("no built-in check POC with a unique simple path and a finger")
	return "", "", ""
}

func neutronPocPath(set *Set, id string) string {
	for _, tpl := range set.Neutron.Get() {
		if tpl == nil || tpl.Id != id {
			continue
		}
		reqs := tpl.GetRequests()
		if len(reqs) == 0 || len(reqs[0].Path) == 0 {
			return ""
		}
		return strings.TrimPrefix(reqs[0].Path[0], "{{BaseURL}}")
	}
	return ""
}

func neutronHasPoc(set *Set, id string) bool {
	for _, tpl := range set.Neutron.Get() {
		if tpl != nil && tpl.Id == id {
			return true
		}
	}
	return false
}

func TestSprayCommandSeesInstancePocChanges(t *testing.T) {
	set := hotSet(t)

	if err := set.Fingers.AddFingersFile(hotRuleFile(t, hotFingerYAML)); err != nil {
		t.Fatalf("add hot finger: %v", err)
	}
	if err := set.Fingers.Reload(t.Context()); err != nil {
		t.Fatalf("reload fingers: %v", err)
	}

	rec := newPathRecorder()
	server := pocServer(t, rec)

	// 1. First change: a POC added to the running neutron engine is tried by
	// the next pseudo-command. Before the fix BuildPlugin reloaded the POC set
	// from the resource bytes and never saw it.
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, sprayPocYAML(sprayHotPocA, hotFingerName, sprayPocPathA))); err != nil {
		t.Fatalf("add POC A: %v", err)
	}
	rec.reset()
	if lines := runSprayCommand(t, set, server.URL, "--poc"); !rec.has(sprayPocPathA) {
		t.Fatalf("spray --poc did not run the hot POC %s; paths=%v output=%q", sprayHotPocA, rec.snapshot(), lines)
	}

	// 2. Second change: another POC added after the first call is also seen.
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, sprayPocYAML(sprayHotPocB, hotFingerName, sprayPocPathB))); err != nil {
		t.Fatalf("add POC B: %v", err)
	}
	rec.reset()
	if lines := runSprayCommand(t, set, server.URL, "--poc"); !rec.has(sprayPocPathB) {
		t.Fatalf("spray --poc did not run the second hot POC %s; paths=%v output=%q", sprayHotPocB, rec.snapshot(), lines)
	}

	// 3. Delete: the removed POC is no longer tried.
	if err := set.Neutron.RemovePocs(sprayHotPocB); err != nil {
		t.Fatalf("remove POC B: %v", err)
	}
	rec.reset()
	if lines := runSprayCommand(t, set, server.URL, "--poc"); rec.has(sprayPocPathB) {
		t.Fatalf("spray --poc still ran the deleted POC %s; paths=%v output=%q", sprayHotPocB, rec.snapshot(), lines)
	}

	// 4. Override: an instance POC with a built-in id runs the instance
	// version. The built-in is removed and re-added under the same id with a
	// new path and a hot finger the test target serves.
	bid, bfinger, bpath := pickBuiltinCheckPoc(t, set)
	if bfinger != hotFingerName {
		rule := "- name: " + bfinger + "\n  rule:\n    - regexps:\n        body:\n          - " + hotMarker + "\n"
		if err := set.Fingers.AddFingersFile(hotRuleFile(t, rule)); err != nil {
			t.Fatalf("add built-in id finger %s: %v", bfinger, err)
		}
		if err := set.Fingers.Reload(t.Context()); err != nil {
			t.Fatalf("reload fingers for %s: %v", bfinger, err)
		}
	}
	if err := set.Neutron.RemovePocs(bid); err != nil {
		t.Fatalf("remove built-in POC %s: %v", bid, err)
	}
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, sprayPocYAML(bid, bfinger, sprayPocPathOver))); err != nil {
		t.Fatalf("override built-in POC %s: %v", bid, err)
	}
	rec.reset()
	if lines := runSprayCommand(t, set, server.URL, "--poc"); !rec.has(sprayPocPathOver) {
		t.Fatalf("spray --poc did not run the override of %s; paths=%v output=%q", bid, rec.snapshot(), lines)
	}
	if got := neutronPocPath(set, bid); got != sprayPocPathOver {
		t.Fatalf("the running set still has %s at %q, want %q", bid, got, sprayPocPathOver)
	}
	if rec.has(bpath) {
		t.Fatalf("the built-in %s path %q still ran; paths=%v", bid, bpath, rec.snapshot())
	}

	// 5. --poc-config is a per-call overlay: it runs for that call and is gone
	// from the next call, and the instance POC stays.
	dir := t.TempDir()
	config := filepath.Join(dir, sprayHotPocConfig+".yaml")
	if err := os.WriteFile(config, []byte(sprayPocYAML(sprayHotPocConfig, hotFingerName, sprayPocPathCfg)), 0o644); err != nil {
		t.Fatalf("write --poc-config file: %v", err)
	}
	rec.reset()
	if lines := runSprayCommand(t, set, server.URL, "--poc", "--poc-config", dir); !rec.has(sprayPocPathCfg) {
		t.Fatalf("--poc-config did not run its POC; paths=%v output=%q", rec.snapshot(), lines)
	}
	rec.reset()
	if lines := runSprayCommand(t, set, server.URL, "--poc"); rec.has(sprayPocPathCfg) {
		t.Fatalf("--poc-config leaked into the next call; paths=%v output=%q", rec.snapshot(), lines)
	}
	if neutronHasPoc(set, sprayHotPocConfig) {
		t.Fatalf("--poc-config wrote %s into the sdk neutron engine", sprayHotPocConfig)
	}
	if !rec.has(sprayPocPathA) {
		t.Fatalf("the instance POC %s disappeared after --poc-config; paths=%v", sprayHotPocA, rec.snapshot())
	}
}
