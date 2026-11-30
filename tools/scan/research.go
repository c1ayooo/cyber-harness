package scan

import (
	"github.com/chainreactors/cyber/aop/payloads"
	"github.com/chainreactors/utils/parsers"
	"google.golang.org/protobuf/types/known/anypb"
)

// researchStatusExtension builds the 4zrcin.ResearchStatus sidecar for one
// loot. The sniper's research outcome has no field in the upstream Loot
// message — verification_status is the verify worker's vocabulary — so it
// rides the Loot event's extension list; consumers that do not know the
// sidecar ignore it. A loot without a research status carries none, so the
// control plane counts only real query markers.
func researchStatusExtension(loot parsers.Loot) *anypb.Any {
	status, _ := loot.Data["research_status"].(string)
	if status == "" {
		return nil
	}
	return payloads.ResearchStatusExtension(loot.Target, status)
}
