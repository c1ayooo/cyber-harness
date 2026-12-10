package scanner

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent/prompt"
	"github.com/chainreactors/cyber/tools/scan"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite the scanner prompt golden files from the current render (intentional changes only)")

// goldenPromptContext is the fixed render input shared with the golden files
// captured before the cyber prompt content moved into this extension.
func goldenPromptContext(target prompt.Target) prompt.Context {
	return prompt.Context{
		Target: target,
		Agent: prompt.AgentContext{
			Name: "cyber", Model: "test-model", NodeName: "node-1",
			CommandName: "gogo",
			OS:          "linux", Arch: "amd64", Hostname: "test-host",
			Now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Windows: false,
			Tools:        []prompt.Tool{{Name: "bash", Description: "Run commands"}, {Name: "read", Description: "Read files"}},
			CommandDocs:  "gogo - port scanner\n  -i target",
			Skills:       []prompt.Skill{{Name: "cyber", Description: "Security workflows", Location: "cyber://skills/cyber/SKILL.md"}},
			LoadedSkills: []prompt.LoadedSkill{{Name: "scan/verify", Body: "Verify findings."}},
		},
	}
}

// TestCyberPromptMatchesGolden pins the scanner-owned prompt sections to the
// output the shared prompt extension produced before the content moved here.
// Regenerate the golden files only when the change is intentional.
func TestCyberPromptMatchesGolden(t *testing.T) {
	resolver := installScanner(t, t.TempDir(), Config{}).prompts
	for _, tc := range []struct {
		name   string
		target prompt.Target
	}{
		{"prompt_main_system", prompt.MainSystem},
		{"prompt_scanner_system", scan.ScannerSystemTarget},
	} {
		result := resolver.Build(t.Context(), goldenPromptContext(tc.target))
		if len(result.Diagnostics) != 0 {
			t.Fatalf("%s diagnostics = %#v", tc.name, result.Diagnostics)
		}
		if *updateGolden {
			if err := os.WriteFile(filepath.Join("testdata", tc.name+".golden"), []byte(result.Prompt), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		golden, err := os.ReadFile(filepath.Join("testdata", tc.name+".golden"))
		if err != nil {
			t.Fatal(err)
		}
		if result.Prompt != string(golden) {
			t.Errorf("%s drifted from golden %s.golden;\n--- got ---\n%s\n--- want ---\n%s", tc.name, tc.name, result.Prompt, string(golden))
		}
	}
}

// TestCyberPromptRealignment pins the realigned identity and authorization
// sections (4zdesign/26 D1–D4): fork sessions must not carry the upstream
// benchmark framing or its blanket pre-authorization claim, and the
// authorization paragraph must point at operator-declared boundaries instead.
func TestCyberPromptRealignment(t *testing.T) {
	resolver := installScanner(t, t.TempDir(), Config{}).prompts
	for _, tc := range []struct {
		name   string
		target prompt.Target
		must   []string
		forbid []string
	}{
		{
			name:   "main_system",
			target: prompt.MainSystem,
			must: []string{
				"harness for authorized security-testing work",
				"Authorization comes only from the boundaries declared by the operator",
				"Do not re-ask for permission for actions the declared boundaries already cover",
				"Let the assigned objective and supplied material determine the analysis path",
			},
			forbid: []string{"benchmark", "pre-authorized", "model companies"},
		},
		{
			name:   "scanner_system",
			target: scan.ScannerSystemTarget,
			must:   []string{"analysis agent inside Cyber, a security-testing harness"},
			forbid: []string{"benchmark", "pre-authorized", "model companies"},
		},
	} {
		result := resolver.Build(t.Context(), goldenPromptContext(tc.target))
		for _, phrase := range tc.must {
			if !strings.Contains(result.Prompt, phrase) {
				t.Errorf("%s: rendered prompt missing %q", tc.name, phrase)
			}
		}
		for _, phrase := range tc.forbid {
			if strings.Contains(result.Prompt, phrase) {
				t.Errorf("%s: rendered prompt still carries upstream framing %q", tc.name, phrase)
			}
		}
	}
}

// TestCyberSkillDropsTriageLines pins 4zdesign/26 D5: the cyber skill must not
// pre-decide which findings the operator sees — suppression calls belong to the
// executor's declaration and the shell's review, not to an upstream skill text.
func TestCyberSkillDropsTriageLines(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("skills", "cyber", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{
		"Non-findings without impact chain:",
		"Suppress standalone P3/low/informational",
	} {
		if strings.Contains(string(body), phrase) {
			t.Errorf("cyber SKILL.md still pre-decides findings: %q", phrase)
		}
	}
}
