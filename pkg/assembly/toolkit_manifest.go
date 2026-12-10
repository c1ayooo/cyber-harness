// Toolkit manifest validation for the embedded node bundle.
//
// The shell's deploy/toolkits manifests use crtm's bundle-spec shape without a
// catalog: the engine's tools/arsenal/arsenal.yaml is authoritative for tool
// names, versions and platform coverage. This file resolves a manifest against
// that catalog and checks the target before the engine's embed step downloads
// anything.

package assembly

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	crtm "github.com/chainreactors/crtm/pkg"
	"github.com/chainreactors/crtm/pkg/registry"
	"gopkg.in/yaml.v3"
)

// ToolkitTool is one selected tool and the version the bundle will carry. The
// JSON shape is the plan file the shell writes.
type ToolkitTool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ToolkitPlan is a validated selection for one target platform.
type ToolkitPlan struct {
	ID     string
	Target string
	Tools  []ToolkitTool

	catalog string
	spec    crtm.BundleSpec
}

// LoadToolkitManifest reads an operator manifest (the engine bundle-spec shape
// without catalog), resolves it against catalogPath, and verifies every
// selected tool has an artifact for target. Unknown tools, an empty selection
// and tools the catalog does not publish for the target are all errors that
// name the offending entries.
func LoadToolkitManifest(manifestPath, catalogPath string, target crtm.Target) (*ToolkitPlan, error) {
	if strings.TrimSpace(target.GOOS) == "" || strings.TrimSpace(target.GOARCH) == "" {
		return nil, fmt.Errorf("empty target platform")
	}
	absManifest, err := filepath.Abs(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("resolve manifest path: %w", err)
	}
	absCatalog, err := filepath.Abs(catalogPath)
	if err != nil {
		return nil, fmt.Errorf("resolve catalog path: %w", err)
	}
	data, err := os.ReadFile(absManifest)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", manifestPath, err)
	}
	var spec crtm.BundleSpec
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", manifestPath, err)
	}
	if spec.Catalog != "" {
		return nil, fmt.Errorf("manifest %s must not set catalog: tool definitions come from the engine's tools/arsenal/arsenal.yaml", manifestPath)
	}
	spec.Catalog = absCatalog

	// Let crtm resolve the selection: it owns the catalog shape, version
	// defaults and platform keys. The temporary file exists only because its
	// loader takes a path; the caller's manifest is never modified.
	tmp, err := os.CreateTemp("", "4z-toolkit-*.yaml")
	if err != nil {
		return nil, fmt.Errorf("create temporary manifest: %w", err)
	}
	defer os.Remove(tmp.Name())
	encoder := yaml.NewEncoder(tmp)
	encoder.SetIndent(2)
	if err := encoder.Encode(spec); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("write temporary manifest: %w", err)
	}
	if err := encoder.Close(); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("close temporary manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("close temporary manifest: %w", err)
	}
	resolved, err := crtm.LoadBundleSpec(tmp.Name())
	if err != nil {
		return nil, fmt.Errorf("manifest %s: %w", manifestPath, err)
	}

	selection := resolved.ToolsFor(target)
	if len(selection) == 0 {
		return nil, fmt.Errorf("manifest %s selects no tools for %s", manifestPath, target)
	}
	byName := make(map[string]registry.ToolEntry, len(resolved.Definitions))
	for _, entry := range resolved.Definitions {
		byName[entry.Name] = entry
	}
	var unavailable []string
	tools := make([]ToolkitTool, 0, len(selection))
	for name, version := range selection {
		entry, ok := byName[name]
		if !ok {
			unavailable = append(unavailable, name+" (no catalog definition)")
			continue
		}
		if _, _, err := entry.AssetFor(version, target.GOOS, target.GOARCH); err != nil {
			unavailable = append(unavailable, name)
			continue
		}
		tools = append(tools, ToolkitTool{Name: name, Version: version})
	}
	if len(unavailable) > 0 {
		sort.Strings(unavailable)
		return nil, fmt.Errorf("manifest %s has no artifact for %s: %s; put platform-only tools under platforms.%s",
			manifestPath, target, strings.Join(unavailable, ", "), target)
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return &ToolkitPlan{ID: resolved.ID, Target: target.String(), Tools: tools, catalog: absCatalog, spec: resolved}, nil
}

// WriteSpec writes the resolved crtm bundle spec (absolute catalog path,
// explicit versions) for the engine's embed step.
func (p *ToolkitPlan) WriteSpec(path string) error {
	spec := p.spec
	spec.Catalog = p.catalog
	spec.Definitions = nil
	data, err := yaml.Marshal(spec)
	if err != nil {
		return fmt.Errorf("encode bundle spec: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create bundle spec directory: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write bundle spec: %w", err)
	}
	return nil
}
