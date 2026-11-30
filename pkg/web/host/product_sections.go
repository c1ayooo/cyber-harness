package host

import (
	fenceext "github.com/chainreactors/cyber/exts/4zfence"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	jevext "github.com/chainreactors/cyber/exts/jev"
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// productSections are the product sections the Hub's shared codec carries:
// the guardrail approval section, the fence judge section, and the jev
// section. The control plane edits the interaction mode and the JEV switches
// on the Hub document, and UpdateConfig distributes it to every node — the
// live switches those edits ride. Every other product section stays
// node-only: the scan reads it from its own file, and the Hub's codec keeps
// refusing it.
func productSections() []cfg.Section {
	return []cfg.Section{guardrailext.Section(), fenceext.Section(), jevext.Section()}
}
