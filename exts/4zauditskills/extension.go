// Package auditskills mounts the audit skill documents as ordinary-node
// built-in skills: discoverable in the skill list, readable by name through
// the skill store, and readable under their cyber://skills/audit/ paths
// through the read tool. The documents are byte-identical copies of the
// nested audit module's originals — pinned by verbatim_test.go — and this
// package owns only their skill metadata: the originals carry no description
// frontmatter, so it is supplied here instead of editing the documents. The
// extension contributes no prompt sections; a node's identity and command
// sections stay whoever's they already are.
package auditskills

import (
	"context"
	"embed"
	"io/fs"
	"strings"

	"github.com/chainreactors/cyber/agent/skills"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/tools/files"
)

//go:embed skills/*.md
var content embed.FS

// URI is the virtual prefix the documents are served under. The originals
// cross-reference each other with these absolute paths, so the prefix is not
// free to choose.
const URI = "cyber://skills/audit/"

type Extension struct {
	files *files.Files
}

func New() *Extension { return &Extension{} }

// documents pairs each served file with the skill metadata the store needs.
// The names are the stable contract other tools reference the skills by.
var documents = []struct {
	file        string
	name        string
	description string
}{
	{
		file:        "workflow.md",
		name:        "audit-workflow",
		description: "Use for authorized source and binary code audits: the six-stage audit workflow — establish scope, form hypotheses from concrete paths, trace with rg and ast-grep, corroborate with dependency scanning, refute candidates, and close with honest coverage.",
	},
	{
		file:        "tools.md",
		name:        "audit-tools",
		description: "Reference for audit tool usage: file access tools, rg and ast-grep search recipes, osv-scanner exit codes, proton queries, and optional binary-analysis tooling.",
	},
	{
		file:        "report.md",
		name:        "audit-report",
		description: "Reference for the audit report contract: run and evidence layout, coverage.json per-tool checks, findings.json fields, status and verification enums, and the investigation log.",
	},
}

func (e *Extension) Load(scope *extension.Scope) error {
	fileSystem, err := extension.Use[*files.Files](scope)
	if err != nil {
		return err
	}
	tree, err := fs.Sub(content, "skills")
	if err != nil {
		return err
	}
	if err := fileSystem.Mount(URI, tree); err != nil {
		return err
	}
	e.files = fileSystem
	bundle := skills.Bundle{ReadVirtual: readVirtual}
	for _, document := range documents {
		bundle.Skills = append(bundle.Skills, skills.Skill{
			Name:        document.name,
			Description: document.description,
			Source:      skills.SourceBundle,
			Location:    URI + document.file,
			BaseDir:     strings.TrimSuffix(URI, "/"),
		})
	}
	return extension.Add(scope, bundle)
}

// readVirtual serves the embedded documents; anything outside the prefix or
// absent from the flat tree stays unhandled so later bundles can claim it.
func readVirtual(location string) (string, bool, error) {
	if !strings.HasPrefix(location, URI) {
		return "", false, nil
	}
	data, err := content.ReadFile("skills/" + strings.TrimPrefix(location, URI))
	if err != nil {
		return "", false, nil
	}
	return string(data), true, nil
}

func (e *Extension) Close(ctx context.Context) error {
	if e.files == nil {
		return nil
	}
	err := e.files.Unmount(ctx, URI)
	if err == nil {
		e.files = nil
	}
	return err
}

var _ extension.Extension = (*Extension)(nil)
