package config

import (
	"testing"

	types "github.com/chainreactors/cyber/core/types"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func llm(profile string) *types.LLMConfig {
	return &types.LLMConfig{ActiveProfile: profile}
}

func withExtensions(config *types.DistributeConfig, name, field, value string) *types.DistributeConfig {
	config.Extensions = map[string]*structpb.Struct{
		name: {Fields: map[string]*structpb.Value{field: structpb.NewStringValue(value)}},
	}
	return config
}

// 复现：规则库更新后控制面推一次只带规则版本的配置。节点得认出「只有规则版本变了」才
// 走原地重载；别的东西只要动了一样，就还是原来的整图重建。
func TestRulesRevisionChangeRecognizesOnlyARuleRevisionEdit(t *testing.T) {
	base := func() *types.DistributeConfig {
		return withExtensions(&types.DistributeConfig{Llm: llm("a")}, "guardrail", "mode", "safe")
	}
	next := WithRulesRevision(base(), "rev-2", "n-1")
	if revision, only := RulesRevisionChange(base(), next); !only || revision != "rev-2" {
		t.Fatalf("只改规则版本应当被认出：%q %v", revision, only)
	}
	// A new nonce alone is a reload request too: the same revision sent again
	// for a node that only now has its content.
	if revision, only := RulesRevisionChange(next, WithRulesRevision(next, "rev-2", "n-2")); !only || revision != "rev-2" {
		t.Fatalf("只换序号也应当算一次重载请求：%q %v", revision, only)
	}
	if RulesRevision(next) != "rev-2" {
		t.Fatalf("规则版本 = %q", RulesRevision(next))
	}
	// Everything else is carried.
	if next.GetLlm().GetActiveProfile() != "a" || next.GetExtensions()["guardrail"].GetFields()["mode"].GetStringValue() != "safe" {
		t.Fatalf("WithRulesRevision 改动了别的东西：%v", next)
	}
	// Asking for the revision already in force is not a change.
	if _, only := RulesRevisionChange(next, WithRulesRevision(next, "rev-2", "n-1")); only {
		t.Fatal("同样的内容再推一次不该算变化")
	}
	// A later revision is a change again.
	if _, only := RulesRevisionChange(next, WithRulesRevision(next, "rev-3", "n-1")); !only {
		t.Fatal("新的规则版本应当算变化")
	}
	// Any other edit means the full path.
	withLLM := WithRulesRevision(base(), "rev-2", "n-1")
	withLLM.Llm = llm("b")
	if _, only := RulesRevisionChange(base(), withLLM); only {
		t.Fatal("规则版本和模型一起变了，不该走原地重载")
	}
	otherExt := WithRulesRevision(base(), "rev-2", "n-1")
	otherExt.Extensions["guardrail"].Fields["mode"] = structpb.NewStringValue("auto")
	if _, only := RulesRevisionChange(base(), otherExt); only {
		t.Fatal("规则版本和守门模式一起变了，不该走原地重载")
	}
	// A config without a revision never asks for one.
	if _, only := RulesRevisionChange(base(), base()); only {
		t.Fatal("没有规则版本时不该算规则变化")
	}
	// The inputs are not modified.
	if !proto.Equal(base(), base()) || base().GetExtensions()["scanner"] != nil {
		t.Fatal("判断不该改动传入的配置")
	}
	// An unrelated extension section of the same name survives a revision set.
	existing := &types.DistributeConfig{Extensions: map[string]*structpb.Struct{
		"scanner": {Fields: map[string]*structpb.Value{"other": structpb.NewStringValue("x")}},
	}}
	out := WithRulesRevision(existing, "rev-9", "n-9")
	if out.GetExtensions()["scanner"].GetFields()["other"].GetStringValue() != "x" || RulesRevision(out) != "rev-9" {
		t.Fatalf("同名扩展节里的其他字段丢了：%v", out)
	}
	if RulesRevision(nil) != "" || RulesRevision(&types.DistributeConfig{}) != "" {
		t.Fatal("没有配置就没有规则版本")
	}
}
