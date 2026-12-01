package inbox

// 4zrcin 38-06: Metadata carries the IOA message shape through the router.
// Clone is the copy used by every admission and retry path, so the slices and
// schema map must not stay shared with the caller.

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMetadataCloneDetachesShapeFields(t *testing.T) {
	original := Metadata{
		ContentType: "checkpoint",
		ContentSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"title": map[string]any{"type": "string"}},
			"required":   []any{"title"},
		},
		RefMessages: []string{"m-1"},
		RefNodes:    []string{"n-1"},
	}
	cloned := original.Clone()
	cloned.RefMessages[0] = "changed"
	cloned.RefNodes[0] = "changed"
	cloned.ContentSchema["type"] = "changed"
	cloned.ContentSchema["properties"].(map[string]any)["title"].(map[string]any)["type"] = "changed"
	cloned.ContentSchema["required"].([]any)[0] = "changed"

	if original.RefMessages[0] != "m-1" || original.RefNodes[0] != "n-1" {
		t.Fatalf("clone shares ref slices: %+v", original)
	}
	if original.ContentSchema["type"] != "object" {
		t.Fatalf("clone shares the schema map: %+v", original)
	}
	if original.ContentSchema["properties"].(map[string]any)["title"].(map[string]any)["type"] != "string" {
		t.Fatalf("clone shares a nested schema map: %+v", original)
	}
	if original.ContentSchema["required"].([]any)[0] != "title" {
		t.Fatalf("clone shares a nested schema slice: %+v", original)
	}
}

func TestMetadataShapeSurvivesJSON(t *testing.T) {
	original := Metadata{
		ContentType:   "handoff",
		ContentSchema: map[string]any{"required": []any{"title"}},
		RefMessages:   []string{"m-1", "m-2"},
		RefNodes:      []string{"n-1"},
	}
	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Metadata
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(original, decoded) {
		t.Fatalf("round trip: %#v != %#v", decoded, original)
	}
}
