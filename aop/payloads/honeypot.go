package payloads

import (
	"encoding/json"

	"google.golang.org/protobuf/types/known/anypb"
)

// HoneypotVerdictExtensionURL names the sidecar that carries the honeypot
// signature assessment of one scan target. The fork's honeypot brick attaches
// it to the scan artifact or captured HTTP flow that produced the observation;
// consumers that do not know the sidecar ignore it, so the upstream protocol
// is unchanged.
const HoneypotVerdictExtensionURL = "type.googleapis.com/" + NamespaceCurrent + ".HoneypotVerdict"

// HoneypotVerdict is one target's assessment: the highest confidence among
// the matching signatures and the evidence each match was based on.
type HoneypotVerdict struct {
	// Target is the observed target: ip:port for a service artifact, the
	// request URL for a web artifact or captured flow.
	Target string `json:"target"`
	// Tool names where the observation came from: gogo, spray, or http for a
	// captured flow. Empty is possible only for a producer that did not name
	// the tool; the brick always sets it.
	Tool string `json:"tool,omitempty"`
	// Score is the highest Confidence among Hits, 0-1.
	Score float64 `json:"score"`
	// Hits lists every matching signature, not only the highest one.
	Hits []HoneypotHit `json:"hits"`
}

// HoneypotHit is one matching signature and why it matched.
type HoneypotHit struct {
	// ID is the signature's identity (snake_case, e.g. cowrie_default_ssh_banner).
	ID string `json:"id"`
	// Name is the human-readable product name the signature attributes the
	// observation to (e.g. Cowrie).
	Name string `json:"name"`
	// Confidence is this signature's 0-1 weight.
	Confidence float64 `json:"confidence"`
	// Matches lists one entry per condition the signature listed.
	Matches []HoneypotMatch `json:"matches"`
}

// HoneypotMatch is one satisfied condition: which observed field matched,
// the signature's pattern, and the observed value (bounded) it matched.
type HoneypotMatch struct {
	// Field is port | banner | http_title | http_body | cert_subject |
	// cert_issuer.
	Field string `json:"field"`
	// Pattern is the signature's condition: a substring, or the port number.
	Pattern string `json:"pattern"`
	// Value is the observed field content that satisfied the condition (the
	// observed port as text for a port condition), truncated by the producer.
	Value string `json:"value,omitempty"`
}

// Valid reports whether the verdict identifies a target and carries at least
// one hit with a positive score.
func (v HoneypotVerdict) Valid() bool {
	return v.Target != "" && v.Score > 0 && len(v.Hits) > 0
}

// HoneypotVerdictExtension encodes the verdict as an event sidecar.
func HoneypotVerdictExtension(v HoneypotVerdict) *anypb.Any {
	return extension(HoneypotVerdictExtensionURL, v)
}

// ParseHoneypotVerdict decodes one honeypot sidecar. ok is false for anything
// that is not this payload in either namespace or does not identify a target
// with at least one hit.
func ParseHoneypotVerdict(ext *anypb.Any) (HoneypotVerdict, bool) {
	if ext == nil || !matches(ext.GetTypeUrl(), HoneypotVerdictURLs) {
		return HoneypotVerdict{}, false
	}
	var verdict HoneypotVerdict
	if err := json.Unmarshal(ext.GetValue(), &verdict); err != nil {
		return HoneypotVerdict{}, false
	}
	if !verdict.Valid() {
		return HoneypotVerdict{}, false
	}
	return verdict, true
}
