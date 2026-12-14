package resources

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 4z: the rule library a control plane syncs is read at start and wins over
// the embedded snapshot.

func writeRule(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRuleDirReadsBothKindsAndRejectsOnlyTheBadFile(t *testing.T) {
	dir := t.TempDir()
	writeRule(t, filepath.Join(dir, ruleDirFingers, "http", "cms.yaml"), `
- name: 4z-cms-http
  rule:
    - regexps:
        body:
          - 4z-cms-marker
- name: 4z-cms-explicit
  protocol: tcp
  rule:
    - regexps:
        body:
          - 4z-cms-explicit-marker
`)
	writeRule(t, filepath.Join(dir, ruleDirFingers, "socket", "services.yaml"), `
- name: 4z-service-socket
  rule:
    - regexps:
        body:
          - 4z-socket-marker
`)
	writeRule(t, filepath.Join(dir, ruleDirPOCs, "4z-poc.yaml"), `
id: 4z-poc
info:
  name: 4z poc
  severity: info
http:
  - raw:
      - |
        GET /4z HTTP/1.1
        Host: {{Host}}
    matchers:
      - type: word
        words:
          - 4z-marker
`)
	writeRule(t, filepath.Join(dir, ruleDirPOCs, "broken.yaml"), "id: [unterminated\n  http: {")
	writeRule(t, filepath.Join(dir, ruleDirPOCs, "notes.txt"), "not a rule: the extension decides")

	fingers, pocs, report := loadRuleDir(dir)
	if report.Fingers != 3 || report.POCs != 1 {
		t.Fatalf("report = %+v, want 3 fingers and 1 poc", report)
	}
	if len(report.Rejected) != 1 || !strings.Contains(report.Rejected[0], "broken.yaml") {
		t.Fatalf("rejected = %q, want only broken.yaml", report.Rejected)
	}
	byName := map[string]string{}
	for _, finger := range fingers {
		byName[finger.Name] = finger.Protocol
		if len(finger.Tags) != 1 {
			t.Errorf("%s tags = %q, want its category", finger.Name, finger.Tags)
		}
	}
	// The generator's defaults: HTTP unless under a socket directory, and a
	// stated protocol is kept.
	if byName["4z-cms-http"] != "http" || byName["4z-service-socket"] != "tcp" || byName["4z-cms-explicit"] != "tcp" {
		t.Fatalf("protocols = %v", byName)
	}
	if len(pocs) != 1 || pocs[0].Id != "4z-poc" {
		t.Fatalf("pocs = %+v", pocs)
	}
}

func TestLoadRuleDirTreatsAMissingLibraryAsEmpty(t *testing.T) {
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "nope"), t.TempDir()} {
		fingers, pocs, report := loadRuleDir(dir)
		if fingers != nil || pocs != nil || !report.IsZero() {
			t.Fatalf("loadRuleDir(%q) = %v, %v, %+v, want nothing", dir, fingers, pocs, report)
		}
	}
}

func TestInitRuleDirWinsOverTheEmbeddedSnapshot(t *testing.T) {
	embedded, err := Init(context.Background(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = embedded.Neutron.Close() })
	t.Cleanup(func() { _ = embedded.Fingers.Close() })
	embeddedCount := embedded.Neutron.Count()
	var replaced string
	for _, template := range embedded.Neutron.Get() {
		if template.Info.Name != "" && len(template.Info.Tags) > 0 {
			replaced = template.Info.Name
			break
		}
	}
	if replaced == "" {
		t.Fatal("no embedded template with a name to replace")
	}

	// A synced commit changed one embedded POC and added a finger and a POC.
	dir := t.TempDir()
	writeRule(t, filepath.Join(dir, ruleDirPOCs, "changed.yaml"), `
id: 4z-changed
info:
  name: `+replaced+`
  severity: info
  tags: 4z-synced
http:
  - raw:
      - |
        GET /4z HTTP/1.1
        Host: {{Host}}
`)
	writeRule(t, filepath.Join(dir, ruleDirPOCs, "added.yaml"), `
id: 4z-added
info:
  name: 4z added
  severity: info
http:
  - raw:
      - |
        GET /4z HTTP/1.1
        Host: {{Host}}
`)
	writeRule(t, filepath.Join(dir, ruleDirFingers, "http", "cms.yaml"), `
- name: 4z-cms-http
  rule:
    - regexps:
        body:
          - 4z-cms-marker
`)

	set, err := Init(context.Background(), Options{RuleDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Neutron.Close() })
	t.Cleanup(func() { _ = set.Fingers.Close() })
	if set.RuleDir.Fingers != 1 || set.RuleDir.POCs != 2 || len(set.RuleDir.Rejected) != 0 {
		t.Fatalf("rule dir report = %+v", set.RuleDir)
	}
	var sawReplaced, sawAdded bool
	for _, template := range set.Neutron.Get() {
		switch template.Id {
		case "4z-changed":
			sawReplaced = true
		case replaced:
			t.Errorf("the embedded %q survived the synced one", replaced)
		case "4z-added":
			sawAdded = true
		}
	}
	if !sawReplaced || !sawAdded {
		t.Fatalf("synced templates missing: replaced=%v added=%v", sawReplaced, sawAdded)
	}
	// The name is the identity, so a changed rule replaces rather than adds.
	if got := set.Neutron.Count(); got != embeddedCount+1 {
		t.Errorf("templates = %d, want the embedded %d plus one", got, embeddedCount)
	}
	if got := set.Fingers.Count(); got != embedded.Fingers.Count()+1 {
		t.Errorf("fingers = %d, want the embedded %d plus one", got, embedded.Fingers.Count())
	}
}

func TestInitWithoutARuleDirReportsNothing(t *testing.T) {
	set, err := Init(context.Background(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Neutron.Close() })
	t.Cleanup(func() { _ = set.Fingers.Close() })
	if !set.RuleDir.IsZero() {
		t.Fatalf("rule dir report = %+v, want none", set.RuleDir)
	}
}
