// Package 4zsubagentops exposes a node's live native subagents to the control
// plane over one AOP namespace: an operator console can list what a session's
// parent turn spawned and terminate one instance. The sessionexec tool stays
// the single owner of the live registry — this extension only projects it.
package subagentops

import (
	"context"
	"fmt"

	"github.com/chainreactors/cyber/agent/subagent/sessionexec"
	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	"google.golang.org/protobuf/proto"
)

// opsSource is the slice of the sessionexec tool the namespace serves.
// *sessionexec.Tool satisfies it; tests substitute their own registry view.
type opsSource interface {
	Instances(parent string) []sessionexec.InstanceSnapshot
	StopForSession(parent, id string) error
}

// ProtocolExtension contributes the 4zsubagentops namespace binding on the
// node's hub connection. It borrows the sessionexec tool published by the
// subagent tools extension, so the namespace exists exactly where native
// subagents can exist.
type ProtocolExtension struct{}

func NewProtocol() *ProtocolExtension { return &ProtocolExtension{} }

func (*ProtocolExtension) Load(scope *extension.Scope) error {
	tool, err := extension.Use[*sessionexec.Tool](scope)
	if err != nil {
		return err
	}
	return extension.Add(scope, aop.Binding{Prototype: &ProtocolMessage{}, Open: func() aop.NamespaceHandler { return protocolHandler(tool) }})
}

func protocolHandler(source opsSource) aop.NamespaceHandler {
	return func(_ context.Context, envelope *aop.Envelope, message proto.Message, send aop.SendFunc) error {
		value, ok := message.(*ProtocolMessage)
		if !ok {
			return fmt.Errorf("unexpected subagent ops message")
		}
		reply := func(payload proto.Message) error { return send(aop.Reply(envelope.GetId(), payload)) }
		if list := value.GetList(); list != nil {
			instances := source.Instances(list.GetSessionId())
			response := &ListResponse{Instances: make([]*Instance, 0, len(instances))}
			for _, instance := range instances {
				response.Instances = append(response.Instances, instanceOf(instance))
			}
			return reply(&ProtocolMessage{Message: &ProtocolMessage_Instances{Instances: response}})
		}
		if kill := value.GetKill(); kill != nil {
			if err := source.StopForSession(kill.GetParentSessionId(), kill.GetSessionId()); err != nil {
				return reply(aop.NewProtocolError("SUBAGENT_OPS_REFUSED", err.Error()))
			}
			return reply(&ProtocolMessage{Message: &ProtocolMessage_Killed{Killed: &KillResponse{SessionId: kill.GetSessionId()}}})
		}
		return reply(aop.NewProtocolError("INVALID_ARGUMENT", "a subagent ops request names list or kill"))
	}
}

func instanceOf(snapshot sessionexec.InstanceSnapshot) *Instance {
	return &Instance{
		SessionId: snapshot.SessionID,
		Label:     snapshot.Label,
		Type:      snapshot.Type,
		Mode:      string(snapshot.Mode),
		StartedAt: protoTimestampOf(snapshot.StartedAt),
		Status:    snapshot.Status,
	}
}

var _ extension.Extension = (*ProtocolExtension)(nil)
