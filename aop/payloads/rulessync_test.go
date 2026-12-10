package payloads

import (
	"testing"

	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"
)

// The sidecar carries the node and the inner rules sync message; a payload
// that claims the namespace but does not decode is refused, and digests are
// path-sorted and content-based.
func TestRulesSync(t *testing.T) {
	inner, err := anypb.New(&emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := RulesSyncPayload(RulesSync{Node: "scan_1", Message: inner})
	if err != nil {
		t.Fatal(err)
	}
	if !IsRulesSync(payload) {
		t.Fatal("the payload does not read as a rules sync")
	}
	parsed, err := ParseRulesSync(payload)
	if err != nil || parsed.Node != "scan_1" || parsed.Message == nil {
		t.Fatalf("parsed = %+v, %v", parsed, err)
	}
	if IsRulesSync(&anypb.Any{TypeUrl: NodeRoutingExtensionURL}) {
		t.Fatal("a node routing payload read as a rules sync")
	}
	if _, err := ParseRulesSync(&anypb.Any{TypeUrl: RulesSyncExtensionURL, Value: []byte(`{"node":"scan_1"}`)}); err == nil {
		t.Fatal("a sidecar without a message decoded")
	}
	if _, err := RulesSyncPayload(RulesSync{Message: inner}); err == nil {
		t.Fatal("a sidecar without a node was built")
	}

	first := RulesDigest(map[string][]byte{"b": []byte("two"), "a": []byte("one")})
	second := RulesDigest(map[string][]byte{"a": []byte("one"), "b": []byte("two")})
	if first != second {
		t.Fatalf("digest is not path-order stable: %q vs %q", first, second)
	}
	if first == RulesDigest(map[string][]byte{"a": []byte("one"), "b": []byte("three")}) {
		t.Fatal("a content change did not move the digest")
	}
}
