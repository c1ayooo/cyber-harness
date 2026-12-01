package assembly

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent/provider"
	agentsession "github.com/chainreactors/cyber/agent/session"
	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/types"
)

// recapProbeProvider answers the recap worker's summary call. Nothing else in
// this test profile asks the model.
type recapProbeProvider struct{ calls atomic.Int32 }

func (*recapProbeProvider) Name() string { return "recap-probe" }

func (p *recapProbeProvider) ChatCompletion(context.Context, *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
	p.calls.Add(1)
	return &provider.ChatCompletionResponse{Choices: []provider.Choice{{Message: provider.TextMessage("assistant", "Checked the turn.")}}}, nil
}

// publishFinishedTurn feeds the profile's own event stream a complete root
// turn. The recap worker observes the same stream it would see from a real
// session.
func publishFinishedTurn(stream *events.Stream, session, turn string) {
	stream.Publish(&aop.Event{SessionId: session, Payload: &aop.Event_SessionStarted{SessionStarted: &aop.SessionStarted{}}})
	stream.Publish(&aop.Event{SessionId: session, TurnId: turn, Payload: &aop.Event_TurnStarted{TurnStarted: &aop.TurnStarted{}}})
	stream.Publish(&aop.Event{SessionId: session, TurnId: turn, Payload: &aop.Event_Message{Message: provider.TextMessage("user", "check the fixture")}})
	stream.Publish(&aop.Event{SessionId: session, TurnId: turn, Payload: &aop.Event_Message{Message: provider.TextMessage("assistant", "checked the fixture")}})
	stream.Publish(&aop.Event{SessionId: session, TurnId: turn, Payload: &aop.Event_TurnEnded{TurnEnded: &aop.TurnEnded{StopReason: "completed"}}})
}

// The old guard pinned that the scan never links the recap package. The switch
// makes that the wrong contract: off must assemble no worker (no model call, no
// event), on must publish exactly the display-only summary after a finished
// turn. See FORK.md patch 16.
func TestRecapProfileFollowsTheSwitch(t *testing.T) {
	for _, test := range []struct {
		name    string
		enabled bool
		want    bool
	}{
		{name: "enabled assembles the worker", enabled: true, want: true},
		{name: "disabled assembles nothing", enabled: false, want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := minimalConfig(&agentsession.Config{})
			config.Base.Recap = test.enabled
			profile, err := buildCyberScanProfile(config)
			if err != nil {
				t.Fatal(err)
			}
			if err := profile.Load(t.Context()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := profile.Close(ctx); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			providers, err := profile.Providers()
			if err != nil {
				t.Fatal(err)
			}
			probe := &recapProbeProvider{}
			providers.Set(probe, provider.ProviderConfig{Model: "recap-probe"})
			stream, err := profile.Events()
			if err != nil {
				t.Fatal(err)
			}
			recaps := make(chan *aop.Event, 4)
			sub := stream.Observe(func(event *aop.Event) {
				if event.Emitter == "recap" {
					recaps <- event
				}
			})
			t.Cleanup(sub.Cancel)

			publishFinishedTurn(stream, "recap-session", "recap-turn")

			if test.want {
				select {
				case event := <-recaps:
					var text types.Recap
					if event.GetExtension() == nil || event.GetExtension().UnmarshalTo(&text) != nil || text.Text == "" {
						t.Fatalf("recap event is not a display-only recap: %v", event)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("enabled recap worker published no summary")
				}
				if calls := probe.calls.Load(); calls != 1 {
					t.Fatalf("model calls = %d, want 1", calls)
				}
				return
			}
			// An assembled worker drains the queued turn in its own goroutine
			// well inside this window; absence of the event and of the model
			// call is the only observable "no worker" without inspecting the
			// graph.
			select {
			case <-recaps:
				t.Fatal("recap worker was assembled with recap.enabled=false")
			case <-time.After(500 * time.Millisecond):
			}
			if calls := probe.calls.Load(); calls != 0 {
				t.Fatalf("disabled recap made %d model calls", calls)
			}
		})
	}
}
