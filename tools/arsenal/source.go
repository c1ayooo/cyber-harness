package arsenal

import (
	"encoding/json"
	"os"
	"path/filepath"

	crtm "github.com/chainreactors/crtm/pkg"
)

// bundleManaged returns the tools whose current binary is still owned by an
// embedded bundle: crtm sets ManagedBy only while it considers the installation
// its own, and clears it when the operator updates or edits the binary. A
// missing or unreadable manifest yields an empty set — the listing never
// guesses a source.
//
// The manager's public API exposes version and presence, not provenance, so
// this reads the install manifest crtm writes. The engine's NewManager pins
// ConfigPath to <directory>/cyber.yaml, which puts that manifest at
// <directory>/manifest.json — the parent of BinPath. A direct crtm.NewManager
// caller with a custom ConfigPath is outside this command's contract.
func bundleManaged(mgr *crtm.Manager) map[string]bool {
	out := map[string]bool{}
	if mgr == nil {
		return out
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(mgr.BinPath()), "manifest.json"))
	if err != nil {
		return out
	}
	// Decode into crtm's exported entry type: a schema change breaks this
	// package's build instead of silently turning every tool into "*".
	var entries map[string]crtm.ManifestEntry
	if json.Unmarshal(data, &entries) != nil {
		return out
	}
	for name, entry := range entries {
		if entry.ManagedBy != "" {
			out[name] = true
		}
	}
	return out
}

// installMarker is the status-column marker for an installed tool: "#" when the
// binary came from the embedded bundle, "*" otherwise. Both count as installed.
func installMarker(embedded bool) string {
	if embedded {
		return "#"
	}
	return "*"
}
