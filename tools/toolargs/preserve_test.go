package toolargs

import "testing"

func TestPreserveFlagValuesKeepsNamedValues(t *testing.T) {
	flags := map[string]bool{"--pwdrule": true, "--userrule": true}
	original := []string{"--pwdrule", "weakpass", "--userrule=rules.rule", "-p", "x"}
	resolved := []string{"--pwdrule", "/work/weakpass", "--userrule=/work/rules.rule", "-p", "x"}
	got := PreserveFlagValues(original, resolved, flags, func(value string) bool { return value == "weakpass" })
	want := []string{"--pwdrule", "weakpass", "--userrule=/work/rules.rule", "-p", "x"}
	if len(got) != len(want) {
		t.Fatalf("PreserveFlagValues = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("PreserveFlagValues = %#v, want %#v", got, want)
		}
	}
}
