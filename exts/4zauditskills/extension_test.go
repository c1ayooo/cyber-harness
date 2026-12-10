package auditskills

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/agent/prompt"
	"github.com/chainreactors/cyber/agent/skills"
	"github.com/chainreactors/cyber/core/extension"
	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/cyber/pkg/harness"
	"github.com/chainreactors/cyber/tools/files"
)

// probe borrows the capabilities the assertions read through; borrowing on a
// scope is the sanctioned read path, so the test never reaches into another
// extension's state.
type probe struct {
	store  *skills.Store
	files  *files.Files
	tools  coretool.Executor
	prompt prompt.Resolver
}

func (p *probe) Load(scope *extension.Scope) error {
	var err error
	if p.store, err = extension.Use[*skills.Store](scope); err != nil {
		return err
	}
	if p.files, err = extension.Use[*files.Files](scope); err != nil {
		return err
	}
	if p.tools, err = extension.Use[coretool.Executor](scope); err != nil {
		return err
	}
	if p.prompt, err = extension.Use[prompt.Resolver](scope); err != nil {
		return err
	}
	return nil
}

// loadSet composes the real base extensions plus the extras, and loads them
// through the real extension machinery.
func loadSet(t *testing.T, extra ...extension.Extension) *probe {
	t.Helper()
	base, err := harness.BaseExtensions(harness.BaseConfig{Directory: t.TempDir()})
	if err != nil {
		t.Fatalf("base extensions: %v", err)
	}
	entries := append(append([]extension.Extension{}, base...), extra...)
	subject := &probe{}
	entries = append(entries, subject)
	set, err := extension.New(entries...)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	t.Cleanup(func() {
		if err := set.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := set.Load(t.Context()); err != nil {
		t.Fatalf("load: %v", err)
	}
	return subject
}

func sourceDocument(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../cmd/audit/pkg/exts/audit/skills/" + file)
	if err != nil {
		t.Fatalf("audit module original unreadable: %v", err)
	}
	return raw
}

// An ordinary node lists the three audit skills and serves their bodies by
// name and by their cyber://skills/audit/ paths, through both the skill store
// (skill invocation, base-skill preload) and the read tool's virtual mount.
func TestAuditSkillsAreDiscoverableAndReadable(t *testing.T) {
	subject := loadSet(t, New())
	for _, document := range documents {
		t.Run(document.name, func(t *testing.T) {
			skill, found := subject.store.ByName(document.name)
			if !found {
				t.Fatalf("skill %q missing from the node's skill list", document.name)
			}
			if skill.Internal {
				t.Fatalf("skill %q is hidden from the discoverable list", document.name)
			}
			if skill.Description == "" {
				t.Fatalf("skill %q has no description", document.name)
			}
			if skill.Location != URI+document.file {
				t.Fatalf("skill %q location = %q, want %q", document.name, skill.Location, URI+document.file)
			}
			source := sourceDocument(t, document.file)
			_, body := skills.ParseFrontmatter(string(source))
			if got := subject.store.ReadBody(document.name); got != strings.TrimSpace(body) {
				t.Fatalf("ReadBody(%q) diverges from the original body (%d vs %d bytes)", document.name, len(got), len(strings.TrimSpace(body)))
			}
			data, err := subject.files.Read(t.Context(), URI+document.file)
			if err != nil {
				t.Fatalf("read tool path %s: %v", URI+document.file, err)
			}
			if !bytes.Equal(data, source) {
				t.Fatalf("read tool serves different bytes than the original for %s", URI+document.file)
			}
		})
	}
	// A miss inside the mounted prefix stays a miss instead of leaking into
	// the workspace read path.
	if _, handled, err := subject.store.ReadVirtual(URI + "absent.md"); handled || err != nil {
		t.Fatalf("ReadVirtual of an absent document: handled=%v err=%v", handled, err)
	}
}

// The read tool serves the documents end to end: the request goes through the
// real tool registry the base composition installed, and the served bytes are
// the original document verbatim, frontmatter included.
func TestReadToolServesAuditDocuments(t *testing.T) {
	subject := loadSet(t, New())
	result, err := subject.tools.ExecuteTool(t.Context(), "read", `{"path":"`+URI+`tools.md"}`)
	if err != nil {
		t.Fatalf("read tool: %v", err)
	}
	source := sourceDocument(t, "tools.md")
	if got := coretool.ResultText(result); got != string(source) {
		t.Fatalf("read tool serves different text than the original for %s (%d vs %d bytes)", URI+"tools.md", len(got), len(source))
	}
}

// The extension contributes no prompt sections: a node's system prompt is
// byte-identical with and without the audit skills, so the scanner's identity
// and commands sections are untouched and no contribution can collide with
// theirs.
func TestAuditSkillsChangeNoPromptSection(t *testing.T) {
	input := prompt.Context{}
	plain := loadSet(t)
	withSkills := loadSet(t, New())
	base := plain.prompt.Build(t.Context(), input)
	audit := withSkills.prompt.Build(t.Context(), input)
	if len(audit.Diagnostics) != 0 {
		t.Fatalf("prompt diagnostics: %+v", audit.Diagnostics)
	}
	if audit.Prompt != base.Prompt {
		t.Fatalf("the audit skills extension changed the system prompt (base %d bytes, with audit skills %d bytes)", len(base.Prompt), len(audit.Prompt))
	}
}
