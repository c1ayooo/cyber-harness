package main

import (
	"os"
	"path/filepath"
	"slices"

	wafslowdownext "github.com/c1ayooo/4zcontrol/extension/wafslowdown"
	opsext "github.com/c1ayooo/4zops/extension"
	githubtool "github.com/c1ayooo/4zops/github/tool"
	opstool "github.com/c1ayooo/4zops/ops/tool"
	pierext "github.com/c1ayooo/4zpier/extension"
	webshellext "github.com/c1ayooo/4zwebshell/extension"
	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/prompt"
	"github.com/chainreactors/cyber/core/extension"
	loopext "github.com/chainreactors/cyber/exts/agent"
	arsenalext "github.com/chainreactors/cyber/exts/arsenal"
	"github.com/chainreactors/cyber/exts/gateway"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	mcpext "github.com/chainreactors/cyber/exts/mcp"
	okfext "github.com/chainreactors/cyber/exts/okf"
	protonext "github.com/chainreactors/cyber/exts/proton"
	proxyext "github.com/chainreactors/cyber/exts/proxy"
	ptyext "github.com/chainreactors/cyber/exts/pty"
	relayext "github.com/chainreactors/cyber/exts/relay"
	scannerext "github.com/chainreactors/cyber/exts/scanner"
	searchext "github.com/chainreactors/cyber/exts/search"
	subagentext "github.com/chainreactors/cyber/exts/subagent"
	terminalext "github.com/chainreactors/cyber/exts/terminal"
	cfg "github.com/chainreactors/cyber/pkg/config"
	harness "github.com/chainreactors/cyber/pkg/harness"
	"github.com/chainreactors/cyber/tools/katana"
	"github.com/chainreactors/cyber/tools/scan"
)

