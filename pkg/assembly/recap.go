package assembly

import (
	"fmt"

	cfg "github.com/chainreactors/cyber/pkg/config"
)

// recapConfigKey is the configuration section that switches the display-only
// recap worker (FORK.md patch 16). The default keeps the official behaviour:
// one summary after every finished turn, produced by its own model call and
// never fed back into the session context.
const recapConfigKey = "recap"

// recapConfig is the section's shape. Enabled defaults to true; an absent
// section must assemble the worker exactly as upstream does.
type recapConfig struct {
	Enabled bool `json:"enabled" config:"enabled" description:"Produce a display-only turn recap (default true; its model call is not reported as usage)"`
}

func recapSection() cfg.Section {
	return cfg.Section{
		Key: recapConfigKey,
		New: func() any { return &recapConfig{Enabled: true} },
	}
}

// readRecap decodes the recap switch from a parsed option set. The default
// lives only in the section factory.
func readRecap(option *cfg.Option) (recapConfig, error) {
	if option == nil {
		return recapConfig{}, fmt.Errorf("recap configuration requires an option")
	}
	if option.Resolved != nil {
		decoded, err := cfg.Get[*recapConfig](option.Resolved, recapConfigKey)
		if err != nil {
			return recapConfig{}, err
		}
		return *decoded, nil
	}
	raw, err := recapSection().Decode(option.Extensions[recapConfigKey])
	if err != nil {
		return recapConfig{}, err
	}
	return *raw.(*recapConfig), nil
}
