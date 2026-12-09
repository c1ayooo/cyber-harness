package payloads

import (
	"encoding/json"

	"google.golang.org/protobuf/types/known/anypb"
)

// WafSlowdownPayload paces one turn's outbound calls after a confirmed WAF
// stop: the session serialises its tool calls behind MinIntervalMS. The
// control plane attaches it only to the turn it resumed after the operator's
// 继续 receipt; a turn without the payload clears the session's gate, so the
// slowdown never outlives the run it belongs to. The interval travels in
// milliseconds because it is operator-entered in the project's waf_policy —
// the node never presets a number.
type WafSlowdownPayload struct {
	MinIntervalMS int `json:"min_interval_ms"`
}

// WafSlowdownExtension encodes the pacing binding. An explicit payload (even
// zero) encodes: the node reads absence as "clear the gate", so a zero here
// would be redundant but is not an error — the control plane validates its
// own config before encoding.
func WafSlowdownExtension(payload WafSlowdownPayload) *anypb.Any {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err) // marshal of our own shape cannot fail
	}
	return encodeRaw(WafSlowdownExtensionURL, raw)
}

// ParseWafSlowdown decodes the pacing binding. ok is false when the extension
// is absent or malformed — the caller answers both with "no gate this turn".
func ParseWafSlowdown(ext *anypb.Any) (payload WafSlowdownPayload, ok bool) {
	if ext == nil || !matches(ext.GetTypeUrl(), WafSlowdownURLs) {
		return WafSlowdownPayload{}, false
	}
	if err := json.Unmarshal(ext.GetValue(), &payload); err != nil {
		return WafSlowdownPayload{}, false
	}
	return payload, true
}
