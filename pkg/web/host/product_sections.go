package host

import (
	fenceext "github.com/chainreactors/cyber/exts/4zfence"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	jevext "github.com/chainreactors/cyber/exts/jev"
	passiveconfig "github.com/chainreactors/cyber/exts/passive/config"
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// productSections are the product sections the Hub's shared codec carries:
// the guardrail approval section, the fence judge section, the jev section,
// and the passive-recon section. The control plane edits the interaction mode,
// the JEV switches and the recon credentials on the Hub document, and
// UpdateConfig distributes it to every node — the live switches and the source
// keys those edits ride. Every other product section stays node-only: the scan
// reads it from its own file, and the Hub's codec keeps refusing it.
func productSections() []cfg.Section {
	return []cfg.Section{guardrailext.Section(), fenceext.Section(), jevext.Section(), passiveconfig.Section()}
}
