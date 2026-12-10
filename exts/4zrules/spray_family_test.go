package rules

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"
	rulesconfig "github.com/chainreactors/cyber/exts/4zrules/config"
	filesext "github.com/chainreactors/cyber/exts/files"
	protonext "github.com/chainreactors/cyber/exts/proton"
	"github.com/chainreactors/cyber/pkg/testutil/hosttest"
	"github.com/chainreactors/cyber/tools/files"
	protonres "github.com/chainreactors/cyber/tools/proton/resources"
	"github.com/chainreactors/cyber/tools/scan/engine"
	gogopkg "github.com/chainreactors/gogo/v2/pkg"
	sdkproton "github.com/chainreactors/sdk/proton"
	sdkSpray "github.com/chainreactors/sdk/spray"
	spraycore "github.com/chainreactors/spray/core"
	spraypkg "github.com/chainreactors/spray/pkg"
	"github.com/chainreactors/utils/parsers"
)

// runSprayFamily is the model-facing pseudo-command path with extra flags; it
// returns the result lines the command prints (the result callback), so an
// extract or --keys assertion can read them.
func runSprayFamily(t *testing.T, set *engine.Set, target string, extra ...string) ([]string, error) {
	t.Helper()
	config := sdkSpray.NewConfig().WithResourceProvider(set.Resources.SprayConfig)
	sprayEngine, err := sdkSpray.NewEngine(config)
	if err != nil {
		t.Fatalf("spray engine: %v", err)
	}
	// Close at return, not at test end: the next call writes the instance
	// layers, and a lingering runner goroutine would race with it.
	defer func() { _ = sprayEngine.Close() }()
	var out bytes.Buffer
	var mu sync.Mutex
	opts := spraycore.RunOptions{
		Output:        &out,
		DefaultConfig: filepath.Join(t.TempDir(), "no-spray-config.yaml"),
		BeforePrepare: func(option *spraycore.Option) error {
			sprayEngine.InstallResourceProvider()
			if option != nil {
				option.Quiet = true
				option.NoBar = true
				option.Threads = 1
				option.Timeout = 5
			}
			return nil
		},
		AfterPrepare: func(*spraycore.Option) error { return sprayEngine.Init() },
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
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	args := append([]string{"-u", target, "-j", "--no-bar", "--no-stat", "--client", "req"}, extra...)
	err = spraycore.RunWithArgs(ctx, args, opts)
	mu.Lock()
	defer mu.Unlock()
	text := strings.TrimSpace(out.String())
	if text == "" {
		return nil, err
	}
	return strings.Split(text, "\n"), err
}

// runProton is the model-facing proton command installed through the real
// proton extension, with the engine's compiled resource bytes. The extension
// owns the command construction; a test outside exts/proton must not call
// tools/proton's constructor directly.
func runProton(t *testing.T, workDir string, args ...string) string {
	t.Helper()
	registry := coretool.NewCommandRegistry()
	tools := coretool.NewToolRegistry()
	hosttest.Load(t, context.Background(),
		hosttest.Capabilities(),
		tools,
		filesext.New(files.Config{Directory: t.TempDir()}),
		registry,
		protonext.New(protonext.Config{Directory: workDir, Rules: protonres.Config}),
	)
	var out bytes.Buffer
	_, err := registry.Run(context.Background(), append([]string{"proton"}, args...), &coretool.Execution{
		Command: "proton",
		Args:    args,
		Dir:     workDir,
		Env:     os.Environ(),
		Stdout:  &out,
		Stderr:  &out,
	})
	if err != nil {
		t.Fatalf("proton %v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

func newBrick(t *testing.T, dir string) (*Extension, *engine.Set) {
	t.Helper()
	return newBrickWithSet(t, dir, engines(t))
}

// sprayFamilyEngines builds the scanner engines once for the spray-family
// tests: compiling the embedded fingerprints is the expensive part, and these
// tests only touch the libraries' instance layers, not the set's engines.
var (
	sprayFamilyOnce sync.Once
	sprayFamilySet  *engine.Set
)

func sprayFamilyEngines(t *testing.T) *engine.Set {
	t.Helper()
	sprayFamilyOnce.Do(func() { sprayFamilySet = engines(t) })
	return sprayFamilySet
}

func newBrickWithSet(t *testing.T, dir string, set *engine.Set) (*Extension, *engine.Set) {
	t.Helper()
	brick := New(rulesconfig.Config{Dir: dir})
	load(t,
		extension.Provided[telemetry.Logger](telemetry.NopLogger()),
		extension.Provided[*engine.Set](set),
		extension.Provided[*hooks.Registry](hooks.New()),
		brick,
	)
	return brick, set
}

// The five spray-family directories each reach their library layer and the
// next model-facing spray call.
func TestSprayRulesAndKeywordsFromTheBrick(t *testing.T) {
	dir := t.TempDir()
	brick, set := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() {
		spraypkg.SetInstanceRules(nil)
		spraypkg.SetInstanceCommon(nil)
	})
	write(t, dir, "spray-rules/brick.rule", "$h\n")
	brick.Refresh(context.Background())

	// -r resolves the name through pkg.Rules; the request is observed through
	// --append-rule because upstream's -r path takes the Fns branch.
	if text, err := spraypkg.LoadRuleAndCombine([]string{"brick"}); err != nil || strings.TrimSpace(text) != "$h" {
		t.Fatalf("-r lookup = %q, %v; want the instance rule", text, err)
	}
	server, seen := dictServer(t)
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "--append-rule", "brick"); err != nil {
		t.Fatalf("spray --append-rule: %v", err)
	}
	if !seen.seen("/.h") {
		t.Fatalf("the instance rule did not generate a request; paths=%v", seen.snapshot())
	}

	// Rewrite, then delete, then a second change.
	write(t, dir, "spray-rules/brick.rule", "$h $x\n")
	brick.Refresh(context.Background())
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "--append-rule", "brick"); err != nil {
		t.Fatalf("spray after the rewrite: %v", err)
	}
	if !seen.seen("/.hx") {
		t.Fatalf("the rewritten rule did not generate a request; paths=%v", seen.snapshot())
	}
	if err := os.Remove(filepath.Join(dir, "spray-rules", "brick.rule")); err != nil {
		t.Fatal(err)
	}
	brick.Refresh(context.Background())
	if text, err := spraypkg.LoadRuleAndCombine([]string{"brick"}); err == nil && strings.TrimSpace(text) != "" {
		t.Fatalf("the deleted rule still resolves to %q", text)
	}
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "--append-rule", "brick"); err == nil {
		t.Fatal("the deleted rule still resolved")
	}
	if seen.seen("/.h") || seen.seen("/.hx") {
		t.Fatalf("a deleted rule still produced requests: %v", seen.snapshot())
	}

	// Second change: add it back with a third rule.
	write(t, dir, "spray-rules/brick.rule", "$h $x $y\n")
	brick.Refresh(context.Background())
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "--append-rule", "brick"); err != nil {
		t.Fatalf("spray after the second change: %v", err)
	}
	if !seen.seen("/.hxy") {
		t.Fatalf("the second rule did not generate a request; paths=%v", seen.snapshot())
	}

	write(t, dir, "spray-common/brick.yaml", "brickkw:\n  - brick-keyword-one\n")
	brick.Refresh(context.Background())
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "-w", "{?@brickkw#1}"); err != nil {
		t.Fatalf("spray -w with the instance keyword: %v", err)
	}
	if !seen.seen("/brick-keyword-one") {
		t.Fatalf("the instance keyword did not generate a request; paths=%v", seen.snapshot())
	}
	write(t, dir, "spray-common/brick.yaml", "brickkw:\n  - brick-keyword-two\n")
	brick.Refresh(context.Background())
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "-w", "{?@brickkw#1}"); err != nil {
		t.Fatalf("spray -w after the rewrite: %v", err)
	}
	if !seen.seen("/brick-keyword-two") {
		t.Fatalf("the rewritten keyword did not generate a request; paths=%v", seen.snapshot())
	}
	if err := os.Remove(filepath.Join(dir, "spray-common", "brick.yaml")); err != nil {
		t.Fatal(err)
	}
	brick.Refresh(context.Background())
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "-w", "{?@brickkw#1}"); err == nil {
		// An unknown keyword can expand to nothing without an error; the
		// requests are the proof either way.
		_ = err
	}
	if seen.seen("/brick-keyword-one") || seen.seen("/brick-keyword-two") {
		t.Fatalf("a deleted keyword still produced requests: %v", seen.snapshot())
	}
	write(t, dir, "spray-common/brick.yaml", "brickkw:\n  - brick-keyword-three\n")
	brick.Refresh(context.Background())
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "-w", "{?@brickkw#1}"); err != nil {
		t.Fatalf("spray -w after the second change: %v", err)
	}
	if !seen.seen("/brick-keyword-three") {
		t.Fatalf("the second keyword did not generate a request; paths=%v", seen.snapshot())
	}
}

