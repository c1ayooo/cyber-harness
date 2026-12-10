package service

// The hub owns no subagent state: a subagent ops request must route to the
// session's node, carry the namespace message verbatim, and bring the node's
// reply back. The guardrail forward pins the same contract; this one pins it
// for the subagent ops namespace, including the failure paths an operator
// console renders — unknown session, session without a node, node offline.

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/chainreactors/cyber/aop"
	subagentops "github.com/chainreactors/cyber/exts/4zsubagentops"
	"google.golang.org/protobuf/proto"
)

func TestSubagentOpsRoutesToSessionNode(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "subagentops.db"), ScanSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service := NewService(ServiceConfig{Store: store})
	defer service.Close(t.Context())
	pool := NewAgentPool(service.Hub(), nil)
	service.SetAgentPool(pool)
	agent, sent := newFakeAgent("owner", 4)
	pool.register(agent)
	other, otherSent := newFakeAgent("other", 4)
	pool.register(other)
	session := createTestSession(t, service, "owner", "subagent-ops")

	request := &subagentops.ProtocolMessage{Message: &subagentops.ProtocolMessage_List{List: &subagentops.ListRequest{SessionId: session.Session.Id}}}
	result := make(chan *subagentops.ProtocolMessage, 1)
	failures := make(chan error, 1)
	go func() {
		response, err := service.forwardSubagentops(t.Context(), request)
		result <- response
		failures <- err
	}()
	var envelope *aop.Envelope
	select {
	case envelope = <-sent:
	case <-time.After(time.Second):
		t.Fatal("subagent ops queued behind running turn")
	}
	msg, err := aop.Unwrap(envelope)
	if err != nil || !proto.Equal(msg, proto.Message(request)) {
		t.Fatalf("forwarded wrong request: %v", err)
	}
	response := &subagentops.ProtocolMessage{Message: &subagentops.ProtocolMessage_Instances{Instances: &subagentops.ListResponse{}}}
	pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id, response))
	if got := <-result; !proto.Equal(got, proto.Message(response)) {
		t.Fatalf("response=%v", got)
	}
	if err := <-failures; err != nil {
		t.Fatal(err)
	}
	select {
	case <-otherSent:
		t.Fatal("request sent to another session's node")
	default:
	}

	// A kill names the parent session for routing and the child for the target;
	// both survive the forward.
	kill := &subagentops.ProtocolMessage{Message: &subagentops.ProtocolMessage_Kill{Kill: &subagentops.KillRequest{ParentSessionId: session.Session.Id, SessionId: "child-1"}}}
	go func() {
		_, _ = service.forwardSubagentops(t.Context(), kill)
	}()
	select {
	case envelope = <-sent:
	case <-time.After(time.Second):
		t.Fatal("kill request never forwarded")
	}
	forwarded, err := aop.Unwrap(envelope)
	if err != nil || !proto.Equal(forwarded, proto.Message(kill)) {
		t.Fatalf("forwarded wrong kill request: %v", err)
	}
	pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id, &subagentops.ProtocolMessage{Message: &subagentops.ProtocolMessage_Killed{Killed: &subagentops.KillResponse{SessionId: "child-1"}}}))
}

func TestSubagentOpsFailurePaths(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "subagentops.db"), ScanSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service := NewService(ServiceConfig{Store: store})
	defer service.Close(t.Context())
	pool := NewAgentPool(service.Hub(), nil)
	service.SetAgentPool(pool)

	if _, err := service.forwardSubagentops(t.Context(), &subagentops.ProtocolMessage{Message: &subagentops.ProtocolMessage_List{List: &subagentops.ListRequest{SessionId: ""}}}); err == nil {
		t.Fatal("a request without a session must be refused")
	}
	if _, err := service.forwardSubagentops(t.Context(), &subagentops.ProtocolMessage{Message: &subagentops.ProtocolMessage_List{List: &subagentops.ListRequest{SessionId: "absent"}}}); err == nil {
		t.Fatal("unknown session accepted")
	}
	session := createTestSession(t, service, "nobody", "subagent-ops")
	// No agent pool entry: the node is offline and the answer says so, never an
	// empty success.
	if _, err := service.forwardSubagentops(t.Context(), &subagentops.ProtocolMessage{Message: &subagentops.ProtocolMessage_List{List: &subagentops.ListRequest{SessionId: session.Session.Id}}}); err == nil {
		t.Fatal("offline node answered")
	}
}
