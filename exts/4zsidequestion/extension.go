// Package 4zsidequestion exposes one node's side-question seam to the control
// plane over one AOP namespace: an operator can ask one question about a
// running session's current context snapshot. The seam is read-only by
// contract (agent/session/sidequestion.go): no tools, no main-line writes,
// no interruption of the running turn.
package sidequestion

import (
	"context"
	"errors"
	"fmt"

	agentsession "github.com/chainreactors/cyber/agent/session"
	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	"google.golang.org/protobuf/proto"
)

// ProtocolExtension contributes the 4zsidequestion namespace binding on the
// node's hub connection. It borrows the session runtime, so the namespace
// exists exactly where executable sessions exist.
type ProtocolExtension struct{}

func NewProtocol() *ProtocolExtension { return &ProtocolExtension{} }

func (*ProtocolExtension) Load(scope *extension.Scope) error {
	sessions, err := extension.Use[*agentsession.Runtime](scope)
	if err != nil {
		return err
	}
	return extension.Add(scope, aop.Binding{Prototype: &ProtocolMessage{}, Open: func() aop.NamespaceHandler { return protocolHandler(sessions) }})
}

func protocolHandler(sessions *agentsession.Runtime) aop.NamespaceHandler {
	return func(ctx context.Context, envelope *aop.Envelope, message proto.Message, send aop.SendFunc) error {
		value, ok := message.(*ProtocolMessage)
		if !ok {
			return fmt.Errorf("unexpected side question message")
		}
		reply := func(payload proto.Message) error { return send(aop.Reply(envelope.GetId(), payload)) }
		ask := value.GetAsk()
		if ask == nil {
			return reply(aop.NewProtocolError("INVALID_ARGUMENT", "a side question request names ask"))
		}
		session, err := sessions.SideQuestionSession(ask.GetSessionId())
		if err != nil {
			return reply(aop.NewProtocolError("SIDE_QUESTION_NOT_FOUND", err.Error()))
		}
		history := make([]agentsession.SideQuestionExchange, 0, len(ask.GetHistory()))
		for _, exchange := range ask.GetHistory() {
			history = append(history, agentsession.SideQuestionExchange{
				Question: exchange.GetQuestion(), Answer: exchange.GetAnswer(),
			})
		}
		// The namespace context survives the dispatch return, so the answer
		// may take longer than one transport read without being canceled.
		answer, err := session.SideQuestion(ctx, ask.GetQuestion(), history)
		if err != nil {
			return reply(aop.NewProtocolError(sideQuestionCode(err), err.Error()))
		}
		// The reply only completes the hub's 120s wait if it is still waiting;
		// after the hub times out the completion still runs to completion here
		// and the failed send's error is returned to a dispatcher that has
		// stopped listening — one wasted model call, no leak, no retry.
		return reply(&ProtocolMessage{Message: &ProtocolMessage_Answer{Answer: &Answer{
			Text:               answer.Text,
			OmittedToolResults: answer.OmittedToolResults,
			InputTokens:        answer.InputTokens,
			OutputTokens:       answer.OutputTokens,
			TotalTokens:        answer.TotalTokens,
		}}})
	}
}

// sideQuestionCode names the failure class so the control plane can branch on
// the code instead of matching message text across repos. The message stays
// the node's own reason, verbatim.
func sideQuestionCode(err error) string {
	switch {
	case errors.Is(err, agentsession.ErrSideQuestionBudget):
		return "SIDE_QUESTION_BUDGET"
	case errors.Is(err, agentsession.ErrSideQuestionOutputLimit):
		return "SIDE_QUESTION_OUTPUT_LIMIT"
	case errors.Is(err, agentsession.ErrSideQuestionNoProvider):
		return "SIDE_QUESTION_NO_PROVIDER"
	default:
		return "SIDE_QUESTION_FAILED"
	}
}

var _ extension.Extension = (*ProtocolExtension)(nil)
