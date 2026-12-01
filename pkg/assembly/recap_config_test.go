package assembly

import (
	"testing"

	"github.com/chainreactors/cyber/agent/provider"
	"github.com/chainreactors/cyber/core/telemetry"
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// The recap worker is the official profile's behaviour: an absent `recap`
// section must leave it enabled (FORK.md patch 16 turns the old removal into a
// switch, not the other way round).
func TestRecapSectionDefaultsToEnabled(t *testing.T) {
	resolved, err := defaultSections().ResolveValues(nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	recap, err := readRecap(&cfg.Option{Resolved: resolved})
	if err != nil {
		t.Fatal(err)
	}
	if !recap.Enabled {
		t.Fatal("an absent recap section disabled the official worker")
	}
}

// The switch exists so an embedder can go back to a recap-free profile without
// patching the engine.
func TestRecapSectionCanDisableTheWorker(t *testing.T) {
	resolved, err := defaultSections().ResolveValues(cfg.Values{recapConfigKey: {"enabled": false}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	recap, err := readRecap(&cfg.Option{Resolved: resolved})
	if err != nil {
		t.Fatal(err)
	}
	if recap.Enabled {
		t.Fatal("recap.enabled=false did not disable the worker")
	}
}

func TestRecapSectionRejectsANonBooleanSwitch(t *testing.T) {
	if _, err := defaultSections().ResolveValues(cfg.Values{recapConfigKey: {"enabled": "maybe"}}, nil, nil); err == nil {
		t.Fatal("recap.enabled=maybe was accepted")
	}
}

// configFromOption is the only production path into the profile; the section
// value has to survive that glue, not just the decoder test above.
func TestConfigurationCarriesTheRecapSwitch(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		resolved, err := defaultSections().ResolveValues(cfg.Values{recapConfigKey: {"enabled": enabled}}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		config, err := configFromOption(&cfg.Option{Resolved: resolved}, provider.StartupDisabled, nil, telemetry.NopLogger())
		if err != nil {
			t.Fatal(err)
		}
		if config.Base.Recap != enabled {
			t.Fatalf("recap=%t was lost in the configuration glue (got %t)", enabled, config.Base.Recap)
		}
	}
}
