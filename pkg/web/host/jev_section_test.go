package host

// The jev section rides the shared document: the operator edits the JEV card
// on the Hub document, UpdateConfig distributes it, and the node's reload
// classifies the switch-only edits. Without the declaration the section
// never reaches a push — the switches could not be flipped while a node runs.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestSharedCodecCarriesJEVSection(t *testing.T) {
	codec := SharedConfigCodec()
	document := map[string]any{
		"jev": map[string]any{"mode": "auto", "learning": "frozen", "api_key": "fixture-key"},
	}
	value, err := codec.ParseDocument(document)
	if err != nil {
		t.Fatalf("shared codec rejected the jev section: %v", err)
	}
	fields := value.GetExtensions()["jev"].GetFields()
	if fields["mode"].GetStringValue() != "auto" || fields["learning"].GetStringValue() != "frozen" {
		t.Fatalf("jev section did not survive the shared codec: %v", fields)
	}
	roots := map[string]bool{}
	for _, key := range SharedRootKeys() {
		roots[key] = true
	}
	if !roots["jev"] {
		t.Fatalf("SharedRootKeys missed the jev section: %v", roots)
	}
}

func TestHubStorePreservesJEVSecretOnSwitchEdit(t *testing.T) {
	original := "jev:\n  mode: off\n  learning: auto\n  api_key: fixture-key\n"
	path := filepath.Join(t.TempDir(), "cyber.yaml")
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	store := &FileConfigStore{Explicit: path, Codec: SharedConfigCodec()}
	_, loaded, current, err := store.GetDistributeConfig(t.Context())
	if err != nil {
		t.Fatalf("store rejected the stored jev section: %v", err)
	}
	if !loaded {
		t.Fatal("store did not load the document")
	}
	next := proto.CloneOf(current)
	stored := next.GetExtensions()["jev"].GetFields()
	if stored["api_key"].GetStringValue() != "fixture-key" {
		t.Fatalf("stored jev section: %v", stored)
	}
	// The control plane edits the switches without re-sending the secret.
	stored["mode"] = structpb.NewStringValue("auto")
	delete(stored, "api_key")
	prepared, err := store.PrepareDistributeConfig(t.Context(), next)
	if err != nil {
		t.Fatalf("switch-only edit rejected: %v", err)
	}
	defer store.DiscardDistributeConfig(prepared)
	fields := prepared.Config.GetExtensions()["jev"].GetFields()
	if fields["mode"].GetStringValue() != "auto" {
		t.Fatalf("prepared jev mode: %v", fields)
	}
	if fields["learning"].GetStringValue() != "auto" {
		t.Fatalf("switch-only edit dropped learning: %v", fields)
	}
	if fields["api_key"].GetStringValue() != "fixture-key" {
		t.Fatalf("prepared jev lost the stored secret: %v", fields)
	}
	if err := store.CommitDistributeConfig(t.Context(), prepared); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "api_key: fixture-key") || !strings.Contains(string(data), "mode: auto") {
		t.Fatalf("committed document lost the jev section: %s", data)
	}
}
