package service

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	trafficpb "github.com/chainreactors/cyber/aop/traffic"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

func nodeTrafficHarness(t *testing.T) (*Service, *AgentPool, *remoteAgent, chan *aop.Envelope) {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "traffic-forward.db"), ScanSchema)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(ServiceConfig{Store: store})
	t.Cleanup(func() { service.Close(context.Background()) })
	pool := NewAgentPool(service.Hub(), nil)
	service.SetAgentPool(pool)
	agent, sent := newFakeAgent("node-a", 4)
	pool.register(agent)
	return service, pool, agent, sent
}

// TestNodeTrafficForwardsRequestAndReturnsNativeState covers both native
// request shapes: the node receives the untouched traffic message and the
// caller receives the node's native reply, whatever it is.
func TestNodeTrafficForwardsRequestAndReturnsNativeState(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request *trafficpb.ProtocolMessage
		reply   *trafficpb.ProtocolMessage
	}{
		{
			name: "configure",
			request: &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_Configure{Configure: &trafficpb.Configure{
				Routing: &trafficpb.RoutingConfig{Mode: trafficpb.RoutingMode_ROUTING_MODE_PROXY, Url: "http://127.0.0.1:7890"},
			}}},
			reply: &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_State{State: &trafficpb.State{
				Routing: &trafficpb.RoutingState{EgressUrl: "http://127.0.0.1:7890", ActiveNode: "hk-1"},
			}}},
		},
		{
			name:    "query",
			request: &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_Query{Query: &trafficpb.Query{State: true}}},
			reply: &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_State{State: &trafficpb.State{
				Routing: &trafficpb.RoutingState{EgressUrl: ""},
			}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, pool, agent, sent := nodeTrafficHarness(t)
			type outcome struct {
				reply *trafficpb.ProtocolMessage
				err   error
			}
			outcomes := make(chan outcome, 1)
			go func() {
				reply, err := service.forwardNodeTraffic(t.Context(), "node-a", tc.request)
				outcomes <- outcome{reply, err}
			}()
			var envelope *aop.Envelope
			select {
			case envelope = <-sent:
			case <-time.After(time.Second):
				t.Fatal("traffic request was not forwarded to the named node")
			}
			forwarded, err := aop.Unwrap(envelope)
			if err != nil || !proto.Equal(forwarded, tc.request) {
				t.Fatalf("node received wrong request: %v", err)
			}
			pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id, tc.reply))
			got := <-outcomes
			if got.err != nil {
				t.Fatal(got.err)
			}
			if !proto.Equal(got.reply, tc.reply) {
				t.Fatalf("reply=%v, want %v", got.reply, tc.reply)
			}
		})
	}
}

// TestNodeTrafficErrorsAreDistinguishableAndHubSurvives covers the three
// failure shapes the control plane must tell apart, then proves the Hub keeps
// serving after each of them.
func TestNodeTrafficErrorsAreDistinguishableAndHubSurvives(t *testing.T) {
	service, pool, agent, sent := nodeTrafficHarness(t)
	request := &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_Query{Query: &trafficpb.Query{State: true}}}

	if _, err := service.forwardNodeTraffic(t.Context(), "", request); err == nil || !strings.Contains(err.Error(), "node id is required") {
		t.Fatalf("missing node error = %v", err)
	}
	if _, err := service.forwardNodeTraffic(t.Context(), "absent", request); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("offline node error = %v", err)
	}

	type outcome struct {
		reply *trafficpb.ProtocolMessage
		err   error
	}
	outcomes := make(chan outcome, 1)
	go func() {
		reply, err := service.forwardNodeTraffic(t.Context(), "node-a", request)
		outcomes <- outcome{reply, err}
	}()
	var envelope *aop.Envelope
	select {
	case envelope = <-sent:
	case <-time.After(time.Second):
		t.Fatal("traffic request was not forwarded")
	}
	failure := &aop.ProtocolMessage{Message: &aop.ProtocolMessage_ProtocolError{ProtocolError: &aop.ProtocolError{Code: "ROUTING_FAILED", Message: "subscription unreachable"}}}
	pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id, failure))
	got := <-outcomes
	if got.err == nil || got.err.Error() != "subscription unreachable" {
		t.Fatalf("node error = %v, want the engine's original text", got.err)
	}

	// The pool still serves after the failures above.
	agent2, sent2 := newFakeAgent("node-b", 4)
	pool.register(agent2)
	done := make(chan error, 1)
	go func() {
		_, err := service.forwardNodeTraffic(t.Context(), "node-b", request)
		done <- err
	}()
	select {
	case envelope = <-sent2:
	case <-time.After(time.Second):
		t.Fatal("hub stopped forwarding after failures")
	}
	pool.handleAgentEnvelope(agent2, aop.Reply(envelope.Id, &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_State{State: &trafficpb.State{}}}))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestNodeTrafficCancellationDropsOnlyTheTransportWaiter mirrors the guardrail
// contract: the caller's cancellation must not submit anything else to the node.
func TestNodeTrafficCancellationDropsOnlyTheTransportWaiter(t *testing.T) {
	service, _, agent, sent := nodeTrafficHarness(t)
	request := &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_Query{Query: &trafficpb.Query{State: true}}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := service.forwardNodeTraffic(ctx, "node-a", request)
		done <- err
	}()
	envelope := <-sent
	cancel()
	if err := <-done; err == nil {
		t.Fatal("canceled traffic request returned nil error")
	}
	agent.mu.Lock()
	_, exists := agent.tasks[envelope.Id]
	agent.mu.Unlock()
	if exists {
		t.Fatal("canceled transport waiter retained")
	}
	select {
	case <-sent:
		t.Fatal("cancellation submitted a second message")
	default:
	}
}

