// Package honey is the fork's honeypot signature layer: it matches a target's
// static features (service banner, HTTP title and body, TLS certificate
// subject and issuer, port) against a signature library embedded in this
// package and reports the assessment as an event sidecar. The signatures are
// the single shipped source (signatures.json); every entry carries its public
// source, and the file is embedded rather than read from an instance
// directory, so a node cannot silently run a different library.
package honey

import (
	_ "embed"
	"encoding/json"
	"strconv"
	"strings"
)

// embeddedSignatures is the signature library embedded in the binary.
//
//go:embed signatures.json
var embeddedSignatures []byte

// ServiceView is one target's observed features. A caller fills the fields it
// actually observed and leaves the rest zero; every signature condition is
// matched only against its own field.
type ServiceView struct {
	Port        int    // service port (0 = unknown)
	Banner      string // protocol banner / HTTP Server header
	Title       string // HTTP <title>
	Body        string // HTTP body (or a bounded prefix)
	CertSubject string // TLS certificate subject
	CertIssuer  string // TLS certificate issuer
}

// MatchRule is one signature's conditions: every listed condition must match;
// a rule with no condition never matches (guards against a signature that
// would match everything).
type MatchRule struct {
	Port              *int   `json:"port,omitempty"`
	BannerSubstr      string `json:"banner_substr,omitempty"`
	HTTPTitleSubstr   string `json:"http_title_substr,omitempty"`
	HTTPBodySubstr    string `json:"http_body_substr,omitempty"`
	CertSubjectSubstr string `json:"cert_subject_substr,omitempty"`
	CertIssuerSubstr  string `json:"cert_issuer_substr,omitempty"`
}

// Signature is one honeypot signature.
type Signature struct {
	Name       string    `json:"name"`       // signature identity (snake_case)
	Product    string    `json:"product"`    // honeypot product (Cowrie/OpenCanary/...)
	Confidence float64   `json:"confidence"` // 0-1, the score a hit contributes
	Source     string    `json:"source"`     // public source (required)
	Match      MatchRule `json:"match"`
}

// matches reports whether every listed condition matches view v. Substring
// matching ignores case: banner/title/certificate spelling drifts between
// implementations, so signatures carry only the stable fragment. A rule with
// no condition never matches.
func (m MatchRule) matches(v ServiceView) bool {
	conditions := m.conditions(v)
	if len(conditions) == 0 {
		return false
	}
	for _, condition := range conditions {
		if condition.port {
			if condition.pattern != condition.value {
				return false
			}
			continue
		}
		if !containsFold(condition.value, condition.pattern) {
			return false
		}
	}
	return true
}

func containsFold(haystack, needle string) bool {
	return haystack != "" && strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

// condition is one listed condition paired with the observed value it is
// checked against. Both matching and evidence walk this one list, so the
// field vocabulary exists once.
type condition struct {
	field   string
	pattern string
	value   string
	// port compares for equality; every other condition is a case-folded
	// substring.
	port bool
}

// conditions returns every condition the rule listed, in a fixed order.
func (m MatchRule) conditions(v ServiceView) []condition {
	var out []condition
	if m.Port != nil {
		out = append(out, condition{
			field: "port", pattern: strconv.Itoa(*m.Port), value: strconv.Itoa(v.Port), port: true,
		})
	}
	if m.BannerSubstr != "" {
		out = append(out, condition{field: "banner", pattern: m.BannerSubstr, value: v.Banner})
	}
	if m.HTTPTitleSubstr != "" {
		out = append(out, condition{field: "http_title", pattern: m.HTTPTitleSubstr, value: v.Title})
	}
	if m.HTTPBodySubstr != "" {
		out = append(out, condition{field: "http_body", pattern: m.HTTPBodySubstr, value: v.Body})
	}
	if m.CertSubjectSubstr != "" {
		out = append(out, condition{field: "cert_subject", pattern: m.CertSubjectSubstr, value: v.CertSubject})
	}
	if m.CertIssuerSubstr != "" {
		out = append(out, condition{field: "cert_issuer", pattern: m.CertIssuerSubstr, value: v.CertIssuer})
	}
	return out
}

// Match is one satisfied condition: the observed field, the signature's
// pattern, and the observed value.
type Match struct {
	Field   string
	Pattern string
	Value   string
}

// Hit is one matching signature and the evidence it matched on.
type Hit struct {
	Signature Signature
	Matches   []Match
}

// evidence renders every condition the rule listed. The caller only gets here
// after matches returned true, so every entry was satisfied.
func (m MatchRule) evidence(v ServiceView) []Match {
	conditions := m.conditions(v)
	out := make([]Match, 0, len(conditions))
	for _, condition := range conditions {
		out = append(out, Match{Field: condition.field, Pattern: condition.pattern, Value: condition.value})
	}
	return out
}

// engine evaluates views against one signature set.
type engine struct {
	signatures []Signature
}

// newEngine returns an engine over the given signatures. Production uses the
// embedded library; tests build small sets the same way.
func newEngine(signatures []Signature) *engine {
	return &engine{signatures: signatures}
}

// parseSignatures decodes a signature file. A malformed file yields nil; the
// caller decides how to degrade.
func parseSignatures(data []byte) []Signature {
	if len(data) == 0 {
		return nil
	}
	var file struct {
		Signatures []Signature `json:"signatures"`
	}
	if json.Unmarshal(data, &file) != nil {
		return nil
	}
	return file.Signatures
}

// evaluate runs one engine's signature set and returns the highest confidence
// among the hits plus every hit (with its evidence). No hit returns score 0
// and no hits.
func (e *engine) evaluate(v ServiceView) (score float64, hits []Hit) {
	if e == nil {
		return 0, nil
	}
	for _, signature := range e.signatures {
		if signature.Confidence <= 0 || !signature.Match.matches(v) {
			continue
		}
		hits = append(hits, Hit{Signature: signature, Matches: signature.Match.evidence(v)})
		if signature.Confidence > score {
			score = signature.Confidence
		}
	}
	return score, hits
}