// extractServer answers every path with a body that holds both extract
// markers, so a result line carries whichever regexp ran.
func extractServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>brick-a-11111 brick-b-22222 brick-c-33333</body></html>"))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestExtractFromTheBrickReachesSprayAndGogo(t *testing.T) {
	dir := t.TempDir()
	brick, set := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() {
		spraypkg.SetInstanceExtracts(nil)
		gogopkg.SetInstanceExtracts(nil)
	})
	write(t, dir, "extract/brick.yaml", "- name: brick-extract\n  regexps:\n    - brick-a-[0-9]{5}\n")
	brick.Refresh(context.Background())
	if !extractorNamed(gogopkg.InstanceExtracts(), "brick-extract") {
		t.Fatalf("the extract did not reach gogo's layer: %v", gogopkg.InstanceExtracts())
	}

	server := extractServer(t)
	lines, err := runSprayFamily(t, set, server.URL, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("spray --extract: %v", err)
	}
	if !outputHas(lines, "brick-a-11111") {
		t.Fatalf("the instance extract did not run; output=%q", lines)
	}

	write(t, dir, "extract/brick.yaml", "- name: brick-extract\n  regexps:\n    - brick-b-[0-9]{5}\n")
	brick.Refresh(context.Background())
	lines, err = runSprayFamily(t, set, server.URL, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("spray --extract after the rewrite: %v", err)
	}
	if outputHas(lines, "brick-a-11111") || !outputHas(lines, "brick-b-22222") {
		t.Fatalf("the rewritten extract did not win; output=%q", lines)
	}
	if err := os.Remove(filepath.Join(dir, "extract", "brick.yaml")); err != nil {
		t.Fatal(err)
	}
	brick.Refresh(context.Background())
	if extractorNamed(gogopkg.InstanceExtracts(), "brick-extract") {
		t.Fatal("the deleted extract stayed in gogo's layer")
	}
	lines, err = runSprayFamily(t, set, server.URL, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("spray --extract after the delete: %v", err)
	}
	if outputHas(lines, "brick-a-11111") || outputHas(lines, "brick-b-22222") {
		t.Fatalf("a deleted extract still ran; output=%q", lines)
	}

	// Second change: add it back with a third regexp.
	write(t, dir, "extract/brick.yaml", "- name: brick-extract\n  regexps:\n    - brick-c-[0-9]{5}\n")
	brick.Refresh(context.Background())
	lines, err = runSprayFamily(t, set, server.URL, "--extract", "brick-extract")
	if err != nil {
		t.Fatalf("spray --extract after the second change: %v", err)
	}
	if !outputHas(lines, "brick-c-33333") {
		t.Fatalf("the second extract did not run; output=%q", lines)
	}
}

