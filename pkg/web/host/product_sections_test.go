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
