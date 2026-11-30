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
