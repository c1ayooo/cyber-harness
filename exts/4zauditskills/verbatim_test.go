package auditskills

import (
	"bytes"
	"embed"
	"os"
	"testing"
)

//go:embed skills/*.md
var testContent embed.FS

// The nested audit module owns the originals; the copies this extension serves
// must stay byte-identical to them, so the audit workflow has exactly one
// source and the ordinary node always reads the same text cyber-audit does.
// The comparison covers the whole file: two of the three originals carry only
// a "type: reference" frontmatter, and this extension supplies name and
// description as skill metadata (in code) instead of editing the documents.
func TestSkillFilesMatchTheAuditModuleVerbatim(t *testing.T) {
	for _, name := range []string{"workflow.md", "tools.md", "report.md"} {
		t.Run(name, func(t *testing.T) {
			served, err := testContent.ReadFile("skills/" + name)
			if err != nil {
				t.Fatalf("embedded copy unreadable: %v", err)
			}
			source, err := os.ReadFile("../../cmd/audit/pkg/exts/audit/skills/" + name)
			if err != nil {
				t.Fatalf("audit module original unreadable: %v", err)
			}
			if !bytes.Equal(served, source) {
				offset := 0
				for offset < len(served) && offset < len(source) && served[offset] == source[offset] {
					offset++
				}
				t.Fatalf("served copy diverges from the audit module original at byte %d (served %d bytes, original %d bytes)", offset, len(served), len(source))
			}
		})
	}
}
