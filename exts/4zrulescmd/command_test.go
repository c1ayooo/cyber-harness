package rulescmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	rulesext "github.com/chainreactors/cyber/exts/4zrules"
	rulesconfig "github.com/chainreactors/cyber/exts/4zrules/config"
	filesext "github.com/chainreactors/cyber/exts/files"
	cfg "github.com/chainreactors/cyber/pkg/config"
	"github.com/chainreactors/cyber/tools/files"
	engineresources "github.com/chainreactors/cyber/tools/resources"
	"github.com/chainreactors/cyber/tools/scan/engine"
	sdkSpray "github.com/chainreactors/sdk/spray"
	spraycore "github.com/chainreactors/spray/core"
	"gopkg.in/yaml.v3"
)

// engines builds the scanner engines over the embedded rules, the way the scan
// composition does.
func engines(t *testing.T) *engine.Set {
	t.Helper()
	resources, err := engineresources.Init(context.Background(), engineresources.Options{})
	if err != nil {
		t.Fatal(err)
	}
	set := &engine.Set{Fingers: resources.Fingers, Neutron: resources.Neutron, Resources: resources}
	return set
}

// commandEnv loads the brick, the file service and the command registry, then
// the rules command, and returns the registry a model's bash call would use.
func commandEnv(t *testing.T, rulesDir string) (*engine.Set, *coretool.CommandRegistry, *hooks.Registry) {
	t.Helper()
	set := engines(t)
	registry := hooks.New()
	commands := coretool.NewCommandRegistry()
	fileService := filesext.New(files.Config{Directory: t.TempDir()})
	toolRegistry := coretool.NewToolRegistry()
	brick := rulesext.New(rulesconfig.Config{Dir: rulesDir})
	setExtensions(t,
		extension.Provided[telemetry.Logger](telemetry.NopLogger()),
		extension.Provided[*engine.Set](set),
		extension.Provided[*hooks.Registry](registry),
		toolRegistry,
		fileService,
		commands,
		brick,
		New(),
	)
	return set, commands, registry
}

func setExtensions(t *testing.T, provided ...extension.Extension) {
	t.Helper()
	set, err := extension.New(provided...)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close(context.Background()) })
}

