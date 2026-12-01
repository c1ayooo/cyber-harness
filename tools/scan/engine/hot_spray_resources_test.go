package engine

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	spraycore "github.com/chainreactors/spray/core"
	spraypkg "github.com/chainreactors/spray/pkg"
	"github.com/chainreactors/utils/parsers"
)

// The pseudo-command reads spray_rule/spray_common/proton from the spray
// library's globals. The instance layers are what the rule brick writes; this
// file drives them through spraycore.RunWithArgs (the command path) and checks
// the requests/extracts the next call produces.
func runSprayResources(t *testing.T, set *Set, url string, extra ...string) ([]string, error) {
	t.Helper()
	args := append([]string{"-u", url, "-j", "--no-bar", "--no-stat", "--client", "req"}, extra...)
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
	err := spraycore.RunWithArgs(context.Background(), args, opts)
	mu.Lock()
	defer mu.Unlock()
	text := strings.TrimSpace(out.String())
	if text == "" {
		return nil, err
	}
	return strings.Split(text, "\n"), err
}

func resourceServer(t *testing.T, body string, rec *pathRecorder) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r.URL.Path)
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

func outputHas(lines []string, needle string) bool {
	for _, line := range lines {
		if strings.Contains(line, needle) {
			return true
		}
	}
	return false
}

func pathsContain(paths []string, needle string) bool {
	for _, path := range paths {
		if strings.Contains(path, needle) {
			return true
		}
	}
	return false
}

func protonResourceDoc(id, name, marker, secret string) string {
	return "id: " + id + "\n" +
		"info:\n  name: " + name + "\n  severity: info\n  tags: keys\n" +
		"file:\n  - extensions:\n      - all\n" +
		"    matchers:\n      - type: regex\n        regex:\n          - " + marker + "\n" +
		"    extractors:\n      - type: regex\n        regex:\n          - " + secret + "\n"
}

func TestSprayRuleInstanceChanges(t *testing.T) {
	set := hotSet(t)
	t.Cleanup(func() { spraypkg.SetInstanceRules(nil) })

	// -r resolves the name through pkg.Rules; --append-rule consumes the same
	// map and its rule result is what the command requests (the upstream
	// Worder otherwise takes the Fns branch for -r, so the map lookup is
	// asserted directly and the request is observed through --append-rule).
	spraypkg.AddInstanceRule("hotrule", "$h")
	if text, err := spraypkg.LoadRuleAndCombine([]string{"hotrule"}); err != nil || strings.TrimSpace(text) != "$h" {
		t.Fatalf("-r lookup = %q, %v; want the instance rule", text, err)
	}

	rec := newPathRecorder()
	server := resourceServer(t, "<html><body>ok</body></html>", rec)

	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "--append-rule", "hotrule"); err != nil {
		t.Fatalf("spray --append-rule: %v", err)
	}
	if !rec.has("/.h") {
		t.Fatalf("the instance rule did not generate a request; paths=%v", rec.snapshot())
	}

	// Rewrite the rule: the next call uses the new text.
	spraypkg.AddInstanceRule("hotrule", "$h $x")
	if text, err := spraypkg.LoadRuleAndCombine([]string{"hotrule"}); err != nil || strings.TrimSpace(text) != "$h $x" {
		t.Fatalf("-r lookup after rewrite = %q, %v", text, err)
	}
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "--append-rule", "hotrule"); err != nil {
		t.Fatalf("spray --append-rule after rewrite: %v", err)
	}
	if !rec.has("/.hx") {
		t.Fatalf("the rewritten rule did not generate a request; paths=%v", rec.snapshot())
	}

	// Delete: the name is no longer resolvable, and no request is made.
	spraypkg.RemoveInstanceRule("hotrule")
	if _, err := spraypkg.LoadRuleAndCombine([]string{"hotrule"}); err == nil {
		t.Fatalf("-r still resolved the deleted rule")
	}
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "--append-rule", "hotrule"); err == nil {
		t.Fatalf("spray --append-rule hotrule succeeded after the rule was deleted")
	}
	if rec.has("/.h") || rec.has("/.hx") {
		t.Fatalf("a deleted rule still produced requests: %v", rec.snapshot())
	}

	// Second change: add it back with new text.
	spraypkg.AddInstanceRule("hotrule", "$h $2")
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "--append-rule", "hotrule"); err != nil {
		t.Fatalf("spray --append-rule after the second change: %v", err)
	}
	if !rec.has("/.h2") {
		t.Fatalf("the second instance rule did not generate a request; paths=%v", rec.snapshot())
	}
}

