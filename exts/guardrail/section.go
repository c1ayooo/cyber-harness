package guardrail

import (
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// Section is the guardrail section's declaration: the approval queue's own
// fields (provider none/jev, mode, review_timeout, the JEV screening rules).
// Declare registers it for the node's registry; the Hub's shared codec
// registers the same value so the interaction mode rides the distributed
// configuration (the guardrail mode live switch).
func Section() cfg.Section {
	return cfg.Section{Key: ConfigKey, New: func() any { return &Config{Rules: (Rules{}).defaults(), Mode: ModeAuto, ReviewTimeout: "5m"} }, Validate: func(v any) error { _, err := v.(*Config).timeout(); return err }}
}
