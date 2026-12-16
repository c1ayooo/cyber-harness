package main

import (
	"os/exec"
	"strings"
	"testing"
)

// exts/sakerread is the Saker control plane's read-only ledger CLI. Its tools
// resolve $SAKER_BIN from a per-turn ToolEnv this distribution never has, and
// composed on the 4z tool surface the extra descriptions exceed exts/jev's
// 32 KiB observation budget; see FORK.md merge history (2026-12-16).
func TestProfileDoesNotLinkSakerreadLedgerCLI(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./cmd/cyber-scan")
	cmd.Dir = repositoryRoot(t)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, output)
	}
	for _, dependency := range strings.Fields(string(output)) {
		if dependency == "github.com/chainreactors/cyber/exts/sakerread" {
			t.Fatal("cyber-scan links the sakerread ledger CLI again; its tools cannot resolve outside a Saker turn and exceed the JEV observation budget")
		}
	}
}
