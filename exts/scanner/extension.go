package scanner

import (
	"context"
	"fmt"
	"io/fs"

	curltools "github.com/chainreactors/cyber/tools/curl"
	"github.com/chainreactors/cyber/tools/cyberhub"
	gotools "github.com/chainreactors/cyber/tools/gogo"
	neutrontools "github.com/chainreactors/cyber/tools/neutron"
	"github.com/chainreactors/cyber/tools/scan"
	spraytools "github.com/chainreactors/cyber/tools/spray"
	zombietools "github.com/chainreactors/cyber/tools/zombie"
	"strings"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/prompt"
	"github.com/chainreactors/cyber/agent/provider"
	"github.com/chainreactors/cyber/agent/skills"
	"github.com/chainreactors/cyber/agent/subagent"
	"github.com/chainreactors/cyber/core/egress"
	"github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"

	scannerskills "github.com/chainreactors/cyber/exts/scanner/skills"
	"github.com/chainreactors/cyber/tools/files"
	"github.com/chainreactors/cyber/tools/resources"
	"github.com/chainreactors/cyber/tools/scan/engine"
	"github.com/chainreactors/utils/parsers"
)

// Config contains only scanner inputs selected by the Profile.
type Config struct {
	Resources resources.Options
	Crawler   scan.Crawler
	// AgentName tags the scanner worker's AOP events; the composition root
	// sets it (cyber-scan passes "cyber").
	AgentName string
	Verify    string
}

type Extension struct {
	config        Config
	workDir       string
	engines       *engine.Set
	logger        telemetry.Logger // 4z: the logger a reload reports under
	executionOnly bool
	toolsOnly     bool
	files         *files.Files
}

func New(config Config, workDir string) *Extension {
	return &Extension{config: config, workDir: workDir}
}

// NewExecution installs scanner commands without borrowing model, prompt, skills,
// or agent-loop resources. Engine ownership and command construction are shared
// with the AI-enhanced distribution.
func NewExecution(config Config, workDir string) *Extension {
	return &Extension{config: config, workDir: workDir, executionOnly: true}
}

// NewTools installs the scanner tool surface without the benchmark contract:
// the prompt contributions carry only the tool sections, and the skill bundle
// serves the tools-only skill document. Commands, file mounts, scanner subagent
// definitions, worker model configuration and the availability table match New.
func NewTools(config Config, workDir string) *Extension {
	return &Extension{config: config, workDir: workDir, toolsOnly: true}
}

