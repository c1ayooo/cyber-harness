package payloads

import (
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/types/known/anypb"
)

// The WAF slowdown payload: the control plane attaches it only to the
// resumed-after-WAF turn; an absent or malformed extension must parse as
// absent so a turn without the payload clears the session's gate instead of
// keeping a stale interval alive.
func TestWafSlowdownPayloadRoundTrip(t *testing.T) {
	ext := WafSlowdownExtension(WafSlowdownPayload{MinIntervalMS: 1500})
	if ext == nil {
		t.Fatal("a positive interval must encode")
	}
	// Both namespaces must match on decode: the tianwu→4zrcin rename keeps
	// pre-rename control planes working for every payload.
	for _, url := range WafSlowdownURLs {
		payload, ok := ParseWafSlowdown(&anypb.Any{TypeUrl: url, Value: ext.Value})
		if !ok || payload.MinIntervalMS != 1500 {
			t.Fatalf("parse via %s = %+v ok=%v", url, payload, ok)
		}
	}
}

func TestParseWafSlowdownAbsentAndMalformed(t *testing.T) {
	if _, ok := ParseWafSlowdown(nil); ok {
		t.Fatal("a nil extension must parse as absent")
	}
	if _, ok := ParseWafSlowdown(&anypb.Any{TypeUrl: EgressProxyExtensionURL, Value: []byte("{}")}); ok {
		t.Fatal("another payload's URL must not match")
	}
	if _, ok := ParseWafSlowdown(&anypb.Any{TypeUrl: WafSlowdownURLs[1], Value: []byte("{not json")}); ok {
		t.Fatal("malformed JSON must parse as absent")
	}
	if _, ok := ParseWafSlowdown(ExtensionWithURL(nil, WafSlowdownURLs)); ok {
		t.Fatal("no matching extension must parse as absent")
	}
}

// A non-positive interval is the "no slowdown" spelling on the wire too: the
// control plane validates its config before encoding, so the node treats it
// as clear instead of inventing a gate.
func TestWafSlowdownPayloadNonPositiveEncodes(t *testing.T) {
	raw, err := json.Marshal(WafSlowdownPayload{MinIntervalMS: 0})
	if err != nil {
		t.Fatal(err)
	}
	payload, ok := ParseWafSlowdown(&anypb.Any{TypeUrl: WafSlowdownURLs[1], Value: raw})
	if !ok || payload.MinIntervalMS != 0 {
		t.Fatalf("zero interval must survive the wire: %+v ok=%v", payload, ok)
	}
}