func TestSprayCommonInstanceChanges(t *testing.T) {
	set := hotSet(t)
	t.Cleanup(func() { spraypkg.SetInstanceCommon(nil) })

	rec := newPathRecorder()
	server := resourceServer(t, "<html><body>ok</body></html>", rec)

	spraypkg.AddInstanceCommon("hotkw", []string{"hot-keyword-one"})
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-w", "{?@hotkw}"); err != nil {
		t.Fatalf("spray -w with the instance keyword: %v", err)
	}
	if !rec.has("/hot-keyword-one") {
		t.Fatalf("spray -w did not use the instance keyword; paths=%v", rec.snapshot())
	}

	spraypkg.AddInstanceCommon("hotkw", []string{"hot-keyword-two"})
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-w", "{?@hotkw}"); err != nil {
		t.Fatalf("spray -w after the keyword rewrite: %v", err)
	}
	if !rec.has("/hot-keyword-two") {
		t.Fatalf("spray -w did not use the rewritten keyword; paths=%v", rec.snapshot())
	}

	spraypkg.RemoveInstanceCommon("hotkw")
	rec.reset()
	_, _ = runSprayResources(t, set, server.URL, "-w", "{?@hotkw}")
	if rec.has("/hot-keyword-one") || rec.has("/hot-keyword-two") {
		t.Fatalf("a deleted keyword still produced requests: %v", rec.snapshot())
	}

	spraypkg.AddInstanceCommon("hotkw", []string{"hot-keyword-three"})
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-w", "{?@hotkw}"); err != nil {
		t.Fatalf("spray -w after the second change: %v", err)
	}
	if !rec.has("/hot-keyword-three") {
		t.Fatalf("spray -w did not use the second instance keyword; paths=%v", rec.snapshot())
	}

	// A per-call --suffix must not outlive the call: the next call uses the
	// instance suffix value, not the per-call one.
	spraypkg.AddInstanceCommon("suffix", []string{"instance-suffix"})
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-w", "{?@suffix}", "--suffix", "call-suffix"); err != nil {
		t.Fatalf("spray --suffix: %v", err)
	}
	if !pathsContain(rec.snapshot(), "call-suffix") {
		t.Fatalf("the per-call suffix was not used; paths=%v", rec.snapshot())
	}
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-w", "{?@suffix}"); err != nil {
		t.Fatalf("spray without --suffix: %v", err)
	}
	if pathsContain(rec.snapshot(), "call-suffix") {
		t.Fatalf("the per-call suffix leaked into the next call; paths=%v", rec.snapshot())
	}
	if !rec.has("/instance-suffix") {
		t.Fatalf("the instance suffix was not used; paths=%v", rec.snapshot())
	}
}

func TestSprayProtonInstanceChanges(t *testing.T) {
	set := hotSet(t)
	t.Cleanup(func() { spraypkg.SetInstanceProtons(spraypkg.ProtonKindSprayProton, nil) })

	const id = "hot-spray-proton"
	body := "<html><body>hot-proton-marker-a hot-proton-secret-a hot-proton-marker-b hot-proton-secret-b hot-proton-marker-c hot-proton-secret-c</body></html>"
	rec := newPathRecorder()
	server := resourceServer(t, body, rec)

	add := func(marker, secret string) {
		t.Helper()
		doc := []byte(protonResourceDoc(id, "hot proton", marker, secret))
		if err := spraypkg.AddInstanceProton(spraypkg.ProtonKindSprayProton, id, doc); err != nil {
			t.Fatalf("AddInstanceProton: %v", err)
		}
	}
	add("hot-proton-marker-a", "hot-proton-secret-a")
	lines, err := runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys: %v", err)
	}
	if !outputHas(lines, "hot-proton-secret-a") {
		t.Fatalf("spray --keys did not run the instance spray_proton template; output=%q", lines)
	}

	// Rewrite: the new marker/secret wins.
	add("hot-proton-marker-b", "hot-proton-secret-b")
	lines, err = runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys after rewrite: %v", err)
	}
	if outputHas(lines, "hot-proton-secret-a") || !outputHas(lines, "hot-proton-secret-b") {
		t.Fatalf("spray --keys did not use the rewritten template; output=%q", lines)
	}

	// Delete: no extract.
	spraypkg.RemoveInstanceProton(spraypkg.ProtonKindSprayProton, id)
	lines, err = runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys after delete: %v", err)
	}
	if outputHas(lines, "hot-proton-secret-a") || outputHas(lines, "hot-proton-secret-b") {
		t.Fatalf("a deleted spray_proton template still extracted; output=%q", lines)
	}

	// Second change: add a third version.
	add("hot-proton-marker-c", "hot-proton-secret-c")
	lines, err = runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys after the second change: %v", err)
	}
	if !outputHas(lines, "hot-proton-secret-c") {
		t.Fatalf("spray --keys did not use the second instance template; output=%q", lines)
	}
}

