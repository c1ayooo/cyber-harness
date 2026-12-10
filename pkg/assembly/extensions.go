package assembly

import (
	"os"
	"path/filepath"
	"slices"

	opsext "github.com/c1ayooo/4zops/extension"
	githubtool "github.com/c1ayooo/4zops/github/tool"
	opstool "github.com/c1ayooo/4zops/ops/tool"
	webshellext "github.com/c1ayooo/4zwebshell/extension"
	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/prompt"
	"github.com/chainreactors/cyber/core/extension"
	auditskillsext "github.com/chainreactors/cyber/exts/4zauditskills"
	honeyext "github.com/chainreactors/cyber/exts/4zhoney"
	skillswatch "github.com/chainreactors/cyber/exts/4zskillswatch"
	loopext "github.com/chainreactors/cyber/exts/agent"
	arsenalext "github.com/chainreactors/cyber/exts/arsenal"
	"github.com/chainreactors/cyber/exts/gateway"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	mcpext "github.com/chainreactors/cyber/exts/mcp"
	okfext "github.com/chainreactors/cyber/exts/okf"
	proxyext "github.com/chainreactors/cyber/exts/proxy"
	ptyext "github.com/chainreactors/cyber/exts/pty"
	relayext "github.com/chainreactors/cyber/exts/relay"
	searchext "github.com/chainreactors/cyber/exts/search"
	subagentext "github.com/chainreactors/cyber/exts/subagent"
	terminalext "github.com/chainreactors/cyber/exts/terminal"
	cfg "github.com/chainreactors/cyber/pkg/config"
	harness "github.com/chainreactors/cyber/pkg/harness"
	"github.com/chainreactors/cyber/tools/scan"
)