func runRules(t *testing.T, commands *coretool.CommandRegistry, workDir string, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	_, err := commands.Run(context.Background(), append([]string{"rules"}, args...), &coretool.Execution{
		Dir: workDir, Stdout: &buf, Stderr: &buf, Stdin: strings.NewReader(""),
	})
	return buf.String(), err
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeIdentity(t *testing.T, workDir string) {
	t.Helper()
	writeFile(t, filepath.Join(workDir, ".zrcin", "identity.json"),
		`{"project_id":"p1","intent_id":"in_1","run_id":"r_1"}`)
}

// requestLog records every path the fake target was asked for; a dictionary is
// proven by the requests spray makes, not by a late result callback.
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

func runSprayDict(t *testing.T, set *engine.Set, target, dict string) error {
	t.Helper()
	config := sdkSpray.NewConfig().WithResourceProvider(set.Resources.SprayConfig)
	engine, err := sdkSpray.NewEngine(config)
	if err != nil {
		t.Fatalf("spray engine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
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
	return spraycore.RunWithArgs(ctx, []string{"-u", target, "-d", dict, "--no-bar", "--no-stat", "--client", "req"}, opts)
}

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

// A dictionary written through the command is what the next spray pseudo
// command reads; a rewrite replaces it, rm removes it, and a second write
// works again. The command's verdict is the node's word, not a guess.
func TestRulesPutReachesTheNextSprayCommand(t *testing.T) {
	oldNode := cfg.DefaultNodeID
	cfg.DefaultNodeID = "local"
	t.Cleanup(func() { cfg.DefaultNodeID = oldNode })

	dir := t.TempDir()
	work := t.TempDir()
	writeIdentity(t, work)
	set, commands, _ := commandEnv(t, dir)
	alpha := "rules-cmd-alpha-4a1"
	beta := "rules-cmd-beta-5b2"
	gamma := "rules-cmd-gamma-6c3"
	server, seen := dictServer(t, alpha, beta, gamma)

	dictPath := filepath.Join(work, "words.txt")
	writeFile(t, dictPath, alpha+"\n")
	out, err := runRules(t, commands, work, "put", "dicts", "cmd-paths", "--file", dictPath)
	if err != nil {
		t.Fatalf("rules put: %v (%s)", err, out)
	}
	if !strings.Contains(out, "applied: dicts/gen/cmd-paths.txt") {
		t.Fatalf("put verdict = %q; want applied", out)
	}
	// The sidecar carries what the session could substantiate.
	data, err := os.ReadFile(filepath.Join(dir, "dicts", "gen", "cmd-paths.txt.json"))
	if err != nil {
		t.Fatalf("source sidecar: %v", err)
	}
	var source struct {
		Project string `json:"project"`
		Intent  string `json:"intent"`
		Run     string `json:"run"`
		Node    string `json:"node"`
		At      string `json:"at"`
	}
	if err := json.Unmarshal(data, &source); err != nil {
		t.Fatalf("sidecar: %v", err)
	}
	if source.Project != "p1" || source.Intent != "in_1" || source.Run != "r_1" || source.Node != "local" || source.At == "" {
		t.Fatalf("sidecar = %+v", source)
	}

	seen.reset()
	if err := runSprayDict(t, set, server.URL, "cmd-paths"); err != nil {
		t.Fatalf("spray -d cmd-paths: %v", err)
	}
	if !seen.contains(alpha) {
		t.Fatalf("the command's dictionary word %q was not requested; requests = %v", alpha, seen.snapshot())
	}

	// The second change: rewrite and put again.
	writeFile(t, dictPath, beta+"\n")
	if out, err = runRules(t, commands, work, "put", "dicts", "cmd-paths", "--file", dictPath); err != nil {
		t.Fatalf("rules put after rewrite: %v (%s)", err, out)
	}
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "cmd-paths"); err != nil {
		t.Fatalf("spray -d cmd-paths after rewrite: %v", err)
	}
	if !seen.contains(beta) || seen.contains(alpha) {
		t.Fatalf("rewrite requests = %v; want only %q", seen.snapshot(), beta)
	}

	// rm removes the generated file; the name is unavailable again.
	if out, err = runRules(t, commands, work, "rm", "dicts", "cmd-paths"); err != nil {
		t.Fatalf("rules rm: %v (%s)", err, out)
	}
	if !strings.Contains(out, "applied: removed dicts/gen/cmd-paths.txt") {
		t.Fatalf("rm verdict = %q", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "dicts", "gen", "cmd-paths.txt")); !os.IsNotExist(err) {
		t.Fatalf("the generated file is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dicts", "gen", "cmd-paths.txt.json")); !os.IsNotExist(err) {
		t.Fatalf("the sidecar is still there: %v", err)
	}
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "cmd-paths"); err == nil {
		t.Fatal("a removed dictionary still resolved")
	}
	if seen.contains(alpha) || seen.contains(beta) {
		t.Fatalf("a removed dictionary was still requested: %v", seen.snapshot())
	}

	// A second write after the removal works like the first.
	writeFile(t, dictPath, gamma+"\n")
	if out, err = runRules(t, commands, work, "put", "dicts", "cmd-paths", "--file", dictPath); err != nil {
		t.Fatalf("rules put again: %v (%s)", err, out)
	}
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "cmd-paths"); err != nil {
		t.Fatalf("spray -d cmd-paths after the second write: %v", err)
	}
	if !seen.contains(gamma) {
		t.Fatalf("the second write's word %q was not requested", gamma)
	}

	// The built-in name is covered by the generated file and restored by rm.
	marker := "rules-cmd-cover-7d4"
	writeFile(t, dictPath, marker+"\n")
	if out, err = runRules(t, commands, work, "put", "dicts", "k8s", "--file", dictPath); err != nil {
		t.Fatalf("rules put k8s: %v (%s)", err, out)
	}
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "k8s"); err != nil {
		t.Fatalf("spray -d k8s: %v", err)
	}
	if !seen.contains(marker) {
		t.Fatalf("the generated k8s word %q was not requested", marker)
	}
	if out, err = runRules(t, commands, work, "rm", "dicts", "k8s"); err != nil {
		t.Fatalf("rules rm k8s: %v (%s)", err, out)
	}
	if !strings.Contains(out, "built-in of the same name is back") {
		t.Fatalf("rm verdict = %q; want the built-in restored", out)
	}
	seen.reset()
	if err := runSprayDict(t, set, server.URL, "k8s"); err != nil {
		t.Fatalf("the built-in k8s did not come back: %v", err)
	}
	word := firstBuiltinDictWord(t, set.Resources.SprayConfig("spray_dict"), "k8s")
	if !seen.contains(word) {
		t.Fatalf("the built-in word %q was not requested after the removal", word)
	}
}

// The kind list belongs to the brick: the command prints exactly what the node
// applies and the built-in counts.
func TestRulesKindsComesFromTheBrick(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	_, commands, _ := commandEnv(t, dir)
	out, err := runRules(t, commands, work, "kinds")
	if err != nil {
		t.Fatalf("rules kinds: %v", err)
	}
	for _, want := range []string{"- fingers", "- pocs", "- dicts", "k8s(57)", "common(115)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("kinds output = %q; missing %q", out, want)
		}
	}
	if strings.Contains(out, "extract") {
		t.Fatalf("kinds output lists a kind the brick does not apply: %q", out)
	}
}

