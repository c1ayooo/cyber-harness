package service

// 4z fork: the subagent ops namespace rides the application endpoint the same
// way guardrail's does — the hub owns no subagent state, so the request names
// a session, the hub resolves the node that owns it, and the node's live
// registry answers. The kill carries the parent session id for exactly this
// resolution; the child id is only meaningful on the node.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	subagentops "github.com/chainreactors/cyber/exts/4zsubagentops"
	protobuf "google.golang.org/protobuf/proto"
)

// subagentOpsSessionID is the session that routes the request: the parent for
// both a list and a kill (the kill's child id is the target, not the route).
func subagentOpsSessionID(request *subagentops.ProtocolMessage) string {
	if kill := request.GetKill(); kill != nil {
		return kill.GetParentSessionId()
	}
	if list := request.GetList(); list != nil {
		return list.GetSessionId()
	}
	return ""
}

// handleSubagentops wraps forwardSubagentops in the application endpoint's
// per-connection dispatch shape: one worker per request, drained with the
// connection, failures answered as namespace errors.
func (s *Service) handleSubagentops(ctx context.Context, workers *sync.WaitGroup, send func(replyTo, cursor string, message protobuf.Message) error, fail func(replyTo, code string, failure error)) aop.NamespaceHandler {
	return func(_ context.Context, envelope *aop.Envelope, message protobuf.Message, _ aop.SendFunc) error {
		value, ok := message.(*subagentops.ProtocolMessage)
		if !ok {
			return fmt.Errorf("unexpected subagent ops message")
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			result, err := s.forwardSubagentops(ctx, value)
			if err != nil {
				fail(envelope.GetId(), "SUBAGENT_OPS_FAILED", err)
				return
			}
			_ = send(envelope.GetId(), "", result)
		}()
		return nil
	}
}

// forwardSubagentops routes one control-plane request to the node that owns
// the session and waits for the node's reply. Node resolution and the reply
// plumbing mirror forwardGuardrail; only the timeout differs, because a list
// answers from memory and a kill cancels in place.
func (s *Service) forwardSubagentops(ctx context.Context, request *subagentops.ProtocolMessage) (*subagentops.ProtocolMessage, error) {
	sessionID := strings.TrimSpace(subagentOpsSessionID(request))
	if sessionID == "" {
		return nil, fmt.Errorf("session_id is required")
	}
	session, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session not found")
	}
	if s.agents == nil {
		return nil, fmt.Errorf("agent pool unavailable")
	}
	nodeID := session.GetSession().GetNodeId()
	if nodeID == "" {
		return nil, fmt.Errorf("session has no assigned node")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	id := aop.EnvelopeID()
	result, err := s.agents.dispatchMessage(nodeID, id, protobuf.Clone(request))
	if err != nil {
		return nil, err
	}
	// Drop only the transport waiter on cancellation; the node answers the
	// request itself.
	defer func() {
		if agent := s.agents.get(nodeID); agent != nil {
			agent.dropTask(id)
		}
	}()
	select {
	case reply, ok := <-result:
		if !ok {
			return nil, errors.New("agent disconnected during subagent ops request")
		}
		if failure := taskError(reply); failure != nil {
			return nil, errors.New(failure.Message)
		}
		response, _ := reply.(*subagentops.ProtocolMessage)
		if response == nil {
			return nil, errors.New("missing subagent ops response")
		}
		return response, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
