package service

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	rulesync "github.com/chainreactors/cyber/exts/4zrulesync"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

func rulesSyncHarness(t *testing.T) (*Service, *AgentPool, *remoteAgent, chan *aop.Envelope) {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "rules-sync.db"), ScanSchema)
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

// The node receives the inner rules sync message untouched and its reply
// comes back unchanged.
func TestNodeRulesSyncForwardsAndReturnsTheNodeReply(t *testing.T) {
	service, pool, agent, sent := rulesSyncHarness(t)
	request := &rulesync.ProtocolMessage{Message: &rulesync.ProtocolMessage_Request{Request: &rulesync.Request{
		Message: &rulesync.Request_Query{Query: &rulesync.Query{}},
	}}}
	reply := &rulesync.ProtocolMessage{Message: &rulesync.ProtocolMessage_Reply{Reply: &rulesync.Reply{
		Node: "node-a", Digest: "abc", State: []byte(`{"brick":3}`),
	}}}
	type outcome struct {
		reply *rulesync.ProtocolMessage
		err   error
	}
	outcomes := make(chan outcome, 1)
	go func() {
		got, err := service.forwardNodeRulesSync(t.Context(), "node-a", request)
		outcomes <- outcome{got, err}
	}()
	var forwarded *aop.Envelope
	select {
	case forwarded = <-sent:
	case <-time.After(time.Second):
		t.Fatal("the rules sync request was not forwarded to the named node")
	}
	inner, err := aop.Unwrap(forwarded)
	if err != nil || !proto.Equal(inner, request) {
		t.Fatalf("node received wrong request: %v", err)
	}
	pool.handleAgentEnvelope(agent, aop.Reply(forwarded.Id, reply))
	got := <-outcomes
	if got.err != nil {
		t.Fatal(got.err)
	}
	if !proto.Equal(got.reply, reply) {
		t.Fatalf("reply=%v, want %v", got.reply, reply)
	}
}

// A node without the binding answers UNSUPPORTED_NAMESPACE; that is the
// node's verdict and must surface with the hub's text, not as a transport
// miss.
func TestAnOldNodeWithoutTheBindingAnswersUnsupported(t *testing.T) {
	service, pool, agent, sent := rulesSyncHarness(t)
	request := &rulesync.ProtocolMessage{Message: &rulesync.ProtocolMessage_Request{Request: &rulesync.Request{
		Message: &rulesync.Request_Query{Query: &rulesync.Query{}},
	}}}
	outcomes := make(chan error, 1)
	go func() {
		_, err := service.forwardNodeRulesSync(t.Context(), "node-a", request)
		outcomes <- err
	}()
	var forwarded *aop.Envelope
	select {
	case forwarded = <-sent:
	case <-time.After(time.Second):
		t.Fatal("the request was not forwarded")
	}
	pool.handleAgentEnvelope(agent, aop.Reply(forwarded.Id, aop.NewProtocolError("UNSUPPORTED_NAMESPACE", "unsupported AOP namespace")))
	err := <-outcomes
	if err == nil || !strings.Contains(err.Error(), "UNSUPPORTED_NAMESPACE") {
		t.Fatalf("error = %v, want the node's UNSUPPORTED_NAMESPACE verdict", err)
	}
}

// The application stream unwraps the 4zrcin.RulesSync sidecar, forwards the
// inner request, and returns the node's reply to the same connection.
func TestApplicationStreamRoutesRulesSyncEnvelope(t *testing.T) {
	profile, _, _ := newRecordingProfile(t)
	service := NewService(ServiceConfig{Profile: profile})
	defer service.Close(context.Background())
	pool := NewAgentPool(service.Hub(), nil)
	service.SetAgentPool(pool)
	agent, sent := newFakeAgent("node-a", 4)
	pool.register(agent)

	inner, err := anypb.New(&rulesync.ProtocolMessage{Message: &rulesync.ProtocolMessage_Request{Request: &rulesync.Request{
		Message: &rulesync.Request_Query{Query: &rulesync.Query{}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := payloads.RulesSyncPayload(payloads.RulesSync{Node: "node-a", Message: inner})
	if err != nil {
		t.Fatal(err)
	}
	envelope := &aop.Envelope{Id: "app-sync-1", Payload: payload}
	stream := &gatedApplicationStream{received: []*aop.Envelope{envelope}, release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- service.ServeApplication(t.Context(), stream) }()

	var forwarded *aop.Envelope
	select {
	case forwarded = <-sent:
	case <-time.After(time.Second):
		t.Fatal("node never received the forwarded rules sync request")
	}
	reply := &rulesync.ProtocolMessage{Message: &rulesync.ProtocolMessage_Reply{Reply: &rulesync.Reply{
		Node: "node-a", Digest: "d1", State: []byte(`{"brick":3}`), Complete: true,
	}}}
	pool.handleAgentEnvelope(agent, aop.Reply(forwarded.Id, reply))

	deadline := time.Now().Add(time.Second)
	for stream.replyCount() == 0 {
		if time.Now().After(deadline) {
			close(stream.release)
			t.Fatal("the control plane never received the node's reply")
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
	returned, err := aop.Unwrap(stream.sent[0])
	if err != nil || !proto.Equal(returned, reply) {
		t.Fatalf("control plane got wrong reply: %v", err)
	}
}

// A broken sidecar is refused before any node lookup, with INVALID_PAYLOAD.
func TestApplicationStreamRejectsMalformedRulesSync(t *testing.T) {
	profile, _, _ := newRecordingProfile(t)
	service := NewService(ServiceConfig{Profile: profile})
	defer service.Close(context.Background())
	broken := &anypb.Any{TypeUrl: payloads.RulesSyncExtensionURL, Value: []byte("{not json")}
	envelope := &aop.Envelope{Id: "app-sync-2", Payload: broken}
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
