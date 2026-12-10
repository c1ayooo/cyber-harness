package payloads

import (
	"testing"

	"google.golang.org/protobuf/types/known/anypb"
)

func TestHoneypotVerdictRoundTrip(t *testing.T) {
	want := HoneypotVerdict{
		Target: "10.0.0.5:8080",
		Tool:   "gogo",
		Score:  0.85,
		Hits: []HoneypotHit{{
			ID: "opencanary_default_http_server", Name: "OpenCanary", Confidence: 0.85,
			Matches: []HoneypotMatch{{Field: "banner", Pattern: "Apache/2.2.22 (Ubuntu)", Value: "Apache/2.2.22 (Ubuntu)"}},
		}},
	}
	ext := HoneypotVerdictExtension(want)
	if ext == nil || ext.GetTypeUrl() != HoneypotVerdictExtensionURL {
		t.Fatalf("extension = %+v", ext)
	}
	got, ok := ParseHoneypotVerdict(ext)
	if !ok {
		t.Fatal("parse rejected its own encoding")
	}
	if got.Target != want.Target || got.Tool != want.Tool || got.Score != want.Score {
		t.Fatalf("round trip = %+v", got)
	}
	if len(got.Hits) != 1 || got.Hits[0].ID != want.Hits[0].ID || len(got.Hits[0].Matches) != 1 {
		t.Fatalf("hits = %+v", got.Hits)
	}
}

func TestParseHoneypotVerdictRejectsInvalid(t *testing.T) {
	cases := map[string]*anypb.Any{
		"nil":       nil,
		"foreign":   {TypeUrl: "type.googleapis.com/4zrcin.TrafficVerdict", Value: []byte(`{"action":"record"}`)},
		"empty":     {TypeUrl: HoneypotVerdictExtensionURL, Value: []byte(`{}`)},
		"bad json":  {TypeUrl: HoneypotVerdictExtensionURL, Value: []byte(`{`)},
		"no target": {TypeUrl: HoneypotVerdictExtensionURL, Value: []byte(`{"score":0.9,"hits":[{"id":"x"}]}`)},
		"no hits":   {TypeUrl: HoneypotVerdictExtensionURL, Value: []byte(`{"target":"1.2.3.4:22","score":0.9}`)},
	}
	for name, ext := range cases {
		t.Run(name, func(t *testing.T) {
			if _, ok := ParseHoneypotVerdict(ext); ok {
				t.Fatal("invalid sidecar accepted")
			}
		})
	}
}
