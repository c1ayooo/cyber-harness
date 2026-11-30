package host

import (
	fenceext "github.com/chainreactors/cyber/exts/4zfence"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// productSections are the two product sections the Hub's shared codec carries:
// the guardrail approval section and the fence judge section. The control
// plane edits the interaction mode on the Hub document, and UpdateConfig
// distributes it to every node — the live switch the guardrail mode rides.
// Every other product section stays node-only: the scan reads it from its own
// file, and the Hub's codec keeps refusing it.
func productSections() []cfg.Section {
	return []cfg.Section{guardrailext.Section(), fenceext.Section()}
}
