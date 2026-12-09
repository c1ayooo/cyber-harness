// 4z fork: the side-question namespace forwards like guardrail's and the REST
// face hangs off the concrete service (engine-2-impl). The seam itself is
// agent/session/sidequestion.go on the node; this file only routes.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/extension"
	sidequestion "github.com/chainreactors/cyber/exts/4zsidequestion"
	webpkg "github.com/chainreactors/cyber/pkg/web"
	protobuf "google.golang.org/protobuf/proto"
)

// sideQuestionTimeout covers one model completion on the node; a list answers
// from memory (subagentops: 10s) but a side question waits for a model.
const sideQuestionTimeout = 120 * time.Second

// registerSideQuestionReplies finishes forwarded side-question replies. It is
// reached through registerForkReplies (rulessync.go): agents_mux.go is at its
// per-file hook budget, so the fork registers later namespaces from one line.
func registerSideQuestionReplies(mux *aop.NamespaceMux, agent *remoteAgent) error {
	return mux.Register(&sidequestion.ProtocolMessage{}, func(_ context.Context, envelope *aop.Envelope, message protobuf.Message, _ aop.SendFunc) error {
		value, err := namespaceMessage[*sidequestion.ProtocolMessage](message)
		if err != nil {
			return err
		}
		if value.GetAnswer() == nil {
			return fmt.Errorf("unsupported side question reply")
		}
		agent.finishTask(envelope.ReplyTo, protobuf.CloneOf(value))
		return nil
	})
}

// handleSideQuestion wraps forwardSideQuestion in the application endpoint's
// per-connection dispatch shape; the table row lives in application_dispatch.go.
func (s *Service) handleSideQuestion(ctx context.Context, workers *sync.WaitGroup, send func(replyTo, cursor string, message protobuf.Message) error, fail func(replyTo, code string, failure error)) aop.NamespaceHandler {
	return func(_ context.Context, envelope *aop.Envelope, message protobuf.Message, _ aop.SendFunc) error {
		value, ok := message.(*sidequestion.ProtocolMessage)
		if !ok {
			return fmt.Errorf("unexpected side question message")
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			result, err := s.forwardSideQuestion(ctx, value)
			if err != nil {
				// The failure's class travels verbatim: a typed
				// sideQuestionError keeps its node code (NOT_FOUND, BUDGET,
				// …) so the caller can branch on it; the host's own failures
				// — disconnect, timeout, pool unavailable — stay the generic
				// SIDE_QUESTION_FAILED.
				code := "SIDE_QUESTION_FAILED"
				var typed *sideQuestionError
				if errors.As(err, &typed) {
					code = typed.code
				}
				fail(envelope.GetId(), code, err)
				return
			}
			_ = send(envelope.GetId(), "", result)
		}()
		return nil
	}
}

// forwardSideQuestion routes one ask to the node that owns the session and
// waits for the answer. Node resolution and reply plumbing mirror
// forwardSubagentops; only the timeout differs, because a side question waits
// for a model completion.
func (s *Service) forwardSideQuestion(ctx context.Context, request *sidequestion.ProtocolMessage) (*sidequestion.ProtocolMessage, error) {
	sessionID := strings.TrimSpace(request.GetAsk().GetSessionId())
	if sessionID == "" {
		return nil, fmt.Errorf("session_id is required")
	}
	session, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, errSideQuestionNotFound("session not found")
	}
	if s.agents == nil {
		return nil, fmt.Errorf("agent pool unavailable")
	}
	nodeID := session.GetSession().GetNodeId()
	if nodeID == "" {
		return nil, fmt.Errorf("session has no assigned node")
	}
	ctx, cancel := context.WithTimeout(ctx, sideQuestionTimeout)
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
			return nil, errors.New("agent disconnected during side question")
		}
		if failure := taskError(reply); failure != nil {
			return nil, errSideQuestionFromProtocol(failure.Code, failure.Message)
		}
		response, _ := reply.(*sidequestion.ProtocolMessage)
		if response == nil {
			return nil, errors.New("missing side question response")
		}
		return response, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// sideQuestionError carries the transport-independent class of a failure —