func extractorNamed(extracts []*parsers.Extractor, name string) bool {
	for _, extract := range extracts {
		if extract != nil && strings.TrimSpace(extract.Name) == name {
			return true
		}
	}
	return false
}

func outputHas(lines []string, part string) bool {
	for _, line := range lines {
		if strings.Contains(line, part) {
			return true
		}
	}
	return false
}

// The proton files are routed by their directory, never by a tag; each route
// writes its consumer's instance layer, and both the proton command and
// spray's --keys see the instance template on the next call.
func TestProtonDirectoriesRouteToTheirLayers(t *testing.T) {
	dir := t.TempDir()
	brick, set := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() {
		sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil)
		sdkproton.SetInstanceTemplates(sdkproton.CategorySpray, nil)
		spraypkg.SetInstanceProtons(spraypkg.ProtonKindFoundKeys, nil)
		spraypkg.SetInstanceProtons(spraypkg.ProtonKindSprayProton, nil)
		sdkproton.SetInstanceFilterExts(nil)
		sdkproton.SetInstanceFilterDirs(nil)
	})

	write(t, dir, "proton/keys/k.yaml", protonDoc("brick-key", "brick-key-a"))
	write(t, dir, "proton/spray/s.yaml", protonDoc("brick-spray", "brick-spray-a"))
	write(t, dir, "proton/spray-proton/sp.yaml", protonDoc("brick-sp", "brick-sp-a"))
	brick.Refresh(context.Background())

	if got := sdkproton.InstanceTemplates(sdkproton.CategoryKeys); got["brick-key"] == nil || !bytes.Contains(got["brick-key"], []byte("brick-key-a")) {
		t.Fatalf("the keys template did not reach the proton layer: %v", got)
	}
	if got := spraypkg.InstanceProtons(spraypkg.ProtonKindFoundKeys); got["brick-key"] == nil {
		t.Fatalf("the keys template did not reach spray's found_keys layer: %v", got)
	}
	if got := sdkproton.InstanceTemplates(sdkproton.CategorySpray); got["brick-spray"] == nil {
		t.Fatalf("the spray template did not reach the proton layer: %v", got)
	}
	if got := spraypkg.InstanceProtons(spraypkg.ProtonKindSprayProton); got["brick-sp"] == nil {
		t.Fatalf("the spray-proton template did not reach spray's layer: %v", got)
	}

	// The proton command's two categories run the instance templates.
	work := t.TempDir()
	keysFile := write(t, work, "keys.txt", "brick-key-a\n")
	if out := runProton(t, work, "-i", keysFile, "-c", "keys", "--id", "brick-key"); !strings.Contains(out, "brick-key-a") {
		t.Fatalf("proton -c keys did not run the instance template:\n%s", out)
	}
	sprayFile := write(t, work, "spray.txt", "brick-spray-a\n")
	if out := runProton(t, work, "-i", sprayFile, "-c", "spray", "--id", "brick-spray"); !strings.Contains(out, "brick-spray-a") {
		t.Fatalf("proton -c spray did not run the instance template:\n%s", out)
	}

	// spray --keys runs both found_keys and spray_proton instance templates.
	server := bodyServer(t, "<html><body>brick-key-a brick-sp-a</body></html>")
	lines, err := runSprayFamily(t, set, server.URL, "--keys")
	if err != nil {
		t.Fatalf("spray --keys: %v", err)
	}
	if !outputHas(lines, "brick-key-a") || !outputHas(lines, "brick-sp-a") {
		t.Fatalf("spray --keys did not run the instance found_keys and spray_proton templates; output=%q", lines)
	}

	// The wrong directory is a plain build error, not a silent re-route: a
	// template under proton/gen is not a proton category.
	write(t, dir, "proton/gen/bad.yaml", protonDoc("brick-bad", "x"))
	if state := brick.Refresh(context.Background()); state.Error != "" {
		t.Fatalf("a proton file outside the categories became a rule: %v", state.Error)
	}

	// Rewrite with a new id, then delete and check the layer lets go.
	write(t, dir, "proton/keys/k.yaml", protonDoc("brick-key-2", "brick-key-b"))
	brick.Refresh(context.Background())
	if _, ok := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["brick-key"]; ok {
		t.Fatal("the rewritten proton file kept the old id")
	}
	if got := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["brick-key-2"]; got == nil {
		t.Fatal("the rewritten proton file did not reach the layer")
	}
	if err := os.Remove(filepath.Join(dir, "proton", "keys", "k.yaml")); err != nil {
		t.Fatal(err)
	}
	brick.Refresh(context.Background())
	if _, ok := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["brick-key-2"]; ok {
		t.Fatal("the deleted proton file stayed in the layer")
	}

	// Second change: add it back under a third id.
	write(t, dir, "proton/keys/k.yaml", protonDoc("brick-key-3", "brick-key-c"))
	brick.Refresh(context.Background())
	if got := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["brick-key-3"]; got == nil {
		t.Fatal("the second proton change did not reach the layer")
	}
}

