package assembly

import (
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// DocumentSections exposes the node's own declaration graph — the same sealed
// registry `config validate` and `config show` run — so a control plane can
// validate a node document with the engine's own verdicts and error text
// instead of keeping a second copy of the accepted-root list. Read-only use:
// the registry is sealed, Add is refused, and Decode/Normalize only read.
func DocumentSections() *cfg.Sections { return defaultSections() }
