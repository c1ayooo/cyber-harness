package service

// 4z fork: the rules sync namespace is node-directed like NodeRouting. The
// envelope cannot name a node and the rules sync message has no node field, so
// the control plane wraps both in the 4zrcin.RulesSync sidecar; this file
// unwraps it, forwards the inner message to the named node, and hands the
// node's reply back to the asking connection.

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	rulesync "github.com/chainreactors/cyber/exts/4zrulesync"
	protobuf "google.golang.org/protobuf/proto"
)

// nodeRulesSyncTimeout bounds one node-directed rules sync request. The body
// carries rule bytes (a push may be several MiB), so it does not share the
// 30-second budget the proxy subscription calls need.
const nodeRulesSyncTimeout = 2 * time.Minute

// forwardNodeRulesSync sends one rules sync message to a named node and
// returns the node's reply unchanged.
func (s *Service) forwardNodeRulesSync(ctx context.Context, nodeID string, request *rulesync.ProtocolMessage) (*rulesync.ProtocolMessage, error) {
	if nodeID == "" {
		return nil, fmt.Errorf("node id is required")
	}
	if request == nil || request.GetRequest() == nil {
		return nil, fmt.Errorf("rules sync request is required")
	}
	if s.agents == nil {
		return nil, fmt.Errorf("agent pool unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, nodeRulesSyncTimeout)
	defer cancel()
	id := aop.EnvelopeID()
	result, err := s.agents.dispatchMessage(nodeID, id, protobuf.Clone(request))
	if err != nil {
		return nil, err
	}
	defer func() {
		if agent := s.agents.get(nodeID); agent != nil {
			agent.dropTask(id)
		}
	}()
	select {
	case reply, ok := <-result:
		if !ok {
			return nil, fmt.Errorf("node %s disconnected during rules sync", nodeID)
		}
		if failure := taskError(reply); failure != nil {
			// Keep the code: the control plane tells an old node without the
			// binding (UNSUPPORTED_NAMESPACE) from a node-side refusal.
			return nil, fmt.Errorf("%s: %s", failure.Code, failure.Message)
		}
		response, _ := reply.(*rulesync.ProtocolMessage)
		if response == nil || response.GetReply() == nil {
			return nil, fmt.Errorf("node %s returned a non-rules-sync reply", nodeID)
		}
		return response, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// routeNodeRulesSync intercepts one application envelope whose payload is a
// 4zrcin.RulesSync sidecar, forwards the inner rules sync message to the named
// node, and returns the node's reply to the same application connection.
// Payloads of any other namespace return handled=false and keep dispatching.
func routeNodeRulesSync(s *Service, ctx context.Context, envelope *aop.Envelope, workers *sync.WaitGroup, send func(replyTo, cursor string, message protobuf.Message) error, fail func(replyTo, code string, failure error)) bool {
	if s == nil || envelope == nil || envelope.GetPayload() == nil {
		return false
	}
	if !payloads.IsRulesSync(envelope.GetPayload()) {
		return false
	}
	sync, err := payloads.ParseRulesSync(envelope.GetPayload())
	if err != nil {
		fail(envelope.GetId(), "INVALID_PAYLOAD", err)
		return true
	}
	var request rulesync.ProtocolMessage
	if err := sync.Message.UnmarshalTo(&request); err != nil {
		fail(envelope.GetId(), "INVALID_PAYLOAD", fmt.Errorf("decode rules sync message: %w", err))
		return true
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		reply, err := s.forwardNodeRulesSync(ctx, sync.Node, &request)
		if err != nil {
			fail(envelope.GetId(), "RULES_SYNC_FAILED", err)
			return
		}
		if err := send(envelope.GetId(), "", reply); err != nil {
			// The node answered, but the asking connection is gone: the
			// caller will time out on its side. Say so instead of dropping
			// the answer silently.
			log.Printf("rules sync: node %s replied but the application connection refused the reply: %v", sync.Node, err)
		}
	}()
	return true
}

// registerRulesSyncReplies accepts the node's rules sync replies on the agent
// stream and completes the waiting forwarder.
// registerForkReplies is the one hook agents_mux.go spends on the reply
// namespaces the 4z fork added after rules sync.
func registerForkReplies(mux *aop.NamespaceMux, agent *remoteAgent) error {
	if err := registerSideQuestionReplies(mux, agent); err != nil {
		return err
	}
	return registerRulesSyncReplies(mux, agent)
}

func registerRulesSyncReplies(mux *aop.NamespaceMux, agent *remoteAgent) error {
	return mux.Register(&rulesync.ProtocolMessage{}, func(_ context.Context, envelope *aop.Envelope, message protobuf.Message, _ aop.SendFunc) error {
		value, err := namespaceMessage[*rulesync.ProtocolMessage](message)
		if err != nil {
			return err
		}
		if value.GetReply() == nil {
			return fmt.Errorf("unsupported rules sync reply")
		}
		agent.finishTask(envelope.ReplyTo, protobuf.CloneOf(value))
		return nil
	})
}