func (e *Extension) Load(scope *extension.Scope) error {
	if e == nil || scope == nil {
		return fmt.Errorf("scanner extension is not configured")
	}
	logger, err := extension.Use[telemetry.Logger](scope)
	if err != nil {
		return err
	}
	endpoint, err := extension.Use[egress.Endpoint](scope)
	if err != nil {
		return err
	}
	stream, err := extension.Use[*events.Stream](scope)
	if err != nil {
		return err
	}
	if err := scan.ValidateVerify(e.config.Verify); err != nil {
		return err
	}
	proxyURL := endpoint.ProxyURL()
	if proxyURL == "" {
		proxyURL = e.config.Resources.Proxy
	}
	e.engines = engine.NewSet(nil) // 4z: the box a reload swaps generations into
	e.logger = logger              // 4z
	gen, err := engine.InitWithOptions(scope.Init(), e.config.Resources, logger)
	if err != nil {
		logger.Warnf("scanner engines init error=%q action=continue_without_scanners", err)
	}
	e.engines.Swap(gen)

	options := []scan.Option{scan.WithCrawler(e.config.Crawler)}
	if !e.executionOnly {
		providers, err := extension.Use[*provider.State](scope)
		if err != nil {
			return err
		}
		tools, err := extension.Use[coretool.Executor](scope)
		if err != nil {
			return err
		}
		store, err := extension.Use[*skills.Store](scope)
		if err != nil {
			return err
		}
		hookRegistry, err := extension.Use[*hooks.Registry](scope)
		if err != nil {
			return err
		}
		loop, err := extension.Use[agent.Loop](scope)
		if err != nil {
			return err
		}
		promptResolver, err := extension.Use[prompt.Resolver](scope)
		if err != nil {
			return err
		}
		// The tool contribution is registered before the benchmark contract so
		// its sections exist when cyberPromptContribution positions its own
		// between them; the benchmark contribution registers last and only on
		// the full distribution.
		contributions := []prompt.Contribution{scannerPromptContribution(), scannerToolsPromptContribution()}
		if !e.toolsOnly {
			contributions = append(contributions, cyberPromptContribution())
		}
		if err := extension.Add(scope, contributions...); err != nil {
			return err
		}
		bundle, bundleDiags := scannerskills.Bundle()
		skillFS := scannerskills.FS()
		if e.toolsOnly {
			bundle, bundleDiags = scannerskills.ToolsBundle()
			skillFS = scannerskills.ToolsFS()
		}
		for _, diag := range bundleDiags {
			logger.Warnf("scanner skills: %s %s", diag.Path, diag.Message)
		}
		if err := extension.Add(scope, bundle); err != nil {
			return err
		}
		// Mount the owned skill tree so the read tool resolves the command
		// DescriptionPaths; the store bundle above serves skill invocations.
		filesCap, err := extension.Use[*files.Files](scope)
		if err != nil {
			return err
		}
		e.files = filesCap
		for _, dir := range []string{"cyber", "scan"} {
			sub, err := fs.Sub(skillFS, dir)
			if err != nil {
				return err
			}
			if err := filesCap.Mount("cyber://skills/"+dir+"/", sub); err != nil {
				return err
			}
		}
		executor, err := extension.Use[subagent.Executor](scope)
		if err != nil {
			return err
		}
		readSkill := func(name string) string {
			content, ok, err := store.ReadVirtual("cyber://skills/scan/" + name + ".md")
			if !ok || err != nil {
				return ""
			}
			return content
		}
		if err := extension.Add(scope, scannerSubagents(readSkill)...); err != nil {
			return err
		}
		model, providerConfig := providers.Current()
		config := agent.Config{
			AgentName:      e.config.AgentName,
			Lifetime:       scope.Lifetime(),
			Hooks:          hookRegistry,
			Loop:           loop,
			Provider:       model,
			Tools:          tools,
			Model:          providerConfig.Model,
			MaxTokens:      providerConfig.MaxTokens,
			ContextWindow:  providerConfig.ContextWindow,
			Logger:         logger,
			Bus:            stream,
			PromptResolver: promptResolver,
		}
		currentConfig := func(ctx context.Context) agent.Config {
			if caller, ok := agent.ToolAgentConfig(ctx); ok {
				return caller
			}
			current := config
			model, pc := providers.Current()
			current.Provider = model
			current.Model, current.MaxTokens, current.ContextWindow = pc.Model, pc.MaxTokens, pc.ContextWindow
			return current
		}
		options = append(options,
			scan.WithVerification(e.config.Verify, func(ctx context.Context) bool { return currentConfig(ctx).Provider != nil }),
			scan.WithWorker(func(ctx context.Context, name string, loot parsers.Loot) (string, error) {
				config := currentConfig(ctx)
				if config.Provider == nil {
					return "", fmt.Errorf("scanner subagent %q requires a model provider", name)
				}
				result, err := executor.Execute(ctx, config, subagent.Request{Name: name, Input: subagent.Input{Payload: loot}})
				if err != nil {
					return "", err
				}
				if result == nil {
					return "", nil
				}
				return result.Output, nil
			}),
		)
	} else {
		options = append(options, scan.WithExecutionOnly(), scan.WithVerification(e.config.Verify, nil))
	}
	options = append(options, scan.WithLogger(logger))

	var values []coretool.Command
	values = append(values, curltools.NewCommand(logger, proxyURL, stream))
	if command, err := gotools.NewCommand(e.engines, logger, proxyURL, stream); err != nil {
		logger.Warnf("gogo unavailable: %v", err)
	} else {
		values = append(values, command)
	}
	if command, err := neutrontools.NewCommand(e.engines, logger, proxyURL, stream); err != nil {
		logger.Warnf("neutron unavailable: %v", err)
	} else {
		values = append(values, command)
	}
	if command, err := spraytools.NewCommand(e.engines, logger, proxyURL, stream); err != nil {
		logger.Warnf("spray unavailable: %v", err)
	} else {
		values = append(values, command)
	}
	if command, err := zombietools.NewCommand(e.engines, logger, proxyURL, stream); err != nil {
		logger.Warnf("zombie unavailable: %v", err)
	} else {
		values = append(values, command)
	}
	// cyberhub searches the fingerprint and POC index this extension builds, so
	// it is contributed by its owner. A nil index is not an empty one: the
	// command says how to configure the resources instead of reporting no hits.
	// The search takes the index of the generation current at each run, so
	// a reloaded rule set is searched from its next run on. 4z
	search := cyberhub.NewCyberhubSearch(nil)
	values = append(values, coretool.Command{
		Name: search.Name(), Usage: search.Usage(),
		DescriptionPath: "cyber://skills/runtime/search.md",
		Run: func(ctx context.Context, execution *coretool.Execution) (any, error) {
			gen := e.engines.Acquire()
			if gen == nil {
				return search.Run(ctx, execution)
			}
			defer e.engines.Release(gen)
			return cyberhub.NewCyberhubSearch(gen.Index).Run(ctx, execution)
		},
	})
	cur := e.engines.Current()
	if cur == nil || cur.Gogo == nil || cur.Spray == nil {
		logger.Warnf("scan unavailable: scan engines are unavailable")
	} else {
		if proxyURL != "" {
			options = append(options, scan.WithProxy(proxyURL))
		}
		if stream != nil {
			options = append(options, scan.WithEvents(stream))
		}
		impl := scan.New(e.engines, options...)
		values = append(values, coretool.Command{
			Name: impl.Name(), Usage: impl.Usage(), QuickReference: impl.QuickReference(),
			DescriptionPath: "cyber://skills/cyber/okf/easm/scan.md",
			Run:             impl.Run,
		})
	}
	if err := extension.Add(scope, values...); err != nil {
		return err
	}
	return extension.Provide[*Availability](scope, availability(values, e.engines.Current()))
}

