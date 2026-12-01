package payloads

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"google.golang.org/protobuf/types/known/anypb"
)

// RulesSyncExtensionURL names the envelope payload that directs one rule
// library sync message at a named node. Like NodeRouting, the envelope carries
// no destination and the native rules sync message carries none either; the
// control plane wraps both in this sidecar and the Hub's application endpoint
// unwraps it before forwarding.
const RulesSyncExtensionURL = "type.googleapis.com/" + NamespaceCurrent + ".RulesSync"

// RulesSync carries the destination node plus the rules sync ProtocolMessage
// as Any. The node's reply rides back unchanged, so only the request needs a
// sidecar.
type RulesSync struct {
	Node    string     `json:"node"`
	Message *anypb.Any `json:"message"`
}

// RulesSyncPayload builds the envelope payload for a node-directed rules sync
// request.
func RulesSyncPayload(sync RulesSync) (*anypb.Any, error) {
	if sync.Node == "" {
		return nil, fmt.Errorf("rules sync requires a node")
	}
	if sync.Message == nil {
		return nil, fmt.Errorf("rules sync requires a message")
	}
	return extension(RulesSyncExtensionURL, sync), nil
}

// IsRulesSync reports whether an application envelope payload belongs to the
// rules sync namespace. Callers take ownership of the envelope when this is
// true — even a malformed payload must not fall through to other handlers.
func IsRulesSync(payload *anypb.Any) bool {
	return payload != nil && payload.GetTypeUrl() == RulesSyncExtensionURL
}

// ParseRulesSync decodes an application envelope payload as a node-directed
// rules sync request. Check IsRulesSync first; a payload that claimed the
// namespace but does not decode returns an error.
func ParseRulesSync(payload *anypb.Any) (RulesSync, error) {
	var sync RulesSync
	if payload == nil {
		return sync, fmt.Errorf("payload is required")
	}
	if err := json.Unmarshal(payload.GetValue(), &sync); err != nil {
		return sync, fmt.Errorf("decode rules sync: %w", err)
	}
	if sync.Node == "" {
		return sync, fmt.Errorf("rules sync requires a node")
	}
	if sync.Message == nil {
		return sync, fmt.Errorf("rules sync requires a message")
	}
	return sync, nil
}

// RulesDigest is the instance library digest both sides compute: sha256 over
// the path-sorted "<path>\x00<content sha256 hex>\n" lines. The map is the
// files under the rules directory with ".node/" excluded; paths are slash
// relative names.
func RulesDigest(files map[string][]byte) string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	sum := sha256.New()
	for _, path := range paths {
		content := sha256.Sum256(files[path])
		fmt.Fprintf(sum, "%s\x00%s\n", path, hex.EncodeToString(content[:]))
	}
	return hex.EncodeToString(sum.Sum(nil))
}
