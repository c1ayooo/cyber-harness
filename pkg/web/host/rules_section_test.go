package host

import (
	"testing"

	types "github.com/chainreactors/cyber/core/types"
	"github.com/chainreactors/cyber/pkg/config"
)

// 4z: a rule revision passes through the Hub on its way to the scan nodes.
// The Hub neither declares nor reads that section, so it must accept it in
// a pushed configuration and in the stored document it loads after a
// restart, and keep it when a later push leaves it out.
func TestRuleRevisionPassesThroughTheHub(t *testing.T) {
	codec := SharedConfigCodec()
	document := config.DistributeConfigDocument(config.WithRulesRevision(&types.DistributeConfig{}, "rev-3", "n-1"))
	parsed, err := codec.ParseDocument(document)
	if err != nil {
		t.Fatalf("带规则版本的配置在 Hub 上无法解析：%v", err)
	}
	if config.RulesRevision(parsed) != "rev-3" {
		t.Fatalf("规则版本没有留下来：%v", parsed)
	}
	// A push that does not name the revision keeps the one in force.
	next, err := codec.ParseDocument(map[string]any{"llm": document["llm"]})
	if err != nil {
		t.Fatal(err)
	}
	kept := codec.Sections.Preserve(config.ValuesFromProto(next.Extensions), config.ValuesFromProto(parsed.Extensions))
	out, err := config.ValuesToProto(kept)
	if err != nil {
		t.Fatal(err)
	}
	if config.RulesRevision(&types.DistributeConfig{Extensions: out}) != "rev-3" {
		t.Fatalf("后续推送把规则版本丢了：%v", out)
	}
}