func TestSprayFoundKeysInstanceChanges(t *testing.T) {
	set := hotSet(t)
	t.Cleanup(func() { spraypkg.SetInstanceProtons(spraypkg.ProtonKindFoundKeys, nil) })

	const id = "hot-found-keys"
	body := "<html><body>hot-found-marker-a hot-found-secret-a hot-found-marker-b hot-found-secret-b hot-found-marker-c hot-found-secret-c</body></html>"
	rec := newPathRecorder()
	server := resourceServer(t, body, rec)

	add := func(marker, secret string) {
		t.Helper()
		doc := []byte(protonResourceDoc(id, "hot found keys", marker, secret))
		if err := spraypkg.AddInstanceProton(spraypkg.ProtonKindFoundKeys, id, doc); err != nil {
			t.Fatalf("AddInstanceProton(found_keys): %v", err)
		}
	}
	add("hot-found-marker-a", "hot-found-secret-a")
	lines, err := runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys: %v", err)
	}
	if !outputHas(lines, "hot-found-secret-a") {
		t.Fatalf("spray --keys did not run the instance found_keys template; output=%q", lines)
	}

	add("hot-found-marker-b", "hot-found-secret-b")
	lines, err = runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys after rewrite: %v", err)
	}
	if outputHas(lines, "hot-found-secret-a") || !outputHas(lines, "hot-found-secret-b") {
		t.Fatalf("spray --keys did not use the rewritten found_keys template; output=%q", lines)
	}

	spraypkg.RemoveInstanceProton(spraypkg.ProtonKindFoundKeys, id)
	lines, err = runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys after delete: %v", err)
	}
	if outputHas(lines, "hot-found-secret-a") || outputHas(lines, "hot-found-secret-b") {
		t.Fatalf("a deleted found_keys template still extracted; output=%q", lines)
	}

	// --keys is per-call: the next call without it must not see the template.
	add("hot-found-marker-c", "hot-found-secret-c")
	lines, err = runSprayResources(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys after the second change: %v", err)
	}
	if !outputHas(lines, "hot-found-secret-c") {
		t.Fatalf("spray --keys did not use the second instance found_keys template; output=%q", lines)
	}
	lines, err = runSprayResources(t, set, server.URL)
	if err != nil {
		t.Fatalf("spray without --keys: %v", err)
	}
	if outputHas(lines, "hot-found-secret-c") {
		t.Fatalf("--keys leaked the found_keys template into the next call; output=%q", lines)
	}
}

func TestSprayPerCallRulesDoNotResidue(t *testing.T) {
	set := hotSet(t)
	t.Cleanup(func() { spraypkg.SetInstanceDicts(nil); spraypkg.SetInstanceRules(nil) })

	spraypkg.SetInstanceDicts(map[string][]string{
		"hotdict":  {"base", "averylongword"},
		"hotdict2": {"a", "bb", "ccc"},
	})
	spraypkg.AddInstanceRule("hotappend", "$h")
	spraypkg.AddInstanceRule("hotfilter", ">1")
	rec := newPathRecorder()
	server := resourceServer(t, "<html><body>ok</body></html>", rec)

	// --append-rule applies for this call only. The append rule runs on the
	// valid base path, so $h produces /.h.
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-d", "hotdict", "--append-rule", "hotappend"); err != nil {
		t.Fatalf("spray --append-rule: %v", err)
	}
	if !rec.has("/.h") {
		t.Fatalf("--append-rule did not append; paths=%v", rec.snapshot())
	}
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-d", "hotdict"); err != nil {
		t.Fatalf("spray without --append-rule: %v", err)
	}
	if rec.has("/.h") {
		t.Fatalf("--append-rule leaked into the next call; paths=%v", rec.snapshot())
	}

	// --filter-rule is runner-local: the call leaves the instance and built-in
	// rule maps untouched. (The upstream Worder takes the Fns branch for the
	// wordlist, so the request path is not the observable here.)
	beforeInstance := spraypkg.InstanceRules()
	beforeBuiltin := spraypkg.Rules["filebak"]
	if _, err := runSprayResources(t, set, server.URL, "-d", "hotdict2", "-r", "hotfilter", "--filter-rule", ">2"); err != nil {
		t.Fatalf("spray --filter-rule: %v", err)
	}
	if got := spraypkg.InstanceRules(); !reflect.DeepEqual(got, beforeInstance) {
		t.Fatalf("--filter-rule changed the instance rule layer: %v", got)
	}
	if got := spraypkg.Rules["filebak"]; got != beforeBuiltin {
		t.Fatalf("--filter-rule changed the built-in rule: %q", got)
	}
	rec.reset()
	if _, err := runSprayResources(t, set, server.URL, "-d", "hotdict2", "-r", "hotfilter"); err != nil {
		t.Fatalf("spray without --filter-rule: %v", err)
	}
}