// extensions returns the product's extensions in load order. Gateway binds
// configuration to the existing owners before their consumers are loaded.
func extensions(config appConfig, loop agent.Loop, workDir string, proxy *proxyext.Extension, guardrailConfig guardrailext.Config, judge Judge, sessionOption ...bool) ([]extension.Extension, error) {
	session := len(sessionOption) > 0 && sessionOption[0]
	config.DataDir = cfg.ResolveDataDir(config.DataDir)
	config.Scanner.Resources.CacheDir = filepath.Join(config.DataDir, "cache")

	bundle, err := EmbeddedBundle()
	if err != nil {
		return nil, err
	}
	arsenal, err := arsenalext.New(filepath.Join(config.DataDir, "arsenal"), ToolSpec.ManagerOption(bundle))
	if err != nil {
		return nil, err
	}
	childEnv := map[string]string{"PATH": arsenal.BinPath() + string(os.PathListSeparator) + os.Getenv("PATH")}

	extensions, err := harness.BaseExtensions(harness.BaseConfig{
		Guardrail:  guardrailConfig,
		Policy:     judge.Ahead,
		Directory:  workDir,
		SkillPaths: config.CLISkillPaths,
		Terminal:   terminalext.Config{Environment: childEnv, HiddenCommands: []string{"ops"}},
		Provider:   config.Provider,
		Logger:     config.Logger,
		Egress:     proxy,
	})
	if err != nil {
		return nil, err
	}
	extensions = append(extensions, judge.Behind...)
	// The skill watcher keeps the store in step with the skill directories
	// (4zrcin 39 号): an uploaded skill reaches the next turn without a
	// restart. It borrows the library's own scan (Reloader), so it re-scans
	// exactly what the first load scanned; bundles survive replaces.
	extensions = append(extensions, skillswatch.New(skillswatch.Config{}))
	engines, passiveBindings := Engines(EnginesInput{
		SkipEngines: config.SkipEngines, Scanner: config.Scanner, Rules: config.Rules, Recon: config.Recon, ReconCredentials: config.ReconCredentials,
	}, workDir)
	search := searchext.New(searchext.Options{TavilyKeys: config.TavilyKeys})
	// Relay is a capability of its own: gateway creates its client, and the
	// extension after gateway exposes it only when gateway.relay is set.
	relay := relayext.New()
	bindings := append([]gateway.Kind{proxy.Gateway(config.ProxyService)}, search.Gateway()...)
	bindings = append(bindings, passiveBindings...)
	bindings = append(bindings, relay.Gateway())
	extensions = append(extensions, gateway.New(config.Gateway, bindings...), relay)
	// The loop installation publishes agent.Loop before its consumers.
	extensions = append(extensions, okfext.New(prompt.MainSystem, scan.ScannerSystemTarget), loopext.New(loop))
	// The audit skill documents ride every ordinary node, capture included:
	// discoverable in the skill list and readable under cyber://skills/audit/,
	// with no prompt sections of their own.
	extensions = append(extensions, auditskillsext.New())
	if !toolExcluded("subagent") || !config.SkipEngines {
		extensions = append(extensions, subagentext.New())
	}
	extensions = append(extensions, arsenal)

	// Webshell management (4zrcin docs/webshell.md): one ledger in the control plane,
	// two executors. The tools run a shell from this host and read the ledger
	// over the run's own identity, so a capture node pays nothing for a call it never gets.
	extensions = append(extensions, webshellext.New(webshellext.Config{NodeID: cfg.DefaultNodeID}))
	// The ops node executor (4zrcin ticket 35-05): one command on the same
	// operator command channel as the webshell control path. Hidden from model
	// discovery; absent assembly leaves the command unknown. Its dialer is
	// direct (Config.Proxy empty) and does not borrow the model-tool egress
	// endpoint, whose per-call lease an ops task never carries.
	opsExtension := opsext.New(opsext.Config{})
	extensions = append(extensions, opsExtension)
	if optionalToolEnabled(config.OptionalTools, "github") {
		extensions = append(extensions, githubtool.NewFromEnv())
	}
	// Connection registration is a model tool on the same participant surface
	// webshell_register uses; the control plane seals the credential and owns
	// the source, so a turn cannot read it back or choose its provenance.
	if optionalToolEnabled(config.OptionalTools, "ops") {
		extensions = append(extensions, opstool.NewFromEnv())
	}
	if session {
		// The PTY bridge gains the SSH terminal and file transfer sources as
		// options on its existing brick; both live in the 4zops adapter.
		extensions = append(extensions, ptyext.New(
			ptyext.WithOpener("ssh", opsExtension.TerminalOpener()),
			ptyext.WithOpener("file", opsExtension.FileOpener()),
		))
	}

	// Honeypot signatures ride scan artifacts and captured HTTP flows as a
	// 4zrcin.HoneypotVerdict sidecar. Capture-only nodes keep the brick: their
	// captured flows are the only observations they see.
	extensions = append(extensions, honeyext.New())

	// The engine block is the recipe boundary (4zrcin docs/rules.md): --capture-only
	// skips it entirely, so the proxy and guardrail above are the capture
	// mode's actual payload.
	extensions = append(extensions, engines...)
	if optionalToolEnabled(config.OptionalTools, "search") {
		extensions = append(extensions, search)
	}
	browser, err := browserExtension(config, workDir)
	if err != nil {
		return nil, err
	}
	if browser != nil {
		extensions = append(extensions, browser)
	}
	record, err := recordExtension(config, workDir)
	if err != nil {
		return nil, err
	}
	if record != nil {
		extensions = append(extensions, record)
	}
	// External MCP servers are operator configuration, not a distribution
	// capability: an empty section leaves the graph unchanged (mcp_test.go).
	if len(config.MCP.MCPServers) > 0 {
		extensions = append(extensions, mcpext.New(config.MCP.MCPServers))
	}
	return extensions, nil
}

func optionalToolEnabled(selected []string, name string) bool {
	return len(selected) == 0 || slices.Contains(selected, name)
}
