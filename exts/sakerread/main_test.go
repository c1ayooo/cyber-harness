package sakerread

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// The test binary doubles as a fake Saker CLI. Tests set SAKER_BIN to
// os.Executable() and choose a helper mode through the per-turn ToolEnv, so the
// real process boundary (argv, env, cwd, exit status, cancellation) is exercised
// without depending on a built Saker binary or a shell (Windows has no bash).
const (
	helperProcessEnv = "SAKERREAD_TEST_HELPER"
	helperModeEnv    = "SAKERREAD_TEST_MODE"
)

func TestMain(m *testing.M) {
	if os.Getenv(helperProcessEnv) == "1" {
		os.Exit(runHelperProcess())
	}
	os.Exit(m.Run())
}

func runHelperProcess() int {
	switch mode := os.Getenv(helperModeEnv); mode {
	case "capture":
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper: cwd: %v\n", err)
			return 70
		}
		payload := map[string]any{
			"args":         os.Args[1:],
			"cwd":          cwd,
			"ambient":      os.Getenv("SAKERREAD_TEST_AMBIENT"),
			"battle":       os.Getenv("SAKER_BATTLE"),
			"self":         os.Getenv("SAKER_SELF"),
			"auth_present": os.Getenv("SAKER_AUTH") != "",
			"auth_sha256":  sha256Hex(os.Getenv("SAKER_AUTH")),
		}
		if err := json.NewEncoder(os.Stdout).Encode(payload); err != nil {
			fmt.Fprintf(os.Stderr, "helper: encode: %v\n", err)
			return 71
		}
		return 0
	case "fail":
		fmt.Fprintln(os.Stderr, "error=invalid_args --limit 必须是非负整数")
		fmt.Fprint(os.Stdout, "type=counts\tscope=facts\ttotal=1\n")
		return 2
	case "silent-fail":
		return 3
	case "sleep":
		time.Sleep(10 * time.Second)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "helper: unknown mode %q\n", mode)
		return 64
	}
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