// gatedApplicationStream serves its queued envelopes, then blocks until the
// test releases it — a real connection would block in Recv instead of ending
// the dispatch loop while a forwarded request is still in flight.
type gatedApplicationStream struct {
	mu       sync.Mutex
	received []*aop.Envelope
	sent     []*aop.Envelope
	release  chan struct{}
}

func (s *gatedApplicationStream) Recv() (*aop.Envelope, error) {
	s.mu.Lock()
	if len(s.received) > 0 {
		envelope := s.received[0]
		s.received = s.received[1:]
		s.mu.Unlock()
		return envelope, nil
	}
	s.mu.Unlock()
	<-s.release
	return nil, io.EOF
}

func (s *gatedApplicationStream) Send(envelope *aop.Envelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, envelope)
	return nil
}

func (s *gatedApplicationStream) replyCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

// TestApplicationStreamRoutesNodeRoutingEnvelope drives the real application
// dispatch: a NodeRouting sidecar payload goes to the named node's native
// traffic namespace and the native State comes back to the same connection.
func TestApplicationStreamRoutesNodeRoutingEnvelope(t *testing.T) {
	profile, _, _ := newRecordingProfile(t)
	service := NewService(ServiceConfig{Profile: profile})
	defer service.Close(context.Background())
	pool := NewAgentPool(service.Hub(), nil)
	service.SetAgentPool(pool)
	agent, sent := newFakeAgent("node-a", 4)
	pool.register(agent)

	inner, err := anypb.New(&trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_Query{Query: &trafficpb.Query{State: true}}})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := payloads.NodeRoutingPayload(payloads.NodeRouting{Node: "node-a", Message: inner})
	if err != nil {
		t.Fatal(err)
	}
	// The sidecar IS the envelope payload (JSON-in-Any); Wrap would nest a
	// second Any around it, so the envelope is built directly.
	envelope := &aop.Envelope{Id: "app-req-1", Payload: payload}
	stream := &gatedApplicationStream{received: []*aop.Envelope{envelope}, release: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- service.ServeApplication(t.Context(), stream)
	}()

	var forwarded *aop.Envelope
	select {
	case forwarded = <-sent:
	case <-time.After(time.Second):
		t.Fatal("node never received the forwarded traffic request")
	}
	state := &trafficpb.ProtocolMessage{Message: &trafficpb.ProtocolMessage_State{State: &trafficpb.State{
		Routing: &trafficpb.RoutingState{EgressUrl: "http://127.0.0.1:7890"},
	}}}
	pool.handleAgentEnvelope(agent, aop.Reply(forwarded.Id, state))

	deadline := time.Now().Add(time.Second)
	for stream.replyCount() == 0 {
		if time.Now().After(deadline) {
			close(stream.release)
			t.Fatal("control plane never received the node's state")
		}
		time.Sleep(time.Millisecond)
	}
	close(stream.release)

	select {
	case err := <-done:
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("application connection did not finish")
	}
	if stream.replyCount() != 1 {
		t.Fatalf("application replies = %d, want 1", stream.replyCount())
	}
	reply := stream.sent[0]
	if reply.GetReplyTo() != "app-req-1" {
		t.Fatalf("reply_to=%q, want app-req-1", reply.GetReplyTo())
	}
	returned, err := aop.Unwrap(reply)
	if err != nil || !proto.Equal(returned, state) {
		t.Fatalf("control plane got wrong reply: %v", err)
	}
}

// TestApplicationStreamRejectsMalformedNodeRouting keeps a broken sidecar from
// reaching a node: the connection gets one INVALID_PAYLOAD reply and the mux
// stays out of the way.
func TestApplicationStreamRejectsMalformedNodeRouting(t *testing.T) {
	profile, _, _ := newRecordingProfile(t)
	service := NewService(ServiceConfig{Profile: profile})
	defer service.Close(context.Background())
	_, sent := newFakeAgent("node-a", 4)
	// No pool registered on purpose: a malformed payload must fail before any
	// node lookup.
	_ = sent

	broken := &anypb.Any{TypeUrl: payloads.NodeRoutingExtensionURL, Value: []byte("{not json")}
	envelope := &aop.Envelope{Id: "app-req-2", Payload: broken}
	stream := &applicationTestStream{received: []*aop.Envelope{envelope}}
	if err := service.ServeApplication(t.Context(), stream); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if len(stream.sent) != 1 {
		t.Fatalf("application replies = %d, want 1", len(stream.sent))
	}
	returned, err := aop.Unwrap(stream.sent[0])
	if err != nil {
		t.Fatal(err)
	}
	protocolError, ok := returned.(*aop.ProtocolMessage)
	if !ok || protocolError.GetProtocolError() == nil {
		t.Fatalf("reply=%v, want a ProtocolError", returned)
	}
	if code := protocolError.GetProtocolError().GetCode(); code != "INVALID_PAYLOAD" {
		t.Fatalf("error code=%q, want INVALID_PAYLOAD", code)
	}
}
