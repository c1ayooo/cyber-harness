package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	zombiepkg "github.com/chainreactors/zombie/pkg"
)

// 4zrcin ticket 37-09. The rule DSL, the mask keywords and the per-service
// default credentials are three instance layers over the maps zombie rebuilds
// from the resource bytes on every call. These tests drive the pseudo-command
// path (zombiecore.RunWithArgs) with a fake FTP target and pin that a hot
// change reaches the next call — including an override of a built-in, which a
// rebuild would otherwise take back.

// passwords returns the argument of every PASS command the server received.
func (f *fakeFTP) passwords() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, payload := range f.data {
		for _, line := range strings.Split(payload, "\n") {
			fields := strings.Fields(strings.TrimSpace(line))
			if len(fields) >= 2 && strings.EqualFold(fields[0], "PASS") {
				out = append(out, fields[1])
			}
		}
	}
	return out
}

func containsValue(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// ftpArgs is one brute run against the fake FTP target.
func ftpArgs(fake *fakeFTP, extra ...string) []string {
	args := []string{"-i", "127.0.0.1:" + fake.port, "-s", "ftp", "--no-honeypot", "--timeout", "2", "--concurrency", "1", "-q"}
	return append(args, extra...)
}

// An instance rule is what the next `zombie --pwdrule <name>` call uses, a
// rewrite changes it for the call after, and removing it takes it out of the
// layer.
func TestHotRuleIsUsedByTheNextZombieCall(t *testing.T) {
	fake := newFakeFTP(t, "zombie-brick-rule")
	zombiepkg.AddInstanceRule("brick-pwd-rule", "u")
	t.Cleanup(func() { zombiepkg.RemoveInstanceRule("brick-pwd-rule") })

	runZombie(t, ftpArgs(fake, "-u", "zombie", "-p", "bricksecret", "--pwdrule", "brick-pwd-rule")...)
	if !containsValue(fake.passwords(), "BRICKSECRET") {
		t.Fatalf("the call did not apply the added rule; passwords: %v", fake.passwords())
	}

	// Second change: rewrite the rule to the identity and it stops uppercasing.
	zombiepkg.AddInstanceRule("brick-pwd-rule", ":")
	fake.reset()
	runZombie(t, ftpArgs(fake, "-u", "zombie", "-p", "bricksecret", "--pwdrule", "brick-pwd-rule")...)
	if containsValue(fake.passwords(), "BRICKSECRET") {
		t.Fatalf("the call still applied the old rule; passwords: %v", fake.passwords())
	}
	if !containsValue(fake.passwords(), "bricksecret") {
		t.Fatalf("the call did not apply the rewritten rule; passwords: %v", fake.passwords())
	}

	zombiepkg.RemoveInstanceRule("brick-pwd-rule")
	if _, ok := zombiepkg.InstanceRules()["brick-pwd-rule"]; ok {
		t.Fatal("the removed rule is still in the instance layer")
	}
}

// An instance rule that overrides a built-in wins on the next call: without the
// layer, the rebuild from the bytes would put the built-in text back.
func TestHotRuleOverrideWinsOverTheBuiltin(t *testing.T) {
	fake := newFakeFTP(t, "zombie-brick-rule-override")
	zombiepkg.AddInstanceRule("weakpass", ":")
	t.Cleanup(func() { zombiepkg.RemoveInstanceRule("weakpass") })

	runZombie(t, ftpArgs(fake, "-u", "zombie", "-p", "bricksecret", "--pwdrule", "weakpass")...)
	if containsValue(fake.passwords(), "BRICKSECRET") {
		t.Fatalf("the built-in weakpass rule still ran; passwords: %v", fake.passwords())
	}
	if !containsValue(fake.passwords(), "bricksecret") {
		t.Fatalf("the override did not run; passwords: %v", fake.passwords())
	}
}

// A keyword added to the layer is expandable from the next mask; a rewrite and
// a removal each take effect on the call after.
func TestHotKeywordIsUsedByTheNextZombieMask(t *testing.T) {
	fake := newFakeFTP(t, "zombie-brick-keyword")
	dict := filepath.Join(t.TempDir(), "dict.txt")
	if err := os.WriteFile(dict, []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	zombiepkg.AddInstanceKeyword("common_pwd", []string{"kwall"})
	t.Cleanup(func() { zombiepkg.RemoveInstanceKeyword("common_pwd") })

	runZombie(t, ftpArgs(fake, "-d", dict, "-u", "zombie", "-p", "pw{?l|@common_pwd#1}")...)
	if !containsValue(fake.passwords(), "pwkwall") {
		t.Fatalf("the mask did not expand the added keyword; passwords: %v", fake.passwords())
	}

	// Second change: rewrite the keyword list.
	zombiepkg.AddInstanceKeyword("common_pwd", []string{"kwtwo"})
	fake.reset()
	runZombie(t, ftpArgs(fake, "-d", dict, "-u", "zombie", "-p", "pw{?l|@common_pwd#1}")...)
	if !containsValue(fake.passwords(), "pwkwtwo") || containsValue(fake.passwords(), "pwkwall") {
		t.Fatalf("the rewritten keyword did not take effect; passwords: %v", fake.passwords())
	}

	// Removal: the built-in list is back.
	zombiepkg.RemoveInstanceKeyword("common_pwd")
	fake.reset()
	runZombie(t, ftpArgs(fake, "-d", dict, "-u", "zombie", "-p", "pw{?l|@common_pwd#1}")...)
	if containsValue(fake.passwords(), "pwkwall") || containsValue(fake.passwords(), "pwkwtwo") {
		t.Fatalf("the removed keyword is still expanded; passwords: %v", fake.passwords())
	}
	if len(fake.passwords()) == 0 {
		t.Fatal("the call generated no passwords from the built-in keyword")
	}
}

// A per-service default credential added to the layer is what a call without
// -p uses; a rewrite and a removal each take effect on the call after.
func TestHotDefaultCredentialIsUsedByTheNextZombieCall(t *testing.T) {
	fake := newFakeFTP(t, "zombie-brick-default")
	zombiepkg.AddInstanceKeyword("ftp_pwd", []string{"brickdefault"})
	t.Cleanup(func() { zombiepkg.RemoveInstanceKeyword("ftp_pwd") })

	runZombie(t, ftpArgs(fake, "-u", "zombie")...)
	if !containsValue(fake.passwords(), "brickdefault") {
		t.Fatalf("the call did not use the added default password; passwords: %v", fake.passwords())
	}

	// Second change: rewrite the default list.
	zombiepkg.AddInstanceKeyword("ftp_pwd", []string{"brickdefaulttwo"})
	fake.reset()
	runZombie(t, ftpArgs(fake, "-u", "zombie")...)
	if !containsValue(fake.passwords(), "brickdefaulttwo") || containsValue(fake.passwords(), "brickdefault") {
		t.Fatalf("the rewritten default did not take effect; passwords: %v", fake.passwords())
	}

	// Removal: the built-in ftp_pwd list is back.
	zombiepkg.RemoveInstanceKeyword("ftp_pwd")
	fake.reset()
	runZombie(t, ftpArgs(fake, "-u", "zombie")...)
	if containsValue(fake.passwords(), "brickdefault") || containsValue(fake.passwords(), "brickdefaulttwo") {
		t.Fatalf("the removed default is still used; passwords: %v", fake.passwords())
	}
	if len(fake.passwords()) == 0 {
		t.Fatal("the call used no built-in default password")
	}
}

// Per-call flags do not write the shared layers: after a call that used
// --pwdrule, --weakpass, -d/-p and -u, the maps and the instance layers are
// what they were before.
func TestPerCallFlagsLeaveNoResidue(t *testing.T) {
	fake := newFakeFTP(t, "zombie-brick-residue")
	dict := filepath.Join(t.TempDir(), "dict.txt")
	if err := os.WriteFile(dict, []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	zombiepkg.AddInstanceRule("brick-residue-rule", "u")
	t.Cleanup(func() { zombiepkg.RemoveInstanceRule("brick-residue-rule") })
	rulesBefore := len(zombiepkg.Rules)
	keywordsBefore := len(zombiepkg.Keywords)
	layerRulesBefore := len(zombiepkg.InstanceRules())
	layerKeywordsBefore := len(zombiepkg.InstanceKeywords())

	runZombie(t, ftpArgs(fake, "-d", dict, "-u", "zombie", "-p", "pw{?l|@common_pwd#1}", "--pwdrule", "brick-residue-rule", "--userrule", "brick-residue-rule", "--weakpass")...)

	if got := len(zombiepkg.Rules); got != rulesBefore {
		t.Fatalf("Rules gained %d entries from a per-call flag", got-rulesBefore)
	}
	if got := len(zombiepkg.Keywords); got != keywordsBefore {
		t.Fatalf("Keywords gained %d entries from a per-call flag", got-keywordsBefore)
	}
	if got := len(zombiepkg.InstanceRules()); got != layerRulesBefore {
		t.Fatalf("the rule layer gained %d entries from a per-call flag", got-layerRulesBefore)
	}
	if got := len(zombiepkg.InstanceKeywords()); got != layerKeywordsBefore {
		t.Fatalf("the keyword layer gained %d entries from a per-call flag", got-layerKeywordsBefore)
	}
}
