package api

import (
	"context"
	"database/sql"
	"testing"

	aop "github.com/chainreactors/cyber/aop"
	types "github.com/chainreactors/cyber/core/types"
	scanpb "github.com/chainreactors/cyber/pkg/web/scan"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestRunTurnContinueSessionUsesRuntimeWithoutRepublishingInput(t *testing.T) {
	store := &sessionTestStore{session: &types.SessionRecord{
		Session:   &aop.Session{Id: "session-1", NodeId: "agent-1", State: SessionStateOpen},
		CreatedAt: timestamppb.Now(),
		UpdatedAt: timestamppb.Now(),
	}}
	runtime := &sessionTestRuntime{connected: true}
	sessions := NewSessions(store, runtime, func() string { return "generated" })

	response, err := sessions.RunTurn(context.Background(), "request-1", &aop.RunTurnRequest{
		SessionId:       "session-1",
		TurnId:          "turn-1",
		ContinueSession: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.GetAccepted().GetTurnId() != "turn-1" {
		t.Fatalf("RunTurn response = %v", response)
	}
	if runtime.started == nil || runtime.started.Input == nil {
		t.Fatal("runtime did not receive a normalized continuation request")
	}
	if runtime.published != 0 {
		t.Fatalf("continuation republished %d user messages", runtime.published)
	}
}

type sessionTestStore struct {
	session   *types.SessionRecord
	childNode string
	childOK   bool
	childErr  error
}

// ChildSessionNode lets the close tests model a delegated session the hub only
// knows from its archived events; stores that do not implement it keep the
// ordinary NOT_FOUND answer.
func (s *sessionTestStore) ChildSessionNode(context.Context, string) (string, bool, error) {
	return s.childNode, s.childOK, s.childErr
}

func (*sessionTestStore) LoadAOPRequest(context.Context, string, string, []byte, proto.Message) (bool, bool, error) {
	return false, false, nil
}

func (*sessionTestStore) SaveAOPRequest(context.Context, string, string, []byte, proto.Message) error {
	return nil
}

func (s *sessionTestStore) ListSessionPage(context.Context, int, int, *types.ListSessionsRequest) ([]*types.SessionRecord, bool, error) {
	if s.session == nil {
		return nil, false, nil
	}
	return []*types.SessionRecord{proto.Clone(s.session).(*types.SessionRecord)}, false, nil
}

func (s *sessionTestStore) GetSession(context.Context, string) (*types.SessionRecord, error) {
	if s.session == nil {
		return nil, sql.ErrNoRows
	}
	return proto.Clone(s.session).(*types.SessionRecord), nil
}

func (s *sessionTestStore) CreateSession(_ context.Context, session *types.SessionRecord) error {
	s.session = proto.Clone(session).(*types.SessionRecord)
	return nil
}

func (s *sessionTestStore) UpdateSession(_ context.Context, session *types.SessionRecord) error {
	s.session = proto.Clone(session).(*types.SessionRecord)
	return nil
}

func (s *sessionTestStore) DeleteSession(context.Context, string) error {
	s.session = nil
	return nil
}

func (*sessionTestStore) LinkScanToSession(context.Context, string, string) error { return nil }

func (*sessionTestStore) ListAOPEventsAfter(context.Context, string, int64, int) ([]*aop.EventDelivery, int64, error) {
	return nil, 0, nil
}

type sessionTestRuntime struct {
	connected bool
	started   *aop.RunTurnRequest
	published int

	closeNode      string
	closeCalls     int
	closeConnected bool
}

func (r *sessionTestRuntime) AgentInfo(string) (string, bool) { return "agent", r.connected }
func (*sessionTestRuntime) GetScan(context.Context, string) (*scanpb.Scan, error) {
	return nil, sql.ErrNoRows
}
func (*sessionTestRuntime) OpenAgentSession(context.Context, string, *aop.OpenSessionRequest) error {
	return nil
}
func (r *sessionTestRuntime) CloseAgentSession(_ context.Context, _ string, nodeID string, _ *aop.CloseSessionRequest) (bool, error) {
	r.closeNode = nodeID
	r.closeCalls++
	return r.closeConnected, nil
}
func (r *sessionTestRuntime) StartAgentTurn(_ string, request *aop.RunTurnRequest) {
	r.started = proto.Clone(request).(*aop.RunTurnRequest)
}
func (*sessionTestRuntime) CancelTurn(context.Context, string, string) error  { return nil }
func (r *sessionTestRuntime) PublishUserMessage(string, string, *aop.Message) { r.published++ }
func (*sessionTestRuntime) BroadcastAOPEvent(string, *aop.Event)              {}
func (*sessionTestRuntime) SubscribeSessionEvents(string) (<-chan *aop.EventDelivery, func()) {
	ch := make(chan *aop.EventDelivery)
	return ch, func() { close(ch) }
}
func (*sessionTestRuntime) DeleteSession(context.Context, string) error { return nil }
func (*sessionTestRuntime) SessionMenu(string) []*types.CommandSpec     { return nil }

func TestUpdateSessionMetadataWorksOfflineWithoutChangingLifecycle(t *testing.T) {
	store := &sessionTestStore{session: &types.SessionRecord{Session: &aop.Session{Id: "session-1", NodeId: "offline-node", State: SessionStateOpen}}}
	service := NewSessions(store, nil, nil)
	response, err := service.UpdateSession(t.Context(), &types.UpdateSessionRequest{RequestId: "rename-1", SessionId: "session-1", Title: proto.String("  Review scan  "), Archived: proto.Bool(true)})
	if err != nil {
		t.Fatal(err)
	}
	got := response.GetAccepted()
	if got.GetSession().GetTitle() != "Review scan" || !got.Archived || got.Session.State != SessionStateOpen || got.Session.NodeId != "offline-node" {
		t.Fatalf("metadata update changed session semantics: %v", got)
	}
	_, err = service.UpdateSession(t.Context(), &types.UpdateSessionRequest{RequestId: "restore-1", SessionId: "session-1", Archived: proto.Bool(false)})
	if err != nil || store.session.Archived {
		t.Fatalf("restore: %v", err)
	}
}

// A parked run's background children are real agent sessions, but the hub has
// no chat_sessions row for them (the native subagent tool creates them inside
// the agent). Closing such an id by row lookup answered NOT_FOUND and never
// told the node, so the delegation kept running after the parent settled
// (Saker r_ubdgfto). The archived child route names the node, and the close
// must be dispatched there.
func TestCloseSessionDispatchesArchivedChildSessionToItsNode(t *testing.T) {
	store := &sessionTestStore{childNode: "scan-node-1", childOK: true}
	runtime := &sessionTestRuntime{closeConnected: true}
	sessions := NewSessions(store, runtime, nil)

	response, err := sessions.CloseSession(context.Background(), "close-child-1", &aop.CloseSessionRequest{
		SessionId: "child-1", Reason: "parked",
	})
	if err != nil {
		t.Fatalf("close child session: %v", err)
	}
	if runtime.closeCalls != 1 || runtime.closeNode != "scan-node-1" {
		t.Fatalf("close dispatch = %d call(s) to %q, want one to scan-node-1", runtime.closeCalls, runtime.closeNode)
	}
	accepted := response.GetAccepted()
	if accepted == nil || accepted.GetId() != "child-1" || accepted.GetNodeId() != "scan-node-1" || accepted.GetState() != SessionStateClosed {
		t.Fatalf("close response = %+v", response)
	}
}

// An id the store cannot route stays NOT_FOUND; the child fallback must not
// turn every unknown session into a node broadcast.
func TestCloseSessionUnknownIdStaysNotFound(t *testing.T) {
	store := &sessionTestStore{}
	runtime := &sessionTestRuntime{closeConnected: true}
	sessions := NewSessions(store, runtime, nil)

	response, err := sessions.CloseSession(context.Background(), "close-unknown-1", &aop.CloseSessionRequest{SessionId: "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if rejected := response.GetRejected(); rejected == nil || rejected.GetCode() != "NOT_FOUND" {
		t.Fatalf("close response = %+v, want NOT_FOUND", response)
	}
	if runtime.closeCalls != 0 {
		t.Fatalf("unknown session reached the node %d time(s)", runtime.closeCalls)
	}
}
