package main

import (
	"testing"

	types "github.com/chainreactors/cyber/core/types"
	pkgcfg "github.com/chainreactors/cyber/pkg/config"
)

// 4z: the rule revision arrives in the distributed configuration under its
// own extension section. Resolving that configuration on a node must accept
// the section — it is read by the reload, not by the option schema — and
// must not disturb the sections the node does declare.
func TestDistributedRuleRevisionResolvesOnANode(t *testing.T) {
	host := &pkgcfg.Option{Sections: defaultSections()}
	distributed := pkgcfg.WithRulesRevision(&types.DistributeConfig{}, "rev-7", "n-1")
	next, err := pkgcfg.ResolveDistributedRuntime(distributed, host)
	if err != nil {
		t.Fatalf("带规则版本的配置在节点上无法解析：%v", err)
	}
	if next == nil {
		t.Fatal("no option")
	}
	// Resolving again with the same document is stable.
	if _, err := pkgcfg.ResolveDistributedRuntime(distributed, host); err != nil {
		t.Fatal(err)
	}
}