// The proton-filters directory reaches the proton command's file walk: an
// extension or directory entry added in the library skips the next scan, and
// removing the file restores it.
func TestProtonFiltersReachTheCommand(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() {
		sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil)
		sdkproton.SetInstanceFilterExts(nil)
		sdkproton.SetInstanceFilterDirs(nil)
	})
	write(t, dir, "proton/keys/filter.yaml", protonDoc("brick-filter", "brick-filter-marker"))
	brick.Refresh(context.Background())

	work := t.TempDir()
	extDir := filepath.Join(work, "ext")
	write(t, extDir, "secret.conf", "brick-filter-marker\n")
	dirRoot := filepath.Join(work, "dir")
	write(t, dirRoot, "hotdir/secret.txt", "brick-filter-marker\n")

	scanExt := func() string { return runProton(t, work, "-i", extDir, "-c", "keys", "--id", "brick-filter") }
	scanDir := func() string { return runProton(t, work, "-i", dirRoot, "-c", "keys", "--id", "brick-filter") }

	if out := scanExt(); !strings.Contains(out, "brick-filter-marker") {
		t.Fatalf("the .conf file was not scanned before the filter:\n%s", out)
	}
	if out := scanDir(); !strings.Contains(out, "brick-filter-marker") {
		t.Fatalf("the hotdir file was not scanned before the filter:\n%s", out)
	}

	write(t, dir, "proton-filters/extensions.yaml", "always:\n  - .conf\n")
	write(t, dir, "proton-filters/directories.yaml", "skip:\n  - hotdir\n")
	brick.Refresh(context.Background())
	if out := scanExt(); strings.Contains(out, "brick-filter-marker") {
		t.Fatalf("the instance extension filter did not skip the .conf file:\n%s", out)
	}
	if out := scanDir(); strings.Contains(out, "brick-filter-marker") {
		t.Fatalf("the instance directory filter did not skip hotdir:\n%s", out)
	}

	if err := os.Remove(filepath.Join(dir, "proton-filters", "extensions.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "proton-filters", "directories.yaml")); err != nil {
		t.Fatal(err)
	}
	brick.Refresh(context.Background())
	if out := scanExt(); !strings.Contains(out, "brick-filter-marker") {
		t.Fatalf("removing the extension filter did not restore the scan:\n%s", out)
	}
	if out := scanDir(); !strings.Contains(out, "brick-filter-marker") {
		t.Fatalf("removing the directory filter did not restore the scan:\n%s", out)
	}

	// Second change: a different extension filter skips a different file.
	write(t, dir, "proton-filters/extensions.yaml", "always:\n  - .txt\n")
	brick.Refresh(context.Background())
	if out := scanDir(); strings.Contains(out, "brick-filter-marker") {
		t.Fatalf("the second extension filter did not skip the .txt file:\n%s", out)
	}
}

// protonDoc is one instance template that matches marker in any file and
// extracts it, so both the proton command and spray's --keys report it. The
// keys tag is what spray's --keys activation selects; the brick routes the
// file by its directory, never by this tag.
func protonDoc(id, marker string) string {
	return "id: " + id + "\ninfo:\n  name: " + id + "\n  severity: info\n  tags: keys\n" +
		"file:\n  - extensions:\n      - all\n    matchers:\n      - type: word\n        words:\n          - " + marker + "\n" +
		"    extractors:\n      - type: regex\n        regex:\n          - " + marker + "\n"
}

func bodyServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
