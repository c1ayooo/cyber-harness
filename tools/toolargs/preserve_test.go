package toolargs

import (
	"reflect"
	"testing"
)

func TestPreserveFlagValuesRestoresNamesAfterResolution(t *testing.T) {
	flags := map[string]bool{"-d": true}
	keep := func(value string) bool { return value == "common" || value == "instance" }
	original := []string{"-u", "http://t", "-d", "common", "-d=instance", "-d", "/tmp/x.txt"}
	resolved := []string{"-u", "http://t", "-d", "/work/common", "-d=/work/instance", "-d", "/tmp/x.txt"}
	want := []string{"-u", "http://t", "-d", "common", "-d=instance", "-d", "/tmp/x.txt"}
	if got := PreserveFlagValues(original, resolved, flags, keep); !reflect.DeepEqual(got, want) {
		t.Fatalf("PreserveFlagValues = %v, want %v", got, want)
	}
}

func TestPreserveFlagValuesLeavesUnknownNamesAndOtherFlags(t *testing.T) {
	flags := map[string]bool{"-d": true}
	keep := func(value string) bool { return value == "common" }
	original := []string{"-d", "missing", "-l", "common"}
	resolved := []string{"-d", "/work/missing", "-l", "/work/common"}
	if got := PreserveFlagValues(original, resolved, flags, keep); !reflect.DeepEqual(got, resolved) {
		t.Fatalf("PreserveFlagValues = %v, want the resolved values", got)
	}
	if got := PreserveFlagValues(original, resolved[:1], flags, keep); !reflect.DeepEqual(got, resolved[:1]) {
		t.Fatalf("a length mismatch must be left alone, got %v", got)
	}
}

// The zombie rule flags use the same helper: a name stays a name in both the
// separate-value and the attached forms, and a file path stays resolved.
func TestPreserveFlagValuesKeepsZombieRuleNames(t *testing.T) {
	flags := map[string]bool{"--pwdrule": true, "--userrule": true}
	original := []string{"--pwdrule", "weakpass", "--userrule=rules.rule", "-p", "x"}
	resolved := []string{"--pwdrule", "/work/weakpass", "--userrule=/work/rules.rule", "-p", "x"}
	got := PreserveFlagValues(original, resolved, flags, func(value string) bool { return value == "weakpass" })
	want := []string{"--pwdrule", "weakpass", "--userrule=/work/rules.rule", "-p", "x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PreserveFlagValues = %v, want %v", got, want)
	}
}

// Edge cases: an empty value, a repeated flag, a value containing "=", and a
// nil predicate (which leaves the resolved arguments alone instead of
// panicking).
func TestPreserveFlagValuesEdges(t *testing.T) {
	flags := map[string]bool{"--pwdrule": true}

	empty := []string{"--pwdrule=", "--pwdrule", ""}
	emptyResolved := []string{"--pwdrule=/work/", "--pwdrule", "/work/"}
	if got := PreserveFlagValues(empty, emptyResolved, flags, func(string) bool { return false }); !reflect.DeepEqual(got, emptyResolved) {
		t.Fatalf("an empty value must stay resolved, got %v", got)
	}

	repeated := []string{"--pwdrule", "a=b", "--pwdrule", "weakpass"}
	repeatedResolved := []string{"--pwdrule", "/work/a=b", "--pwdrule", "/work/weakpass"}
	repeatedWant := []string{"--pwdrule", "a=b", "--pwdrule", "weakpass"}
	keep := func(value string) bool { return value == "a=b" || value == "weakpass" }
	if got := PreserveFlagValues(repeated, repeatedResolved, flags, keep); !reflect.DeepEqual(got, repeatedWant) {
		t.Fatalf("a repeated flag with '=' in the value = %v, want %v", got, repeatedWant)
	}

	if got := PreserveFlagValues(repeated, repeatedResolved, flags, nil); !reflect.DeepEqual(got, repeatedResolved) {
		t.Fatalf("a nil predicate must return the resolved arguments, got %v", got)
	}
}

func TestPreserveFlagValuesBoundaries(t *testing.T) {
	flags := map[string]bool{"-d": true}
	keep := func(value string) bool { return value == "common" || value == "instance" }

	// nil keep is a no-op, not a panic.
	if got := PreserveFlagValues([]string{"-d", "common"}, []string{"-d", "/work/common"}, flags, nil); !reflect.DeepEqual(got, []string{"-d", "/work/common"}) {
		t.Fatalf("nil keep = %v", got)
	}

	// An empty value stays as resolved; the predicate is not called with it.
	empty := func(string) bool { return false }
	if got := PreserveFlagValues([]string{"-d="}, []string{"-d="}, flags, empty); !reflect.DeepEqual(got, []string{"-d="}) {
		t.Fatalf("empty value = %v", got)
	}

	// A repeated flag restores each name.
	if got := PreserveFlagValues(
		[]string{"-d", "common", "-d", "instance"},
		[]string{"-d", "/work/common", "-d", "/work/instance"},
		flags, keep,
	); !reflect.DeepEqual(got, []string{"-d", "common", "-d", "instance"}) {
		t.Fatalf("repeated flag = %v", got)
	}

	// A value containing '=' keeps the whole value.
	if got := PreserveFlagValues([]string{"-d=common=tail"}, []string{"-d=/work/common=tail"}, flags, func(string) bool { return true }); !reflect.DeepEqual(got, []string{"-d=common=tail"}) {
		t.Fatalf("value with '=' = %v", got)
	}

	// A flag-looking next argument is not a value; nothing is restored.
	nextFlag := []string{"-d", "--other"}
	if got := PreserveFlagValues(nextFlag, nextFlag, flags, keep); !reflect.DeepEqual(got, nextFlag) {
		t.Fatalf("next flag = %v", got)
	}

	// A non-dictionary flag is not the helper's business even when its value
	// equals a dictionary name.
	if got := PreserveFlagValues(
		[]string{"-f", "common"},
		[]string{"-f", "/work/common"},
		flags, keep,
	); !reflect.DeepEqual(got, []string{"-f", "/work/common"}) {
		t.Fatalf("non-dictionary flag = %v", got)
	}
}