func TestRulesRejectsAnUnsupportedKind(t *testing.T) {
	work := t.TempDir()
	dictPath := filepath.Join(work, "words.txt")
	writeFile(t, dictPath, "one\n")
	_, commands, _ := commandEnv(t, t.TempDir())
	out, err := runRules(t, commands, work, "put", "extract", "x", "--file", dictPath)
	if err == nil {
		t.Fatalf("an unsupported kind was accepted: %q", out)
	}
	if !strings.Contains(err.Error(), "not applied") || !strings.Contains(err.Error(), "fingers, pocs, dicts") {
		t.Fatalf("unsupported kind error = %v; want the supported list", err)
	}
}

func TestRulesRmOnlyTouchesGeneratedFiles(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	writeFile(t, filepath.Join(dir, "dicts", "operator.txt"), "one\n")
	_, commands, _ := commandEnv(t, dir)
	out, err := runRules(t, commands, work, "rm", "dicts", "operator")
	if err == nil {
		t.Fatalf("an operator file was removed: %q", out)
	}
	if !strings.Contains(err.Error(), "gen/") {
		t.Fatalf("rm refusal = %v; want it to name gen/", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "dicts", "operator.txt")); statErr != nil {
		t.Fatalf("the operator file is gone: %v", statErr)
	}
}

func TestRulesGetReadsBuiltinAndInstance(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	_, commands, _ := commandEnv(t, dir)
	builtin, err := runRules(t, commands, work, "get", "dicts", "k8s", "--builtin")
	if err != nil || strings.TrimSpace(builtin) == "" {
		t.Fatalf("built-in get = %q, %v", builtin, err)
	}
	dictPath := filepath.Join(work, "words.txt")
	writeFile(t, dictPath, "alpha\nbeta\n")
	if out, err := runRules(t, commands, work, "put", "dicts", "mine", "--file", dictPath); err != nil {
		t.Fatalf("put: %v (%s)", err, out)
	}
	instance, err := runRules(t, commands, work, "get", "dicts", "mine")
	if err != nil || instance != "alpha\nbeta\n" {
		t.Fatalf("instance get = %q, %v", instance, err)
	}
	if _, err := runRules(t, commands, work, "get", "dicts", "missing"); err == nil {
		t.Fatal("a missing rule was returned as empty")
	}
}

func TestRulesPutReportsPendingWhileAScanRuns(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	_, commands, hooksRegistry := commandEnv(t, dir)
	call := &aop.ToolCall{Id: "scan-1", Name: "spray"}
	hooks.Notify(context.Background(), hooksRegistry, toolhooks.Started, toolhooks.CallEvent{Call: call})
	dictPath := filepath.Join(work, "words.txt")
	writeFile(t, dictPath, "alpha\n")
	out, err := runRules(t, commands, work, "put", "dicts", "pending", "--file", dictPath)
	if err != nil {
		t.Fatalf("put while a scan runs: %v (%s)", err, out)
	}
	if !strings.Contains(out, "pending:") {
		t.Fatalf("put verdict = %q; want pending", out)
	}
	hooks.Notify(context.Background(), hooksRegistry, toolhooks.Completed, toolhooks.Completion{Call: call})
	status, err := runRules(t, commands, work, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, "dicts/gen/pending.txt") || !strings.Contains(status, "applied") {
		t.Fatalf("status after the scan = %q; want the file applied", status)
	}
}

func TestRulesPutReportsFailedForAnEmptyDictionary(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	_, commands, _ := commandEnv(t, dir)
	dictPath := filepath.Join(work, "empty.txt")
	writeFile(t, dictPath, "\n \n")
	out, err := runRules(t, commands, work, "put", "dicts", "empty", "--file", dictPath)
	if err == nil {
		t.Fatalf("an empty dictionary was accepted: %q", out)
	}
	if !strings.Contains(out, "failed:") || !strings.Contains(out, "dictionary is empty") {
		t.Fatalf("failed verdict = %q, %v", out, err)
	}
}

func TestRulesPutRejectsOversizedFiles(t *testing.T) {
	work := t.TempDir()
	big := filepath.Join(work, "big.txt")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), rulesext.MaxGeneratedFileSize+1), 0o644); err != nil {
		t.Fatal(err)
	}
	_, commands, _ := commandEnv(t, t.TempDir())
	out, err := runRules(t, commands, work, "put", "dicts", "big", "--file", big)
	if err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatalf("oversized put = %v (%s); want the size refusal", err, out)
	}
}
