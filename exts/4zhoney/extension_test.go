package honey

import (
	"context"
	"testing"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	toolpb "github.com/chainreactors/cyber/aop/tool"
	traffic "github.com/chainreactors/cyber/aop/traffic"
	coreevents "github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/telemetry"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// loadedStream builds the real extension seam: a shared event stream and the
// brick loaded against it, exactly as the composition installs it.
func loadedStream(t *testing.T) *coreevents.Stream {
	t.Helper()
	stream := coreevents.New()
	set, err := extension.New(
		extension.Provided[*coreevents.Stream](stream),
		extension.Provided[telemetry.Logger](telemetry.NopLogger()),
		New(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := set.Close(context.Background()); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return stream
}

// publish emits one event whose payload is value and returns the event an
// observer saw after decoration.
func publish(t *testing.T, stream *coreevents.Stream, value proto.Message) *aop.Event {
	t.Helper()
	encoded, err := anypb.New(value)
	if err != nil {
		t.Fatal(err)
	}
	var seen *aop.Event
	sub := stream.Observe(func(event *aop.Event) { seen = event })
	defer sub.Close(t.Context())
	stream.Publish(&aop.Event{SessionId: "s1", Payload: &aop.Event_Extension{Extension: encoded}})
	if seen == nil {
		t.Fatal("event was not observed")
	}
	return seen
}

func verdictOf(t *testing.T, event *aop.Event) (payloads.HoneypotVerdict, bool) {
	t.Helper()
	for _, ext := range event.GetExtensions() {
		if verdict, ok := payloads.ParseHoneypotVerdict(ext); ok {
			return verdict, true
		}
	}
	return payloads.HoneypotVerdict{}, false
}

// TestArtifactWithServerHeaderReportsVerdict pins the artifact path: a gogo
// service artifact whose HTTP Server header matches a signature gets one
// sidecar naming the target, the signature and the field that matched.
func TestArtifactWithServerHeaderReportsVerdict(t *testing.T) {
	stream := loadedStream(t)
	event := publish(t, stream, &toolpb.Artifact{
		Tool: "gogo", Kind: toolpb.ArtifactKindService, Target: "10.0.0.5:80",
		Data: []byte(`{"ip":"10.0.0.5","port":"80","protocol":"http","status":"200","title":"Home","midware":"Apache/2.2.22 (Ubuntu)"}`),
	})
	verdict, ok := verdictOf(t, event)
	if !ok {
		t.Fatal("no honeypot sidecar on the artifact event")
	}
	if verdict.Target != "10.0.0.5:80" || verdict.Tool != "gogo" || verdict.Score != 0.85 {
		t.Fatalf("verdict = %+v", verdict)
	}
	if len(verdict.Hits) != 1 || verdict.Hits[0].ID != "opencanary_default_http_server" || verdict.Hits[0].Name != "OpenCanary" {
		t.Fatalf("hits = %+v", verdict.Hits)
	}
	if len(verdict.Hits[0].Matches) != 1 || verdict.Hits[0].Matches[0].Field != "banner" ||
		verdict.Hits[0].Matches[0].Value != "Apache/2.2.22 (Ubuntu)" {
		t.Fatalf("matches = %+v", verdict.Hits[0].Matches)
	}
}

// TestFlowWithBodyReportsVerdict pins the HTTP-observation path: the captured
// response body carries a signature that no artifact field exposes.
func TestFlowWithBodyReportsVerdict(t *testing.T) {
	stream := loadedStream(t)
	event := publish(t, stream, &traffic.Flow{
		Request: &traffic.HttpRequest{Method: "GET", Url: "http://10.0.0.9:80/index.html"},
		Response: &traffic.HttpResponse{
			StatusCode: 200,
			Headers:    []*traffic.Header{{Name: "Content-Type", Value: "text/html"}},
			Body:       []byte(`<html><body>welcome to My Resource/ page</body></html>`),
		},
	})
	verdict, ok := verdictOf(t, event)
	if !ok {
		t.Fatal("no honeypot sidecar on the flow event")
	}
	if verdict.Target != "http://10.0.0.9:80/index.html" || verdict.Tool != "http" || verdict.Score != 0.9 {
		t.Fatalf("verdict = %+v", verdict)
	}
	if len(verdict.Hits) != 1 || verdict.Hits[0].ID != "glastopf_default_page" || verdict.Hits[0].Name != "Glastopf" {
		t.Fatalf("hits = %+v", verdict.Hits)
	}
	if verdict.Hits[0].Matches[0].Field != "http_body" {
		t.Fatalf("match = %+v", verdict.Hits[0].Matches[0])
	}
}

// TestFlowUsesServerHeaderAsBanner: the response Server header is the banner
// a flow offers, so an HTTP banner signature can hit from a captured exchange
// whose body says nothing.
func TestFlowUsesServerHeaderAsBanner(t *testing.T) {
	stream := loadedStream(t)
	event := publish(t, stream, &traffic.Flow{
		Request: &traffic.HttpRequest{Method: "GET", Url: "http://10.0.0.9/"},
		Response: &traffic.HttpResponse{
			StatusCode: 200,
			Headers:    []*traffic.Header{{Name: "server", Value: "Apache/2.2.22 (Ubuntu)"}},
		},
	})
	verdict, ok := verdictOf(t, event)
	if !ok || verdict.Score != 0.85 || verdict.Hits[0].ID != "opencanary_default_http_server" || verdict.Hits[0].Name != "OpenCanary" {
		t.Fatalf("verdict = %+v ok=%v", verdict, ok)
	}
	if verdict.Hits[0].Matches[0].Field != "banner" {
		t.Fatalf("match = %+v", verdict.Hits[0].Matches[0])
	}
}

// TestFlowUsesPortFromURL: a signature that requires a port must see the
// port the request went to.
func TestFlowUsesPortFromURL(t *testing.T) {
	stream := loadedStream(t)
	event := publish(t, stream, &traffic.Flow{
		Request:  &traffic.HttpRequest{Method: "GET", Url: "http://10.0.0.9:8080/"},
		Response: &traffic.HttpResponse{StatusCode: 200, Body: []byte(`<script src="/x.js"></script>`)},
	})
	verdict, ok := verdictOf(t, event)
	if !ok || verdict.Score != 0.85 || verdict.Hits[0].ID != "hfish_default_web_xjs" || verdict.Hits[0].Name != "HFish" {
		t.Fatalf("verdict = %+v ok=%v", verdict, ok)
	}
}

// TestNoEvaluableInputReportsNothing pins both halves of "do not fabricate":
// a target whose observed fields match no signature gets no sidecar, and a
// target with no usable field gets none either.
func TestNoEvaluableInputReportsNothing(t *testing.T) {
	stream := loadedStream(t)
	cases := map[string]proto.Message{
		"non-matching banner": &toolpb.Artifact{
			Tool: "gogo", Kind: toolpb.ArtifactKindService, Target: "10.0.0.5:22",
			Data: []byte(`{"ip":"10.0.0.5","port":"22","protocol":"ssh","title":"SSH-2.0-OpenS"}`),
		},
		"unknown tool": &toolpb.Artifact{
			Tool: "curl", Kind: toolpb.ArtifactKindWeb, Target: "http://10.0.0.5/",
			Data: []byte(`{"title":"My Resource/"}`),
		},
		"empty artifact": &toolpb.Artifact{Tool: "gogo", Kind: toolpb.ArtifactKindService, Target: "10.0.0.5:80"},
		"response-less flow": &traffic.Flow{
			Request: &traffic.HttpRequest{Method: "GET", Url: "http://10.0.0.5/"},
		},
		"unmatched flow": &traffic.Flow{
			Request:  &traffic.HttpRequest{Method: "GET", Url: "http://10.0.0.5/"},
			Response: &traffic.HttpResponse{StatusCode: 200, Body: []byte("ordinary page")},
		},
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			event := publish(t, stream, value)
			if verdict, ok := verdictOf(t, event); ok {
				t.Fatalf("unexpected sidecar: %+v", verdict)
			}
		})
	}
}

// TestSidecarDoesNotReplacePayload keeps the event's own payload intact: the
// sidecar is additive, not a replacement for the artifact or flow.
func TestSidecarDoesNotReplacePayload(t *testing.T) {
	stream := loadedStream(t)
	event := publish(t, stream, &toolpb.Artifact{
		Tool: "gogo", Kind: toolpb.ArtifactKindService, Target: "10.0.0.5:80",
		Data: []byte(`{"ip":"10.0.0.5","port":"80","protocol":"http","midware":"Apache/2.2.22 (Ubuntu)"}`),
	})
	if !event.GetExtension().MessageIs(new(toolpb.Artifact)) {
		t.Fatalf("payload changed: %T", event.GetExtension())
	}
	if _, ok := verdictOf(t, event); !ok {
		t.Fatal("sidecar missing")
	}
}
