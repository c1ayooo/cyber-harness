package host

import (
	fenceext "github.com/chainreactors/cyber/exts/4zfence"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	jevext "github.com/chainreactors/cyber/exts/jev"
	mcpext "github.com/chainreactors/cyber/exts/mcp"
	passiveconfig "github.com/chainreactors/cyber/exts/passive/config"
	searchext "github.com/chainreactors/cyber/exts/search"
	cfg "github.com/chainreactors/cyber/pkg/config"
	"sort"
)

// productSections are the product sections the Hub's shared codec carries:
// the guardrail approval section, the fence judge section, the jev section,
// the passive-recon section, the MCP servers, and the web-search section.
// The control plane edits the interaction mode, the JEV switches, the recon
// credentials and the search keys on the Hub document, and UpdateConfig
// distributes it to every node — the live switches and the credentials those
// edits ride. The mcp section rides too because a Web-transport node takes
// the distributed document as its whole extension set (ResolveDistributedRuntime
// merges it over the node's own Extensions), so a section the Hub does not
// declare would be stripped from every node it reaches.
func productSections() []cfg.Section {
	return append([]cfg.Section{guardrailext.Section(), fenceext.Section(), jevext.Section(), passiveconfig.Section(),
		mcpSectionWithMaskedCredentials(), searchext.Section()}, searchext.Sections()...)
}

// mcpSectionWithMaskedCredentials wraps the MCP section declaration with the
// fork's credential masking: every server's env and headers are credential
// carriers (API keys, auth tokens), and the Hub's config view masks them per
// server instead of echoing them back.
func mcpSectionWithMaskedCredentials() cfg.Section {
	section := mcpext.Section()
	section.SecretPaths = func(fields map[string]any) []string {
		servers, _ := fields["mcpServers"].(map[string]any)
		var paths []string
		for name, entry := range servers {
			server, _ := entry.(map[string]any)
			if server == nil {
				continue
			}
			if _, ok := server["env"]; ok {
				paths = append(paths, "mcpServers."+name+".env")
			}
			if _, ok := server["headers"]; ok {
				paths = append(paths, "mcpServers."+name+".headers")
			}
		}
		sort.Strings(paths)
		return paths
	}
	return section
}