// the node's namespace code plus the REST status it maps to — so the dispatch
// layer can forward the code verbatim and the REST face can answer without
// string matching anywhere. The message is the node's own reason, verbatim.
type sideQuestionError struct {
	status  int
	code    string
	message string
}

func (e *sideQuestionError) Error() string { return e.message }

func errSideQuestionNotFound(message string) error {
	return &sideQuestionError{status: http.StatusNotFound, code: "SIDE_QUESTION_NOT_FOUND", message: message}
}

// errSideQuestionFromProtocol maps the node's namespace codes onto REST
// statuses (sideq-s2): the codes are structured classes the node derives from
// typed sentinels, so no branch reads the message text.
func errSideQuestionFromProtocol(code, message string) error {
	status := http.StatusInternalServerError
	switch code {
	case "SIDE_QUESTION_NOT_FOUND":
		status = http.StatusNotFound
	case "INVALID_ARGUMENT":
		status = http.StatusBadRequest
	case "SIDE_QUESTION_BUDGET":
		status = http.StatusRequestEntityTooLarge
	case "SIDE_QUESTION_OUTPUT_LIMIT":
		status = http.StatusUnprocessableEntity
	case "SIDE_QUESTION_NO_PROVIDER":
		status = http.StatusConflict
	case "SIDE_QUESTION_FAILED":
		status = http.StatusInternalServerError
	}
	return &sideQuestionError{status: status, code: code, message: message}
}

// SideQuestionRoutes adds the REST face for the side-question seam. It hangs
// off the concrete service because dispatching needs the agent pool, which
// the web.Service interface deliberately does not expose.
type SideQuestionRoutes struct{}

// NewSideQuestionRoutes builds the route contributor for the hub composition.
func NewSideQuestionRoutes() extension.Extension { return &SideQuestionRoutes{} }

func (*SideQuestionRoutes) Load(scope *extension.Scope) error {
	svc, err := extension.Use[webpkg.Service](scope)
	if err != nil {
		return err
	}
	concrete, ok := svc.(*Service)
	if !ok {
		return fmt.Errorf("side question routes need the concrete web service")
	}
	return extension.Add(scope, webpkg.Route{
		Pattern: "POST /api/sessions/{sessionID}/side-question",
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			concrete.serveSideQuestion(w, r)
		}),
	})
}

type sideQuestionRequest struct {
	Question string                        `json:"question"`
	History  []sideQuestionHistoryWireItem `json:"history"`
}

type sideQuestionHistoryWireItem struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type sideQuestionResponse struct {
	Text               string `json:"text"`
	OmittedToolResults int64  `json:"omitted_tool_results"`
	InputTokens        uint64 `json:"input_tokens"`
	OutputTokens       uint64 `json:"output_tokens"`
	TotalTokens        uint64 `json:"total_tokens"`
}

func (s *Service) serveSideQuestion(w http.ResponseWriter, r *http.Request) {
	var body sideQuestionRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Question) == "" {
		http.Error(w, "question is required", http.StatusBadRequest)
		return
	}
	ask := &sidequestion.AskRequest{
		SessionId: r.PathValue("sessionID"),
		Question:  body.Question,
		History:   make([]*sidequestion.Exchange, 0, len(body.History)),
	}
	for _, item := range body.History {
		ask.History = append(ask.History, &sidequestion.Exchange{Question: item.Question, Answer: item.Answer})
	}
	response, err := s.forwardSideQuestion(r.Context(), &sidequestion.ProtocolMessage{Message: &sidequestion.ProtocolMessage_Ask{Ask: ask}})
	if err != nil {
		status := http.StatusInternalServerError
		var typed *sideQuestionError
		if errors.As(err, &typed) {
			status = typed.status
		}
		http.Error(w, err.Error(), status)
		return
	}
	answer := response.GetAnswer()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(sideQuestionResponse{
		Text:               answer.GetText(),
		OmittedToolResults: answer.GetOmittedToolResults(),
		InputTokens:        answer.GetInputTokens(),
		OutputTokens:       answer.GetOutputTokens(),
		TotalTokens:        answer.GetTotalTokens(),
	})
}
