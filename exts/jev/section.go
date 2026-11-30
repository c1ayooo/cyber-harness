package jev

import (
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// Section is the jev section's declaration (credentials, model, timeout, and
// the two live switches). Declare registers it for the node's registry; the
// Hub's shared codec registers the same value so the operator document's jev
// section rides the distributed configuration — the switches' online path,
// and the reason a pushed document replaces the node file's own section.
func Section() cfg.Section {
	return configSection
}
