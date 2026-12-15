package config

import (
	types "github.com/chainreactors/cyber/core/types"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// ScannerExtension names the distributed section a rule reload rides on,
// and its two fields: the rule revision the control plane's library is at,
// and a nonce that is new on every push. The Hub does not broadcast a
// configuration that did not change, so a node that only now received the
// content of a revision already in force needs a push that differs: the
// nonce is what differs. 4z
const (
	ScannerExtension   = "rules"
	RulesRevisionField = "rules_revision"
	RulesNonceField    = "rules_nonce"
)

// RulesOptions is the rule section of the distributed configuration: what
// the control plane tells every node about the rule library. A section has
// to be declared where a configuration is validated, or the document is
// refused as carrying an unknown field. 4z
type RulesOptions struct {
	RulesRevision string `config:"rules_revision" json:"rules_revision"`
	RulesNonce    string `config:"rules_nonce" json:"rules_nonce"`
}

// RulesSection declares the rule section for the Hub and for nodes.
func RulesSection() Section {
	return Section{Key: ScannerExtension, New: func() any { return &RulesOptions{} }}
}

// RulesRevision is the rule revision a distributed configuration asks for,
// or empty when it names none.
func RulesRevision(config *types.DistributeConfig) string {
	section := config.GetExtensions()[ScannerExtension]
	return section.GetFields()[RulesRevisionField].GetStringValue()
}

// WithRulesRevision returns the configuration with its rule section set to
// the revision and the nonce. Every other section is carried as it is. 4z
func WithRulesRevision(config *types.DistributeConfig, revision, nonce string) *types.DistributeConfig {
	next := proto.CloneOf(config)
	if next == nil {
		next = &types.DistributeConfig{}
	}
	if next.Extensions == nil {
		next.Extensions = map[string]*structpb.Struct{}
	}
	section := next.Extensions[ScannerExtension]
	if section == nil {
		section = &structpb.Struct{Fields: map[string]*structpb.Value{}}
		next.Extensions[ScannerExtension] = section
	}
	section.Fields[RulesRevisionField] = structpb.NewStringValue(revision)
	section.Fields[RulesNonceField] = structpb.NewStringValue(nonce)
	return next
}

// RulesRevisionChange recognises only an edit of the rule section, the way
// GuardrailModeChange recognizes only an interaction-mode edit. It returns
// the revision asked for and whether nothing else changed. 4z
func RulesRevisionChange(current, next *types.DistributeConfig) (string, bool) {
	if current == nil || next == nil {
		return "", false
	}
	left, right := proto.CloneOf(current), proto.CloneOf(next)
	if proto.Equal(left.GetExtensions()[ScannerExtension], right.GetExtensions()[ScannerExtension]) {
		return "", false
	}
	for _, config := range []*types.DistributeConfig{left, right} {
		if values := config.GetExtensions()[ScannerExtension]; values != nil {
			delete(values.Fields, RulesRevisionField)
			delete(values.Fields, RulesNonceField)
			if len(values.Fields) == 0 {
				delete(config.Extensions, ScannerExtension)
			}
		}
	}
	return RulesRevision(next), proto.Equal(left, right)
}
