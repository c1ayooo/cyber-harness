package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	trafficpb "github.com/chainreactors/cyber/aop/traffic"
	protobuf "google.golang.org/protobuf/proto"
)

// nodeTrafficTimeout bounds one node-directed traffic request. The AUTO and
// SUBSCRIBE modes pull the clash subscription synchronously inside the node's
// handler, so the caller's timeout must cover that fetch instead of hanging a
// save forever.
const nodeTrafficTimeout = 30 * time.Second

// forwardNodeTraffic sends one native traffic-namespace message to a named
// node and returns the node's native reply unchanged. The node field travels
// in the 4zrcin.NodeRouting sidecar because neither the envelope nor the
// native traffic message carries a destination.
func (s *Service) forwardNodeTraffic(ctx context.Context, nodeID string, request *trafficpb.ProtocolMessage) (*trafficpb.ProtocolMessage, error) {
	if nodeID == "" {
		return nil, fmt.Errorf("node id is required")
	}
	if request == nil || (request.GetConfigure() == nil && request.GetQuery() == nil) {
		return nil, fmt.Errorf("traffic configure or query is required")
	}
	if s.agents == nil {
		return nil, fmt.Errorf("agent pool unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, nodeTrafficTimeout)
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
			return nil, fmt.Errorf("node %s disconnected during traffic request", nodeID)
		}
		if failure := taskError(reply); failure != nil {
			return nil, errors.New(failure.Message)
		}
		response, _ := reply.(*trafficpb.ProtocolMessage)
		if response == nil {
			return nil, fmt.Errorf("node %s returned a non-traffic reply", nodeID)
		}
		return response, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// routeNodeTraffic intercepts one application envelope whose payload is a
// 4zrcin.NodeRouting sidecar, forwards the inner native traffic message to the
// named node, and returns the node's reply to the same application connection.
// Payloads of any other namespace return handled=false and keep dispatching.
func routeNodeTraffic(s *Service, ctx context.Context, envelope *aop.Envelope, workers *sync.WaitGroup, send func(replyTo, cursor string, message protobuf.Message) error, fail func(replyTo, code string, failure error)) bool {
	if s == nil || envelope == nil || envelope.GetPayload() == nil {
		return false
	}
	if !payloads.IsNodeRouting(envelope.GetPayload()) {
		return false
	}
	routing, err := payloads.ParseNodeRouting(envelope.GetPayload())
	if err != nil {
		fail(envelope.GetId(), "INVALID_PAYLOAD", err)
		return true
	}
	var request trafficpb.ProtocolMessage
	if err := routing.Message.UnmarshalTo(&request); err != nil {
		fail(envelope.GetId(), "INVALID_PAYLOAD", fmt.Errorf("decode node routing message: %w", err))
		return true
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		reply, err := s.forwardNodeTraffic(ctx, routing.Node, &request)
		if err != nil {
			fail(envelope.GetId(), "TRAFFIC_FAILED", err)
			return
		}
		if err := send(envelope.GetId(), "", reply); err != nil {
			// The node answered, but the asking connection is gone: the
			// caller will time out on its side. Say so instead of dropping
			// the answer silently.
			log.Printf("traffic: node %s replied but the application connection refused the reply: %v", routing.Node, err)
		}
	}()
	return true
}

// registerTrafficReplies accepts the node's native traffic replies on the
// agent stream and completes the waiting forwarder, mirroring the guardrail
// reply registration beside it.
func registerTrafficReplies(mux *aop.NamespaceMux, agent *remoteAgent) error {
	return mux.Register(&trafficpb.ProtocolMessage{}, func(_ context.Context, envelope *aop.Envelope, message protobuf.Message, _ aop.SendFunc) error {
		value, err := namespaceMessage[*trafficpb.ProtocolMessage](message)
		if err != nil {
			return err
		}
		if value.GetState() == nil && value.GetFlowRecord() == nil {
			return fmt.Errorf("unsupported traffic reply")
		}
		agent.finishTask(envelope.ReplyTo, protobuf.CloneOf(value))
		return nil
	})
}
