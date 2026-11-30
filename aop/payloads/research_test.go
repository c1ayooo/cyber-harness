package payloads

import (
	"testing"

	"google.golang.org/protobuf/types/known/anypb"
)

// TestResearchStatusRoundTrip: the sniper's research status sidecar round
// trips through the current namespace, the legacy namespace still decodes,
// and a foreign sidecar is not a research status.
func TestResearchStatusRoundTrip(t *testing.T) {
	ext := ResearchStatusExtension("http://127.0.0.1:5000", "info")
	if got, ok := ParseResearchStatus(ext); !ok || got.Target != "http://127.0.0.1:5000" || got.Status != "info" {
		t.Fatalf("parse = %+v ok=%v", got, ok)
	}
	legacy := &anypb.Any{TypeUrl: ResearchStatusURLs[0], Value: ext.Value}
	if got, ok := ParseResearchStatus(legacy); !ok || got.Status != "info" {
		t.Fatalf("legacy namespace parse = %+v ok=%v", got, ok)
	}
	if _, ok := ParseResearchStatus(&anypb.Any{TypeUrl: "type.googleapis.com/4zrcin.Other", Value: ext.Value}); ok {
		t.Fatal("a foreign sidecar parsed as a research status")
	}
	if _, ok := ParseResearchStatus(&anypb.Any{TypeUrl: ResearchStatusExtensionURL, Value: []byte("{broken")}); ok {
		t.Fatal("a malformed payload parsed as a research status")
	}
	if _, ok := ParseResearchStatus(nil); ok {
		t.Fatal("a nil sidecar parsed as a research status")
	}
}