// extensions returns the product's extensions in load order, followed by the
// options the PTY bridge is built with. Gateway binds configuration to the
// existing owners before their consumers are loaded.
func extensions(config appConfig, loop agent.Loop, workDir string, proxy *proxyext.Extension, guardrailConfig guardrailext.Config) ([]extension.Extension, []ptyext.Option, *scannerext.Extension, error) {
	config.DataDir = cfg.ResolveDataDir(config.DataDir)
	// scannerExtension is kept for the profile: a rule reload goes through it. 4z
	var scannerExtension *scannerext.Extension
	config.Scanner.Resources.CacheDir = filepath.Join(config.DataDir, "cache")
	// 4z: the control plane names its rule library through the environment; a
	// node started without one keeps the embedded resources alone.
	config.Scanner.Resources.RuleDir = os.Getenv("CYBER_RULES_DIR")

	bundle, err := EmbeddedBundle()
	if err != nil {
		return nil, nil, nil, err
	}
	arsenal, err := arsenalext.New(filepath.Join(config.DataDir, "arsenal"), ToolSpec.ManagerOption(bundle))
	if err != nil {
		return nil, nil, nil, err
	}
	childEnv := map[string]string{"PATH": arsenal.BinPath() + string(os.PathListSeparator) + os.Getenv("PATH")}

	extensions, err := harness.BaseExtensions(harness.BaseConfig{
		Guardrail:  guardrailConfig,
		Directory:  workDir,
		SkillPaths: config.CLISkillPaths,
		Terminal:   terminalext.Config{Environment: childEnv, HiddenCommands: []string{opsext.CommandName}},
		Provider:   config.Provider,
		Logger:     config.Logger,
		Egress:     proxy,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	discovery, passive := discoveryExtensions(config)
	search := searchext.New(searchext.Options{TavilyKeys: config.TavilyKeys})
	// Relay is a capability of its own: gateway creates its client, and the
	// extension after gateway exposes it only when gateway.relay is set.
	relay := relayext.New()
	bindings := append(passive.Gateway(config.Recon.Service), proxy.Gateway(config.ProxyService), relay.Gateway())
	bindings = append(bindings, search.Gateway()...)
	extensions = append(extensions, gateway.New(config.Gateway, bindings...), relay)
	// The loop installation publishes agent.Loop, so it precedes every
	// extension that runs against one.
	// CYBER_EXCLUDE_TOOLS=benchmark removes the OKF reporting extension: an
	// embedded host that owns the ledger reports findings through its own
	// interface, so the okf.markdown prompt section, the okf command and the
	// reference bundle stay out of its prompt surface.
	if !toolExcluded("benchmark") {
		extensions = append(extensions, okfext.New(prompt.MainSystem, scan.ScannerSystemTarget))
	}
	extensions = append(extensions, loopext.New(loop))
	// CYBER_EXCLUDE_TOOLS removes the model-facing subagent tool (profile.go
	// skips subagentext.NewTools). The Point itself is only dropped when no
	// engine extension is composed: the scan engines install scanner subagent
	// definitions and borrow the Subagent capability, so dropping it there would
	// break their composition rather than expose a tool.
	if !toolExcluded("subagent") || !config.SkipEngines {
		extensions = append(extensions, subagentext.New())
	}
	extensions = append(extensions, arsenal)

	// 4zrcin product adapters. Managed WebShell (docs/webshell.md): one ledger
	// in the control plane, two executors here. The ops node executor
	// (docs/ops.md) is one command on the same operator command channel. It is
	// hidden from model discovery, and its dialer is direct (Config.Proxy
	// empty): it does not borrow the model-tool egress endpoint, whose per-call
	// lease an ops task never carries.
	extensions = append(extensions,
		webshellext.New(webshellext.Config{NodeID: cfg.DefaultNodeID}),
		opsext.New(opsext.Config{}))
	opsExtension := extensions[len(extensions)-1].(*opsext.Extension)
	// Pier tools (4zpier/tools): pier_deploy puts a service on a Linux host
	// over SSH, pier_tunnel publishes local ports through a SOCKS5 BIND relay.
	extensions = append(extensions, pierext.New(pierext.Config{}))
	ptyOptions := []ptyext.Option{
		ptyext.WithOpener("ssh", opsExtension.TerminalOpener()),
		ptyext.WithOpener("file", opsExtension.FileOpener()),
	}
	// WAF outbound slowdown (4zcontrol/extension/wafslowdown): after a
	// confirmed WAF stop the control plane resumes the intent with a pacing
	// payload on that one turn (wafpolicy's SlowdownExtension — JSON in a
	// request extension, no protocol change), and this extension reads it off
	// the run context (local patch 38) at tool.before. Composed
	// unconditionally: a turn whose request carries no payload is never paced.
	extensions = append(extensions, wafslowdownext.New())
	// GitHub intelligence and ops connection registration are model tools the
	// operator selects through agent.tools.
	if optionalToolEnabled(config.OptionalTools, "github") {
		extensions = append(extensions, githubtool.NewFromEnv())
	}
	if optionalToolEnabled(config.OptionalTools, "ops") {
		extensions = append(extensions, opstool.NewFromEnv())
	}

	if !config.SkipEngines {
		config.Scanner.Crawler = katana.Crawl
		// CYBER_EXCLUDE_TOOLS=benchmark builds the scanner extension without
		// the benchmark role contract; the tool surface is identical.
		if toolExcluded("benchmark") {
			scannerExtension = scannerext.NewTools(config.Scanner, workDir)
		} else {
			scannerExtension = scannerext.New(config.Scanner, workDir)
		}
		extensions = append(extensions, scannerExtension)
		extensions = append(extensions, protonext.New(protonext.Config{Directory: workDir}))

		extensions = append(extensions, discovery...)
	}
	if optionalToolEnabled(config.OptionalTools, "search") {
		extensions = append(extensions, search)
	}
	browser, err := browserExtension(config, workDir)
	if err != nil {
		return nil, nil, nil, err
	}
	if browser != nil {
		extensions = append(extensions, browser)
	}
	record, err := recordExtension(config, workDir)
	if err != nil {
		return nil, nil, nil, err
	}
	if record != nil {
		extensions = append(extensions, record)
	}
	// External MCP servers are operator configuration, not a distribution
	// capability: an empty section keeps the graph identical to a build that
	// never linked this extension.
	if len(config.MCP.MCPServers) > 0 {
		extensions = append(extensions, mcpext.New(config.MCP.MCPServers))
	}
	return extensions, ptyOptions, scannerExtension, nil
}

func optionalToolEnabled(selected []string, name string) bool {
	return len(selected) == 0 || slices.Contains(selected, name)
}
