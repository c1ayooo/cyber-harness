package assembly

import (
	"testing"

	"github.com/chainreactors/cyber/agent"
	agentsession "github.com/chainreactors/cyber/agent/session"
	auditskillsext "github.com/chainreactors/cyber/exts/4zauditskills"
	guardrailext "github.com/chainreactors/cyber/exts/guardrail"
)

// The audit skill documents ride every ordinary node — capture included:
// they are documents, not engine capability. Removing the assembly line
// returns the node to a skill set without them.
func TestExtensionsInstallAuditSkills(t *testing.T) {
	for _, test := range []struct {
		name        string
		skipEngines bool
	}{
		{name: "full recipe"},
		{name: "capture recipe", skipEngines: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			application := minimalConfig(&agentsession.Config{}).Base
			application.DataDir = t.TempDir()
			application.SkipEngines = test.skipEngines
			values, err := extensions(application, agent.NoLoop(), t.TempDir(), nil, guardrailext.Config{}, Judge{})
			if err != nil {
				t.Fatal(err)
			}
			installed := 0
			for _, value := range values {
				if _, ok := value.(*auditskillsext.Extension); ok {
					installed++
				}
			}
			if installed != 1 {
				t.Fatalf("audit skills extension installed %d times, want 1", installed)
			}
		})
	}
}
