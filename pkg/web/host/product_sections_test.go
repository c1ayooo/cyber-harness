package host

// The guardrail approval section and the fence judge section ride the shared
// document: the control plane edits the interaction mode on the Hub document
// and pushes it through UpdateConfig, and the Hub's codec must carry both to
// the stored document and to every node. Without the declarations the sections
// never reach a push (and a document that already carries one fails to load),
// which is what pinned the guardrail mode behind a node restart.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	gatewayext "github.com/chainreactors/cyber/exts/gateway"
	passiveconfig "github.com/chainreactors/cyber/exts/passive/config"
	cfg "github.com/chainreactors/cyber/pkg/config"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestSharedCodecCarriesGuardrailAndFenceSections(t *testing.T) {
	codec := SharedConfigCodec()
	document := map[string]any{
		"guardrail": map[string]any{"mode": "safe", "review_timeout": "5m"},
		"fence":     map[string]any{"provider": "llm", "on_error": "review"},
	}
	value, err := codec.ParseDocument(document)
	if err != nil {
		t.Fatalf("shared codec rejected the guardrail sections: %v", err)
	}
	fields := value.GetExtensions()["guardrail"].GetFields()
	if fields["mode"].GetStringValue() != "safe" || fields["review_timeout"].GetStringValue() != "5m" {
		t.Fatalf("guardrail section did not survive the shared codec: %v", value.GetExtensions())
	}
	if value.GetExtensions()["fence"].GetFields()["provider"].GetStringValue() != "llm" {
		t.Fatalf("fence section did not survive the shared codec: %v", value.GetExtensions())
	}
	roots := map[string]bool{}
	for _, key := range SharedRootKeys() {
		roots[key] = true
	}
	if !roots["guardrail"] || !roots["fence"] {
		t.Fatalf("SharedRootKeys missed the guardrail sections: %v", roots)
	}
}

func TestHubStoreAppliesGuardrailModeOnlyEdit(t *testing.T) {
	original := "guardrail:\n  mode: auto\n  review_timeout: 5m\nfence:\n  provider: llm\n  on_error: review\n  llm:\n    base_url: http://127.0.0.1:9/v1\n    model: judge\n"
	path := filepath.Join(t.TempDir(), "cyber.yaml")
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	store := &FileConfigStore{Explicit: path, Codec: SharedConfigCodec()}
	_, loaded, current, err := store.GetDistributeConfig(t.Context())
	if err != nil {
		t.Fatalf("store rejected the stored guardrail sections: %v", err)
	}
	if !loaded {
		t.Fatal("store did not load the document")
	}
	next := proto.CloneOf(current)
	stored := next.GetExtensions()["guardrail"].GetFields()
	if stored["mode"].GetStringValue() != "auto" {
		t.Fatalf("stored guardrail mode: %v", stored)
	}
	stored["mode"] = structpb.NewStringValue("safe")
	prepared, err := store.PrepareDistributeConfig(t.Context(), next)
	if err != nil {
		t.Fatalf("mode-only edit rejected: %v", err)
	}
	defer store.DiscardDistributeConfig(prepared)
	guardrail := prepared.Config.GetExtensions()["guardrail"].GetFields()
	if guardrail["mode"].GetStringValue() != "safe" {
		t.Fatalf("prepared guardrail mode: %v", guardrail)
	}
	if guardrail["review_timeout"].GetStringValue() != "5m" {
		t.Fatalf("mode-only edit dropped review_timeout: %v", guardrail)
	}
	if prepared.Config.GetExtensions()["fence"].GetFields()["provider"].GetStringValue() != "llm" {
		t.Fatalf("mode-only edit dropped the fence section: %v", prepared.Config.GetExtensions())
	}
	if err := store.CommitDistributeConfig(t.Context(), prepared); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"mode: safe", "review_timeout: 5m", "provider: llm"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("committed document lost %q: %s", want, data)
		}
	}
}

