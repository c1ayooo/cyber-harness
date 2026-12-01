package rulescmd

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/core/egress"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"
	rulesext "github.com/chainreactors/cyber/exts/4zrules"
	rulesconfig "github.com/chainreactors/cyber/exts/4zrules/config"
	filesext "github.com/chainreactors/cyber/exts/files"
	terminalext "github.com/chainreactors/cyber/exts/terminal"
	"github.com/chainreactors/cyber/tools/files"
	"github.com/chainreactors/cyber/tools/scan/engine"
	terminaltool "github.com/chainreactors/cyber/tools/terminal"
)

// scanControl is a scan-like command that blocks until the test releases it.
// It is reached through the real bash tool and the real command registry, so
// the idle gate is exercised on the path the model actually uses.
type scanControl struct {
	mu          sync.Mutex
	started     chan struct{}
	release     chan struct{}
	releaseOnce *sync.Once
	result      chan bool
	check       func() bool
}

func (c *scanControl) begin(check func() bool) (<-chan struct{}, chan struct{}, <-chan bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.started = make(chan struct{})
	c.release = make(chan struct{})
	c.releaseOnce = &sync.Once{}
	c.result = make(chan bool, 1)
	c.check = check
	return c.started, c.release, c.result
}

// releaseNow unblocks the current command once; cleanup and the test can both
// call it.
func (c *scanControl) releaseNow() {
	c.mu.Lock()
	once, release := c.releaseOnce, c.release
	c.mu.Unlock()
	if once != nil && release != nil {
		once.Do(func() { close(release) })
	}
}

func (c *scanControl) run() {
	c.mu.Lock()
	started, release, result, check := c.started, c.release, c.result, c.check
	c.mu.Unlock()
	close(started)
	ok := true
	if check != nil {
		ok = check()
	}
	result <- ok
	<-release
}

type scanCommand struct{ control *scanControl }

func (s *scanCommand) Load(scope *extension.Scope) error {
	return extension.Add(scope, coretool.Command{
		Name:  "scan",
		Usage: "scan",
		Run: func(context.Context, *coretool.Execution) (any, error) {
			s.control.run()
			return nil, nil
		},
	})
}

// idleEnv composes the brick, the rules command, the command registry and the
// real bash tool over a blocking "scan" command.
func idleEnv(t *testing.T, rulesDir, workDir string) (*rulesext.Extension, *coretool.CommandRegistry, *scanControl, *terminaltool.BashTool) {
	t.Helper()
	set := engines(t)
	hooksRegistry := hooks.New()
	commands := coretool.NewCommandRegistry()
	fileService := filesext.New(files.Config{Directory: t.TempDir()})
	toolRegistry := coretool.NewToolRegistry()
	brick := rulesext.New(rulesconfig.Config{Dir: rulesDir})
	control := &scanControl{}
	// The bash tool is built by its owning extension, the way a real host
	// assembles it; a test must not reach for the constructor itself.
	var bash *terminaltool.BashTool
	borrow := extension.Func{LoadFunc: func(scope *extension.Scope) error {
		var err error
		bash, err = extension.Use[*terminaltool.BashTool](scope)
		return err
	}}
	setExtensions(t,
		extension.Provided[telemetry.Logger](telemetry.NopLogger()),
		extension.Provided[*engine.Set](set),
		extension.Provided[*hooks.Registry](hooksRegistry),
		extension.Provided[egress.Endpoint](egress.Disabled()),
		toolRegistry,
		fileService,
		commands,
		&scanCommand{control: control},
		brick,
		New(),
		terminalext.New(terminalext.Config{Directory: workDir, Timeout: 60}),
		borrow,
	)
	return brick, commands, control, bash
}

// A rules put issued while a scan-like pseudo-command is running through the
// real bash tool must wait for the engines: the command's execution is what
// holds the gate, not the name of the model's tool call (which is bash).
func TestARulesPutWaitsForABashScanCommand(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	_, commands, control, bash := idleEnv(t, dir, work)
	started, _, _ := control.begin(nil)
	t.Cleanup(control.releaseNow)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := bash.Execute(ctx, `{"command":"scan"}`)
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the scan command did not start through bash")
	}

	dictPath := filepath.Join(work, "words.txt")
	writeFile(t, dictPath, "alpha\n")
	out, err := runRules(t, commands, work, "put", "dicts", "pending", "--file", dictPath)
	if err != nil {
		t.Fatalf("rules put: %v (%s)", err, out)
	}
	if !strings.Contains(out, "pending:") {
		t.Fatalf("rules put during a bash scan = %q; want pending (the scan is running)", out)
	}

	control.releaseNow()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bash scan: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the bash scan did not finish")
	}
	status, err := runRules(t, commands, work, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, "dicts/gen/pending.txt") || !strings.Contains(status, "applied") {
		t.Fatalf("status after the scan = %q; want the pending change applied", status)
	}
}

// A change waiting at the start of a scan-like command is applied before that
// command reads the engines: the start hook is the trigger, not the watcher.
func TestAPendingChangeAppliesBeforeTheNextBashScan(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	brick, _, control, bash := idleEnv(t, dir, work)
	// A direct file write is pending until the brick sees it; nothing applies
	// it between this line and the command's start except the start hook.
	writeFile(t, filepath.Join(dir, "dicts", "direct.txt"), "direct\n")
	started, _, result := control.begin(func() bool {
		for _, file := range brick.Status().Files {
			if file.Path == "dicts/direct.txt" && file.State == "applied" {
				return true
			}
		}
		return false
	})
	t.Cleanup(control.releaseNow)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := bash.Execute(ctx, `{"command":"scan"}`)
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the scan command did not start through bash")
	}
	if ok := <-result; !ok {
		t.Fatal("the pending change was not applied before the scan command ran")
	}
	control.releaseNow()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bash scan: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the bash scan did not finish")
	}
}