func (e *Extension) Close(ctx context.Context) error {
	if e == nil {
		return nil
	}
	if e.files != nil {
		for _, dir := range []string{"scan", "cyber"} {
			if err := e.files.Unmount(ctx, "cyber://skills/"+dir+"/"); err != nil {
				return err
			}
		}
		e.files = nil
	}
	e.engines.Close() // 4z: a generation still held closes when its holder releases it
	e.engines = nil
	return nil
}

// ReloadRules rebuilds the scanner engines from the rule library as it is on
// disk now and makes them the current generation. Running scans keep the
// generation they started with; the next run uses the new one. When a
// revision is asked for, the library has to say it is at that revision
// first (its .revision file), so content is never swapped in before it has
// arrived; a failed rebuild leaves the current generation untouched. 4z
func (e *Extension) ReloadRules(ctx context.Context, revision string) error {
	if e == nil || e.engines == nil {
		return fmt.Errorf("scanner engines are unavailable")
	}
	if want := strings.TrimSpace(revision); want != "" {
		have, err := resources.RuleRevision(e.config.Resources.RuleDir)
		if err != nil {
			return fmt.Errorf("rule library revision: %w", err)
		}
		if have != want {
			return fmt.Errorf("rule library is at revision %s, asked for %s", short(have), short(want))
		}
	}
	gen, err := engine.InitWithOptions(ctx, e.config.Resources, e.logger)
	if err != nil {
		return fmt.Errorf("rebuild scanner engines: %w", err)
	}
	e.engines.Swap(gen)
	return nil
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

var _ extension.Extension = (*Extension)(nil)