// The recon section rides the shared document too: a source key saved in the
// console reaches the node through UpdateConfig, and the node's next profile
// build reads the new credential from the distributed snapshot. Without the
// declaration the Hub codec rejects the section and the key stays behind a
// process restart.
func TestSharedCodecCarriesReconSectionAndTheNextProfileReadsIt(t *testing.T) {
	codec := SharedConfigCodec()
	document := map[string]any{
		"recon": map[string]any{
			"hunter_api_key": "hk-new", "tavily_key": "tv-new",
			"proxy": "socks5://127.0.0.1:1080", "limit": 50,
		},
		"gateway": map[string]any{
			"shodan": map[string]any{"key": "sh-new"},
		},
	}
	value, err := codec.ParseDocument(document)
	if err != nil {
		t.Fatalf("shared codec rejected the recon section: %v", err)
	}
	recon := value.GetExtensions()["recon"].GetFields()
	if recon["hunter_api_key"].GetStringValue() != "hk-new" || recon["tavily_key"].GetStringValue() != "tv-new" {
		t.Fatalf("recon section did not survive the shared codec: %v", value.GetExtensions())
	}
	if value.GetExtensions()["gateway"].GetFields()["shodan"] == nil {
		t.Fatalf("gateway section did not survive the shared codec: %v", value.GetExtensions())
	}
	roots := map[string]bool{}
	for _, key := range SharedRootKeys() {
		roots[key] = true
	}
	if !roots["recon"] {
		t.Fatalf("SharedRootKeys missed the recon section: %v", roots)
	}

	// The node applies a distributed document through ResolveDistributedRuntime;
	// the passive assembly reads that option at profile build. This is the
	// "next passive call sees the saved key" contract.
	sections := cfg.NewSections()
	gatewaySection, err := gatewayext.Section()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sections.Add(gatewaySection, passiveconfig.Section()); err != nil {
		t.Fatal(err)
	}
	sections.Seal()
	next, err := cfg.ResolveDistributedRuntime(value, &cfg.Option{Sections: sections})
	if err != nil {
		t.Fatalf("resolve distributed recon: %v", err)
	}
	decoded, err := passiveconfig.Read(next)
	if err != nil {
		t.Fatalf("read recon from the resolved option: %v", err)
	}
	if decoded.HunterAPIKey != "hk-new" || decoded.TavilyKey != "tv-new" {
		t.Fatalf("next profile build reads %+v, want the pushed keys", decoded)
	}
	if decoded.Proxy != "socks5://127.0.0.1:1080" || decoded.Limit == nil || *decoded.Limit != 50 {
		t.Fatalf("next profile build lost proxy/limit: %+v", decoded)
	}
}

// The shared push preserves a stored secret when the incoming value is empty
// (a model-only save must not drop it). That is exactly why clearing a recon
// key cannot ride the push: the control plane gates a clear behind a restart,
// and this test pins the reason.
func TestHubStorePreservesReconKeyOnEmptyPushedSection(t *testing.T) {
	original := "recon:\n  hunter_api_key: old-key\n  proxy: socks5://127.0.0.1:1080\n"
	path := filepath.Join(t.TempDir(), "cyber.yaml")
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	store := &FileConfigStore{Explicit: path, Codec: SharedConfigCodec()}
	_, loaded, current, err := store.GetDistributeConfig(t.Context())
	if err != nil || !loaded {
		t.Fatalf("load stored recon: loaded=%v err=%v", loaded, err)
	}
	next := proto.CloneOf(current)
	empty, err := structpb.NewStruct(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	next.Extensions["recon"] = empty
	prepared, err := store.PrepareDistributeConfig(t.Context(), next)
	if err != nil {
		t.Fatalf("prepare empty recon section: %v", err)
	}
	defer store.DiscardDistributeConfig(prepared)
	recon := prepared.Config.GetExtensions()["recon"].GetFields()
	if recon["hunter_api_key"].GetStringValue() != "old-key" {
		t.Fatalf("an emptied section did not preserve the stored key: %v", recon)
	}
}

// mcp 与 search 段随共享文档下发：Web 传输的节点，生效扩展段就是 Hub 下发
// 的那一份（ResolveDistributedRuntime 整份换掉节点自己的 Extensions）——
// 声明缺失时节点自己的配置被换掉，MCP 服务与搜索凭据永远到不了执行者。
func TestSharedCodecCarriesMCPAndSearchSections(t *testing.T) {
	codec := SharedConfigCodec()
	document := map[string]any{
		"mcp": map[string]any{
			"mcpServers": map[string]any{
				"fixture": map[string]any{"command": "uvx", "args": []any{"fixture-mcp"}},
			},
		},
		"search": map[string]any{"tavily_keys": "tv-test"},
	}
	value, err := codec.ParseDocument(document)
	if err != nil {
		t.Fatalf("shared codec rejected the mcp/search sections: %v", err)
	}
	mcp := value.GetExtensions()["mcp"].GetFields()
	if mcp["mcpServers"] == nil {
		t.Fatalf("mcp section did not survive the shared codec: %v", value.GetExtensions())
	}
	if value.GetExtensions()["search"].GetFields()["tavily_keys"].GetStringValue() != "tv-test" {
		t.Fatalf("search section did not survive the shared codec: %v", value.GetExtensions())
	}
	roots := map[string]bool{}
	for _, key := range SharedRootKeys() {
		roots[key] = true
	}
	if !roots["mcp"] || !roots["search"] {
		t.Fatalf("SharedRootKeys missed the mcp/search sections: %v", roots)
	}
	if !roots["tavily"] || !roots["duckduckgo"] {
		t.Fatalf("SharedRootKeys missed the gateway search sections: %v", roots)
	}
}
