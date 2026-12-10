package config

// The JEV switch's reload classification: an edit that only flips jev.mode or
// jev.learning is a settings entry (the extension reinstalls them at runtime),
// every other jev key or any unrelated change still rebuilds the profile.

import (
	"testing"

	types "github.com/chainreactors/cyber/core/types"
	"google.golang.org/protobuf/proto"
)

func distribute(t *testing.T, values Values) *types.DistributeConfig {
	t.Helper()
	extensions, err := ValuesToProto(values)
	if err != nil {
		t.Fatal(err)
	}
	return &types.DistributeConfig{Extensions: extensions}
}

func TestJEVSwitchChangeRecognizesSwitchOnlyEdits(t *testing.T) {
	current := distribute(t, Values{"jev": {"mode": "off", "learning": "auto"}})
	for _, tc := range []struct {
		name              string
		next              Values
		mode, learning    string
		only              bool
	}{
		{"mode only", Values{"jev": {"mode": "auto", "learning": "auto"}}, "auto", "auto", true},
		{"learning only", Values{"jev": {"mode": "off", "learning": "frozen"}}, "off", "frozen", true},
		{"both", Values{"jev": {"mode": "auto", "learning": "frozen"}}, "auto", "frozen", true},
		{"omitted learning keeps stored value", Values{"jev": {"mode": "auto"}}, "auto", "auto", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, learning, only := JEVSwitchChange(current, distribute(t, tc.next))
			if !only || mode != tc.mode || learning != tc.learning {
				t.Fatalf("JEVSwitchChange = (%q, %q, %v), want (%q, %q, true)", mode, learning, only, tc.mode, tc.learning)
			}
		})
	}
}

func TestJEVSwitchChangeRejectsEverythingElse(t *testing.T) {
	current := distribute(t, Values{"jev": {"mode": "off", "learning": "auto"}, "guardrail": {"mode": "auto"}})
	for _, tc := range []struct {
		name string
		next Values
	}{
		{"another jev key", Values{"jev": {"mode": "auto", "learning": "auto", "timeout": "5s"}}},
		{"unrelated section", Values{"jev": {"mode": "auto", "learning": "auto"}, "guardrail": {"mode": "safe"}}},
		{"invalid mode", Values{"jev": {"mode": "banana", "learning": "auto"}}},
		{"invalid learning", Values{"jev": {"mode": "auto", "learning": "banana"}}},
		{"dropped section", Values{}},
		{"both switches and another key", Values{"jev": {"mode": "auto", "learning": "frozen", "model": "jev-2"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, only := JEVSwitchChange(current, distribute(t, tc.next)); only {
				t.Fatalf("%s classified as a switch-only edit", tc.name)
			}
		})
	}
	if _, _, only := JEVSwitchChange(nil, current); only {
		t.Fatal("nil current classified")
	}
	if _, _, only := JEVSwitchChange(current, nil); only {
		t.Fatal("nil next classified")
	}
}

func TestJEVSwitchChangeExcludesGuardrailModeEdit(t *testing.T) {
	// A save that flips both the guardrail mode and a jev switch belongs to
	// neither live switch: the guardrail classifier refuses (the fence section
	// would have to ride along) and so must this one.
	current := distribute(t, Values{"jev": {"mode": "off", "learning": "auto"}, "guardrail": {"mode": "auto"}})
	next := distribute(t, Values{"jev": {"mode": "auto", "learning": "auto"}, "guardrail": {"mode": "safe"}})
	if _, _, only := JEVSwitchChange(current, next); only {
		t.Fatal("a mixed edit classified as a jev switch-only edit")
	}
	if _, ok := GuardrailModeChange(current, next); ok {
		t.Fatal("a mixed edit classified as a guardrail mode-only edit")
	}
	if !proto.Equal(current, current) {
		t.Fatal("classification mutated its input")
	}
}
