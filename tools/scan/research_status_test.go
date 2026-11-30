package scan

import (
	"context"
	"testing"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	toolpb "github.com/chainreactors/cyber/aop/tool"
	coreevents "github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/operation"
	"github.com/chainreactors/cyber/tools/scan/engine"
	"github.com/chainreactors/utils/parsers"
)

// TestEmitLootsCarriesSniperResearchStatus: the sniper's research outcome has
// no field in the upstream Loot message — verification_status is the verify
// worker's vocabulary — so it rides the fingerprint loot's event as a
// 4zrcin.ResearchStatus sidecar. A loot without a research status carries
// none, so the control plane counts only real query markers.
func TestEmitLootsCarriesSniperResearchStatus(t *testing.T) {
	bus := coreevents.New()
	cmd := New(&engine.Set{}, WithEvents(bus))
	var looted []*aop.Event
	unsub := bus.Observe(func(event *aop.Event) {
		if event.GetExtension() != nil && event.GetExtension().MessageIs(new(toolpb.Loot)) {
			looted = append(looted, event)
		}
	})
	defer unsub.Cancel()

	ctx := operation.ContextWithInvocation(context.Background(), operation.Invocation{
		CallID: "scan-call-1", SessionID: "scan-session", TurnID: "scan-turn", Emitter: "scan",
	})
	coll := &collector{loots: []parsers.Loot{
		{Kind: parsers.LootVuln, Target: "http://127.0.0.1:5000/admin", Priority: "critical", Data: map[string]any{
			"result_id": "result-1", "artifact_tool": "neutron", "verification_status": "inconclusive",
		}},
		{Kind: parsers.LootFingerprint, Target: "http://127.0.0.1:5000", Data: map[string]any{
			"result_id": "result-1", "artifact_tool": "neutron", "research_status": "info",
		}},
	}}
	if err := cmd.emitLoots(ctx, coll); err != nil {
		t.Fatal(err)
	}
	if len(looted) != 2 {
		t.Fatalf("loot events = %d, want both loots", len(looted))
	}

	var fingerprintStatus string
	for _, event := range looted {
		loot := new(toolpb.Loot)
		if err := event.GetExtension().UnmarshalTo(loot); err != nil {
			t.Fatal(err)
		}
		status, found := "", false
		for _, sidecar := range event.Extensions {
			if value, ok := payloads.ParseResearchStatus(sidecar); ok {
				status, found = value.Status, true
			}
		}
		switch loot.GetKind() {
		case parsers.LootFingerprint:
			if !found || status != "info" {
				t.Fatalf("fingerprint loot research sidecar = %q found=%v, want info", status, found)
			}
			fingerprintStatus = status
		default:
			if found {
				t.Fatalf("vuln loot carries a research sidecar %q; research_status is the sniper's marker only", status)
			}
		}
	}
	if fingerprintStatus == "" {
		t.Fatal("no fingerprint loot carried a research status")
	}
}
