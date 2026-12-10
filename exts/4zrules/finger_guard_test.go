package rules

import (
	"context"
	"strings"
	"testing"
)

// A fingerprint without a name or without a rule is not a rule the node can
// address: the parser refuses it and the put verdict says why, instead of
// reporting the file applied and running a nameless entry.
func TestAFingerprintNeedsANameAndARule(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrick(t, dir)
	t.Cleanup(func() { _ = brick.Close(context.Background()) })

	for name, body := range map[string]string{
		"nameless": "- rule:\n    - regexps:\n        body:\n          - marker\n",
		"ruleless": "- name: ruleless-finger\n",
	} {
		verdict, err := brick.Put(context.Background(), kindFingers, "guard-"+name, []byte(body), nil)
		if err != nil {
			t.Fatalf("%s: put: %v", name, err)
		}
		if verdict.State != stateFailed || !strings.Contains(verdict.Reason, "name and a rule") {
			t.Fatalf("%s: verdict = %+v, want a failed verdict naming the name and rule", name, verdict)
		}
	}
}
