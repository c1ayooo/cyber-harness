package engine

import (
	"testing"

	spraypkg "github.com/chainreactors/spray/pkg"
	"github.com/chainreactors/words/mask"
	zombiepkg "github.com/chainreactors/zombie/pkg"
)

// The engine runs the spray and zombie libraries in one process; both write
// the words mask's process-global SpecialWords map. The integrated set must
// keep spray's built-in spray_common keys and zombie's built-in keyword keys
// at the same time, and an instance keyword written by either library must not
// wipe the other's.
func TestLibrariesShareMaskKeywordsWithoutWiping(t *testing.T) {
	_ = hotSet(t)

	if _, ok := mask.SpecialWords["bak_ext"]; !ok {
		t.Fatalf("spray built-in keyword \"bak_ext\" is missing after the engine set started; the zombie load replaced mask.SpecialWords")
	}
	if _, ok := mask.SpecialWords["common_pwd"]; !ok {
		t.Fatalf("zombie built-in keyword \"common_pwd\" is missing after the engine set started")
	}

	t.Cleanup(func() {
		spraypkg.RemoveInstanceCommon("hot-spray-kw")
		zombiepkg.RemoveInstanceKeyword("hot_zombie_kw")
	})

	spraypkg.AddInstanceCommon("hot-spray-kw", []string{"spray-one"})
	zombiepkg.AddInstanceKeyword("hot_zombie_kw", []string{"zombie-one"})
	if _, ok := mask.SpecialWords["hot-spray-kw"]; !ok {
		t.Fatal("the spray instance keyword disappeared after the zombie instance keyword was added")
	}
	if _, ok := mask.SpecialWords["hot_zombie_kw"]; !ok {
		t.Fatal("the zombie instance keyword is missing")
	}
}

// A --poc call turns on the neutron globals and EnableAllFingerEngine for its
// own scan. The pseudo-command's per-call snapshot must put the pre-call
// values back, so a later call without --poc does not inherit them.
func TestSprayPocDoesNotLeakGlobalFlags(t *testing.T) {
	set := hotSet(t)
	server := hotServer(t)

	beforeEnabled := spraypkg.NeutronEnabled
	beforeMode := spraypkg.NeutronPocMode
	beforeAll := spraypkg.EnableAllFingerEngine

	_ = runSprayCommand(t, set, server.URL, "--poc")

	if spraypkg.NeutronEnabled != beforeEnabled {
		t.Fatalf("NeutronEnabled leaked out of the --poc call: %v -> %v", beforeEnabled, spraypkg.NeutronEnabled)
	}
	if spraypkg.NeutronPocMode != beforeMode {
		t.Fatalf("NeutronPocMode leaked out of the --poc call: %v -> %v", beforeMode, spraypkg.NeutronPocMode)
	}
	if spraypkg.EnableAllFingerEngine != beforeAll {
		t.Fatalf("EnableAllFingerEngine leaked out of the --poc call: %v -> %v", beforeAll, spraypkg.EnableAllFingerEngine)
	}
}
