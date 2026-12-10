package subagentops

// The namespace is exercised at the protocol boundary: the extension loads
// through the official composition (a namespaces registry point plus a
// provided sessionexec tool), the binding lands on a real NamespaceMux, and
// replies are captured from the dispatch's SendFunc. The session fixtures live
// in sessionexec's own tests; here the tool is a stub standing in for the live
// registry.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/agent/subagent/sessionexec"
	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/namespaces"
	"google.golang.org/protobuf/types/known/anypb"
)

type stubTool struct {
	instances []sessionexec.InstanceSnapshot
	stopped   [][]string
	stopErr   error
}

func (s *stubTool) Instances(parent string) []sessionexec.InstanceSnapshot { return s.instances }

func (s *stubTool) StopForSession(parent, id string) error {
	s.stopped = append(s.stopped, []string{parent, id})
	return s.stopErr
}

// dispatch sends one request through the extension's binding — contributed the
// official way, through a namespaces registry point — and returns the single
// reply envelope. The binding is built over the stub source; the Load-side
// borrow of the concrete sessionexec tool is exercised by the assembly tests.
func dispatch(t *testing.T, tool *stubTool, request *ProtocolMessage) *aop.Envelope {
	t.Helper()
	binding := aop.Binding{Prototype: &ProtocolMessage{}, Open: func() aop.NamespaceHandler { return protocolHandler(tool) }}
	registry := namespaces.New()
	contributor := extension.Func{LoadFunc: func(scope *extension.Scope) error {
		return extension.Add[aop.Binding](scope, binding)
	}}
	set, err := extension.New(registry, contributor)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	if err := set.Load(t.Context()); err != nil {
		t.Fatalf("load: %v", err)
	}
	t.Cleanup(func() { _ = set.Close(context.Background()) })

	mux := aop.NewNamespaceMux(t.Context())
	t.Cleanup(func() { _ = mux.Close(context.Background()) })
	if err := registry.Bind(mux); err != nil {
		t.Fatalf("bind: %v", err)
	}
	payload, err := anypb.New(request)
	if err != nil {
		t.Fatalf("wrap request: %v", err)
	}
	envelope := &aop.Envelope{Id: "req-1", Payload: payload}
	var replies []*aop.Envelope
	if _, err := mux.Dispatch(envelope, func(reply *aop.Envelope) error {
		replies = append(replies, reply)
		return nil
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if len(replies) != 1 {
		t.Fatalf("dispatch produced %d replies, want 1", len(replies))
	}
	return replies[0]
}

func replyOf(t *testing.T, envelope *aop.Envelope) *ProtocolMessage {
	t.Helper()
	if got := envelope.GetReplyTo(); got != "req-1" {
		t.Fatalf("reply to = %q, want req-1", got)
	}
	var message ProtocolMessage
	if err := envelope.Payload.UnmarshalTo(&message); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	return &message
}

// coreReplyOf decodes a reply that rides the core namespace (a ProtocolError).
func coreReplyOf(t *testing.T, envelope *aop.Envelope) *aop.ProtocolMessage {
	t.Helper()
	if got := envelope.GetReplyTo(); got != "req-1" {
		t.Fatalf("reply to = %q, want req-1", got)
	}
	var message aop.ProtocolMessage
	if err := envelope.Payload.UnmarshalTo(&message); err != nil {
		t.Fatalf("decode core reply: %v", err)
	}
	return &message
}

func snapshot(id string) sessionexec.InstanceSnapshot {
	return sessionexec.InstanceSnapshot{SessionID: id, Label: "worker", Type: "verify", Mode: "async", Status: sessionexec.InstanceStatusRunning}
}

func TestListRepliesWithScopedInstances(t *testing.T) {
	tool := &stubTool{instances: []sessionexec.InstanceSnapshot{snapshot("child-1")}}
	reply := dispatch(t, tool, &ProtocolMessage{Message: &ProtocolMessage_List{List: &ListRequest{SessionId: "parent-1"}}})
	instances := replyOf(t, reply).GetInstances()
	if instances == nil || len(instances.Instances) != 1 {
		t.Fatalf("reply = %v, want one instance", reply)
	}
	got := instances.Instances[0]
	if got.SessionId != "child-1" || got.Label != "worker" || got.Type != "verify" || got.Mode != "async" || got.Status != sessionexec.InstanceStatusRunning {
		t.Fatalf("instance = %+v, want the snapshot carried over", got)
	}
}

func TestKillRepliesAndCarriesSessionScope(t *testing.T) {
	tool := &stubTool{}
	reply := dispatch(t, tool, &ProtocolMessage{Message: &ProtocolMessage_Kill{Kill: &KillRequest{ParentSessionId: "parent-1", SessionId: "child-1"}}})
	if killed := replyOf(t, reply).GetKilled(); killed == nil || killed.SessionId != "child-1" {
		t.Fatalf("reply = %v, want killed child-1", reply)
	}
	if len(tool.stopped) != 1 || tool.stopped[0][0] != "parent-1" || tool.stopped[0][1] != "child-1" {
		t.Fatalf("stop calls = %v, want [parent-1 child-1]", tool.stopped)
	}
}

func TestKillFailureIsAProtocolErrorReply(t *testing.T) {
	tool := &stubTool{stopErr: errors.New(`subagent session "child-9" does not belong to session "parent-1"`)}
	reply := dispatch(t, tool, &ProtocolMessage{Message: &ProtocolMessage_Kill{Kill: &KillRequest{ParentSessionId: "parent-1", SessionId: "child-9"}}})
	// The refusal rides the core namespace as a ProtocolError, the shape every
	// namespace uses for a rejected request.
	core := coreReplyOf(t, reply)
	if core.GetProtocolError() == nil || core.GetProtocolError().Code != "SUBAGENT_OPS_REFUSED" {
		t.Fatalf("reply = %v, want a SUBAGENT_OPS_REFUSED ProtocolError", reply)
	}
}

func TestUnknownPayloadIsRefused(t *testing.T) {
	tool := &stubTool{}
	reply := dispatch(t, tool, &ProtocolMessage{})
	core := coreReplyOf(t, reply)
	if !strings.Contains(core.GetProtocolError().GetMessage(), "list or kill") {
		t.Fatalf("reply = %v, want an INVALID_ARGUMENT naming list or kill", reply)
	}
}
