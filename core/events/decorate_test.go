package events_test

import (
	"testing"

	aop "github.com/chainreactors/cyber/aop"
	coreevents "github.com/chainreactors/cyber/core/events"
	"google.golang.org/protobuf/types/known/anypb"
)

// TestDecoratorRunsBeforeObservers pins the fork seam the honeypot brick
// borrows: a decorator may attach a sidecar to an event, and every observer
// sees the decorated event after it was stamped.
func TestDecoratorRunsBeforeObservers(t *testing.T) {
	stream := coreevents.New()
	sidecar := &anypb.Any{TypeUrl: "type.googleapis.com/test.Sidecar", Value: []byte(`{}`)}
	stream.SetDecorator(func(event *aop.Event) {
		event.Extensions = append(event.Extensions, sidecar)
	})
	defer stream.SetDecorator(nil)

	var seen *aop.Event
	sub := stream.Observe(func(event *aop.Event) { seen = event })
	defer sub.Close(t.Context())

	stream.Publish(&aop.Event{SessionId: "s1"})
	if seen == nil {
		t.Fatal("observer did not run")
	}
	if seen.GetId() == "" || seen.GetSeq() == 0 {
		t.Fatalf("decorator ran before stamping: id=%q seq=%d", seen.GetId(), seen.GetSeq())
	}
	if len(seen.Extensions) != 1 || seen.Extensions[0].GetTypeUrl() != sidecar.GetTypeUrl() {
		t.Fatalf("observer did not see the decorated sidecar: %+v", seen.Extensions)
	}
}

func TestDecoratorRemovalStopsDecoration(t *testing.T) {
	stream := coreevents.New()
	stream.SetDecorator(func(event *aop.Event) {
		event.Extensions = append(event.Extensions, &anypb.Any{TypeUrl: "type.googleapis.com/test.Sidecar"})
	})
	stream.SetDecorator(nil)

	var seen *aop.Event
	sub := stream.Observe(func(event *aop.Event) { seen = event })
	defer sub.Close(t.Context())

	stream.Publish(&aop.Event{SessionId: "s1"})
	if seen == nil || len(seen.Extensions) != 0 {
		t.Fatalf("decorator still ran after removal: %+v", seen)
	}
}

// TestDecoratorNilIsInert: a nil registration (and a removed one) must leave
// publication exactly as upstream.
func TestDecoratorNilIsInert(t *testing.T) {
	stream := coreevents.New()
	stream.SetDecorator(nil)
	var seen *aop.Event
	sub := stream.Observe(func(event *aop.Event) { seen = event })
	defer sub.Close(t.Context())
	stream.Publish(&aop.Event{SessionId: "s1"})
	if seen == nil || len(seen.Extensions) != 0 {
		t.Fatalf("nil decorator changed the event: %+v", seen)
	}
}

// TestDecoratorReplacementUsesLatest: the stream owns one slot, so a later
// registration replaces the earlier one; the earlier owner's removal is not
// exercised because every brick closes before the stream.
func TestDecoratorReplacementUsesLatest(t *testing.T) {
	stream := coreevents.New()
	stream.SetDecorator(func(event *aop.Event) {
		event.Extensions = append(event.Extensions, &anypb.Any{TypeUrl: "type.googleapis.com/test.First"})
	})
	stream.SetDecorator(func(event *aop.Event) {
		event.Extensions = append(event.Extensions, &anypb.Any{TypeUrl: "type.googleapis.com/test.Second"})
	})
	defer stream.SetDecorator(nil)

	var seen *aop.Event
	sub := stream.Observe(func(event *aop.Event) { seen = event })
	defer sub.Close(t.Context())
	stream.Publish(&aop.Event{SessionId: "s1"})
	if seen == nil || len(seen.Extensions) != 1 || seen.Extensions[0].GetTypeUrl() != "type.googleapis.com/test.Second" {
		t.Fatalf("latest decorator did not win: %+v", seen)
	}
}
