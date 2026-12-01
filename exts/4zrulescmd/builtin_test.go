package rulescmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rulesext "github.com/chainreactors/cyber/exts/4zrules"
	"gopkg.in/yaml.v3"
)

// The node writes builtin-fingers-http.json and builtin-pocs.yaml at load;
// `rules get <kind> <name> --builtin` reads the same built-ins back as YAML
// text. The name is taken from the node's own manifest, not from the resource
// set, so the test covers the manifest the console reads.
func TestGetBuiltinFingerAndPOC(t *testing.T) {
	rulesDir := t.TempDir()
	_, commands, _ := commandEnv(t, rulesDir)
	work := t.TempDir()

	fingersJSON, err := os.ReadFile(filepath.Join(rulesDir, rulesext.NodeDir, "builtin-fingers-http.json"))
	if err != nil {
		t.Fatalf("read the node's fingerprint manifest: %v", err)
	}
	var fingers []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(fingersJSON, &fingers); err != nil || len(fingers) == 0 {
		t.Fatalf("built-in fingerprints: %v (%d)", err, len(fingers))
	}
	name := fingers[0].Name
	// A built-in fingerprint name is an identity, not a path: it may contain
	// spaces. Prefer such a name so the e2e pins the widened charset too.
	for _, finger := range fingers {
		if strings.Contains(finger.Name, " ") {
			name = finger.Name
			break
		}
	}
	out, err := runRules(t, commands, work, "get", "fingers", name, "--builtin")
	if err != nil {
		t.Fatalf("get fingers %s --builtin: %v", name, err)
	}
	var fingerDocs []map[string]any
	if err := yaml.Unmarshal([]byte(out), &fingerDocs); err != nil {
		t.Fatalf("finger YAML does not round-trip: %v\n%s", err, out)
	}
	if len(fingerDocs) != 1 || fingerDocs[0]["name"] != name {
		t.Fatalf("finger output = %v; want one %q", fingerDocs, name)
	}

	pocsYAML, err := os.ReadFile(filepath.Join(rulesDir, rulesext.NodeDir, "builtin-pocs.yaml"))
	if err != nil {
		t.Fatalf("read the node's POC manifest: %v", err)
	}
	var pocs []struct {
		ID string `yaml:"id"`
	}
	if err := yaml.Unmarshal(pocsYAML, &pocs); err != nil || len(pocs) == 0 {
		t.Fatalf("built-in POCs: %v (%d)", err, len(pocs))
	}
	id := pocs[0].ID
	out, err = runRules(t, commands, work, "get", "pocs", id, "--builtin")
	if err != nil {
		t.Fatalf("get pocs %s --builtin: %v", id, err)
	}
	var poc map[string]any
	if err := yaml.Unmarshal([]byte(out), &poc); err != nil {
		t.Fatalf("POC YAML does not round-trip: %v\n%s", err, out)
	}
	if poc["id"] != id {
		t.Fatalf("POC output id = %v; want %q", poc["id"], id)
	}

	// port is per-call and never enters the library, so it stays unsupported
	// after 20a; spray-rules would become a supported kind and false-red this
	// assertion.
	if _, err := runRules(t, commands, work, "get", "port", "anything", "--builtin"); err == nil {
		t.Fatal("get on a kind the node does not apply returned nil error")
	} else if !strings.Contains(err.Error(), "not applied") && !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("unexpected error for an unsupported kind: %v", err)
	}
}

// A built-in fingerprint name can contain a slash too; it is still an
// identity, not a path, and get --builtin must read it.
func TestGetBuiltinFingerWithSlash(t *testing.T) {
	rulesDir := t.TempDir()
	_, commands, _ := commandEnv(t, rulesDir)
	fingersJSON, err := os.ReadFile(filepath.Join(rulesDir, rulesext.NodeDir, "builtin-fingers-http.json"))
	if err != nil {
		t.Fatalf("read the node's fingerprint manifest: %v", err)
	}
	var fingers []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(fingersJSON, &fingers); err != nil {
		t.Fatalf("built-in fingerprints: %v", err)
	}
	name := ""
	for _, finger := range fingers {
		if strings.Contains(finger.Name, "/") {
			name = finger.Name
			break
		}
	}
	if name == "" {
		t.Skip("this resource has no built-in fingerprint name with a slash")
	}
	out, err := runRules(t, commands, t.TempDir(), "get", "fingers", name, "--builtin")
	if err != nil {
		t.Fatalf("get fingers %q --builtin: %v", name, err)
	}
	var docs []map[string]any
	if err := yaml.Unmarshal([]byte(out), &docs); err != nil {
		t.Fatalf("finger YAML does not round-trip: %v\n%s", err, out)
	}
	if len(docs) != 1 || docs[0]["name"] != name {
		t.Fatalf("finger output = %v; want one %q", docs, name)
	}
}

// A kind the node has no built-in text for is an error; the console's
// ErrBuiltinContent is the shell side, the engine's unsupported kind is here.
func TestGetBuiltinWithoutTextKind(t *testing.T) {
	rulesDir := t.TempDir()
	_, commands, _ := commandEnv(t, rulesDir)
	if _, err := runRules(t, commands, t.TempDir(), "get", "zombie-rules", "weakpass", "--builtin"); err == nil {
		t.Fatal("get on an unsupported kind returned nil error")
	}
}

// An inert node has no engine counts; `kinds` must not print "builtin 0" as
// if the node had reported zero, it says unavailable.
func TestKindsOnAnInertNodeOmitsBuiltinCounts(t *testing.T) {
	_, commands, _ := commandEnv(t, "")
	out, err := runRules(t, commands, t.TempDir(), "kinds")
	if err != nil {
		t.Fatalf("kinds: %v", err)
	}
	if strings.Contains(out, "builtin 0") {
		t.Fatalf("kinds printed a made-up zero:\n%s", out)
	}
	if !strings.Contains(out, "unavailable:") {
		t.Fatalf("kinds did not say unavailable:\n%s", out)
	}
}
