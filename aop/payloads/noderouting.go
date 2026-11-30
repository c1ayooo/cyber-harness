package payloads

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/types/known/anypb"
)

// NodeRoutingExtensionURL names the envelope payload that directs one native
// traffic-namespace message at a named node. The envelope itself cannot carry
// a destination (id/reply_to/delivery_cursor/payload only) and the native
// traffic message has no node field, so the control plane wraps the target in
// this sidecar and the Hub's application endpoint unwraps it before dispatch.
const NodeRoutingExtensionURL = "type.googleapis.com/" + NamespaceCurrent + ".NodeRouting"

// NodeRouting carries the destination node plus the native traffic
// ProtocolMessage as Any. The node's reply — the native traffic State — rides
// back to the control plane unchanged, so only the request needs a sidecar.
type NodeRouting struct {
	Node    string     `json:"node"`
	Message *anypb.Any `json:"message"`
}

// NodeRoutingPayload builds the envelope payload for a node-directed traffic
// request.
func NodeRoutingPayload(routing NodeRouting) (*anypb.Any, error) {
	if routing.Node == "" {
		return nil, fmt.Errorf("node routing requires a node")
	}
	if routing.Message == nil {
		return nil, fmt.Errorf("node routing requires a traffic message")
	}
	return extension(NodeRoutingExtensionURL, routing), nil
}

// IsNodeRouting reports whether an application envelope payload belongs to
// the node-routing namespace. Callers take ownership of the envelope when this
// is true — even a malformed payload must not fall through to other handlers.
func IsNodeRouting(payload *anypb.Any) bool {
	return payload != nil && payload.GetTypeUrl() == NodeRoutingExtensionURL
}

// ParseNodeRouting decodes an application envelope payload as a node-directed
// traffic request. Check IsNodeRouting first; a payload that claimed the
// namespace but does not decode returns an error.
func ParseNodeRouting(payload *anypb.Any) (NodeRouting, error) {
	var routing NodeRouting
	if payload == nil {
		return routing, fmt.Errorf("payload is required")
	}
	if err := json.Unmarshal(payload.GetValue(), &routing); err != nil {
		return routing, fmt.Errorf("decode node routing: %w", err)
	}
	if routing.Node == "" {
		return routing, fmt.Errorf("node routing requires a node")
	}
	if routing.Message == nil {
		return routing, fmt.Errorf("node routing requires a traffic message")
	}
	return routing, nil
}
