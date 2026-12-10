package payloads

import (
	"encoding/json"

	"google.golang.org/protobuf/types/known/anypb"
)

// ResearchStatusExtensionURL names the sidecar that carries a scanner sniper
// worker's research outcome for one fingerprint loot. The upstream Loot
// message has no field for it (its verification_status is the verify worker's
// vocabulary), so the status rides the Loot event's own extension list as
// JSON-in-Any; consumers that do not know the sidecar ignore it.
const ResearchStatusExtensionURL = "type.googleapis.com/" + NamespaceCurrent + ".ResearchStatus"

var ResearchStatusURLs = ExtensionURLs("ResearchStatus")

// ResearchStatus is one sniper research outcome for the loot its event
// carries. Target repeats the loot's target so the sidecar stays meaningful
// on its own.
type ResearchStatus struct {
	Target string `json:"target"`
	Status string `json:"status"`
}

// ResearchStatusExtension encodes the research status as a Loot event sidecar.
func ResearchStatusExtension(target, status string) *anypb.Any {
	return extension(ResearchStatusExtensionURL, ResearchStatus{Target: target, Status: status})
}

// ParseResearchStatus decodes one research-status sidecar. ok is false for
// anything that is not this payload in either namespace.
func ParseResearchStatus(ext *anypb.Any) (ResearchStatus, bool) {
	if ext == nil || !matches(ext.GetTypeUrl(), ResearchStatusURLs) {
		return ResearchStatus{}, false
	}
	var value ResearchStatus
	if err := json.Unmarshal(ext.GetValue(), &value); err != nil {
		return ResearchStatus{}, false
	}
	return value, true
}
