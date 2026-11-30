package assembly

// The switches' assembly contract: the extension is installed even with the
// takeover off (that is what makes the switch flippable while the node runs),
// an off switch takes over nothing, and the guardrail's approval queue — the
// other judge a composition builds — keeps working unchanged beside it.

import (
	"context"
	"path/filepath"
	"testing"

	cfg "github.com/chainreactors/cyber/pkg/config"
)

func jevSwitchConfig(t *testing.T, mode string) config {
	c := minimalConfig(nil)
	c.Option.Extensions = cfg.Values{"jev": {"mode": mode, "api_key": "fixture-key", "directory": filepath.Join(t.TempDir(), "jev")}}
	return c
}

func TestJEVSwitchInstallsWhileTakeoverOff(t *testing.T) {
	p, err := buildCyberScanProfile(jevSwitchConfig(t, "off"))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	if p.jev == nil {
		t.Fatal("the jev extension is not assembled with the takeover off")
	}
	if mode, learning := p.jev.Switch(); mode != "off" || learning != "auto" {
		t.Fatalf("installed switches = (%q, %q), want (off, auto)", mode, learning)
	}
	if err := p.SetJEVSwitch("auto", "frozen"); err != nil {
		t.Fatalf("SetJEVSwitch(auto, frozen): %v", err)
	}
	if mode, learning := p.jev.Switch(); mode != "auto" || learning != "frozen" {
		t.Fatalf("switches after the live switch = (%q, %q), want (auto, frozen)", mode, learning)
	}
	if err := p.SetJEVSwitch("banana", "auto"); err == nil {
		t.Fatal("SetJEVSwitch accepted an unknown mode")
	}
	if err := p.SetJEVSwitch("off", "auto"); err != nil {
		t.Fatalf("SetJEVSwitch(off, auto): %v", err)
	}
}

func TestJEVSwitchRefusedWithoutTheExtension(t *testing.T) {
	p, err := buildCyberScanProfile(minimalConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	if err := p.SetJEVSwitch("auto", "auto"); err == nil {
		t.Fatal("SetJEVSwitch succeeded without an assembled jev extension")
	}
}

func TestJEVExtensionAssembledOffLeavesGuardrailUntouched(t *testing.T) {
	// V5 (4zdesign/34): the takeover-off assembly must not disturb the
	// approval queue the guardrail live switch drives.
	c := jevSwitchConfig(t, "off")
	c.Option.Extensions["guardrail"] = map[string]any{"provider": "none"}
	p, err := buildCyberScanProfile(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	if p.guardrail == nil {
		t.Fatal("the guardrail runtime is missing")
	}
	if p.fence == nil {
		t.Fatal("the fence judge is missing")
	}
	if err := p.SetGuardrailMode("safe"); err != nil {
		t.Fatalf("SetGuardrailMode(safe): %v", err)
	}
	if err := p.SetGuardrailMode("auto"); err != nil {
		t.Fatalf("SetGuardrailMode(auto): %v", err)
	}
	if err := p.SetGuardrailMode("junk"); err == nil {
		t.Fatal("SetGuardrailMode accepted an unknown mode")
	}
}
