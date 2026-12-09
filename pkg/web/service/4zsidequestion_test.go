package service

// 旁路提问端点测试（4zsidequestion.go）：REST 面 200/400/404，转发沿会话
// 所属节点并把节点的回答原样带回（与 4zsubagentops_test.go 同一套夹具）。
import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/aop"
	sidequestion "github.com/chainreactors/cyber/exts/4zsidequestion"
	protobuf "google.golang.org/protobuf/proto"
)

func newSideQuestionTestService(t *testing.T) (*Service, *AgentPool, *remoteAgent, <-chan *aop.Envelope) {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "sidequestion.db"), ScanSchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	service := NewService(ServiceConfig{Store: store})
	t.Cleanup(func() { service.Close(t.Context()) })
	pool := NewAgentPool(service.Hub(), nil)
	service.SetAgentPool(pool)
	agent, sent := newFakeAgent("owner", 4)
	pool.register(agent)
	return service, pool, agent, sent
}

// TestSideQuestionEndpointAnswers200 pins the happy path: the ask forwards
// to the session's node with question and history intact, and the node's
// answer rides back as the JSON body with usage and the elision count.
func TestSideQuestionEndpointAnswers200(t *testing.T) {
	service, pool, agent, sent := newSideQuestionTestService(t)
	session := createTestSession(t, service, "owner", "side-question")
	recorder := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		request := httptest.NewRequest(http.MethodPost, "/api/sessions/side-question/side-question",
			bytes.NewBufferString(`{"question":"进展如何","history":[{"question":"之前","answer":"答过"}]}`))
		request.SetPathValue("sessionID", session.Session.Id)
		service.serveSideQuestion(recorder, request)
	}()
	var envelope *aop.Envelope
	select {
	case envelope = <-sent:
	case <-time.After(time.Second):
		t.Fatal("side question never forwarded")
	}
	unwrapped, err := aop.Unwrap(envelope)
	if err != nil {
		t.Fatal(err)
	}
	ask, ok := unwrapped.(*sidequestion.ProtocolMessage)
	if !ok || ask.GetAsk() == nil || ask.GetAsk().GetQuestion() != "进展如何" ||
		ask.GetAsk().GetSessionId() != session.Session.Id || len(ask.GetAsk().GetHistory()) != 1 {
		t.Fatalf("forwarded request = %v", unwrapped)
	}
	answer := &sidequestion.ProtocolMessage{Message: &sidequestion.ProtocolMessage_Answer{Answer: &sidequestion.Answer{
		Text: "很好", OmittedToolResults: 2, InputTokens: 10, OutputTokens: 3, TotalTokens: 13,
	}}}
	pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id, answer))
	<-done
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", recorder.Code, recorder.Body.String())
	}
	var payload sideQuestionResponse
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Text != "很好" || payload.OmittedToolResults != 2 || payload.TotalTokens != 13 {
		t.Fatalf("payload = %+v", payload)
	}
}

// TestSideQuestionEndpointStatuses pins the failure classes: invalid JSON and
// an empty question are 400; the node's NOT_FOUND protocol error is 404.
func TestSideQuestionEndpointStatuses(t *testing.T) {
	service, pool, agent, sent := newSideQuestionTestService(t)
	createTestSession(t, service, "owner", "side-question")
	handler := http.HandlerFunc(service.serveSideQuestion)

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/sessions/x/side-question", bytes.NewBufferString("{broken")))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("invalid body status = %d", recorder.Code)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/sessions/x/side-question", bytes.NewBufferString(`{"question":"  "}`)))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("empty question status = %d", recorder.Code)
	}
	// 404 comes from the node's protocol error class.
	go func() {
		envelope := <-sent
		failure := aop.NewProtocolError("SIDE_QUESTION_NOT_FOUND", "session is not open on this node")
		pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id, failure))
	}()
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/x/side-question", bytes.NewBufferString(`{"question":"在吗"}`))
	// The real mux injects the path value; emulate it here.
	request.SetPathValue("sessionID", "side-question")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown session status = %d body=%q", recorder.Code, recorder.Body.String())
	}
}

// TestSideQuestionProtocolStatuses pins the code→status table: the node's
// namespace codes map onto REST statuses without any message-text matching
// (engine review 丙-3). The message travels verbatim.
func TestSideQuestionProtocolStatuses(t *testing.T) {
	cases := []struct {
		nodeCode string
		want     int
	}{
		{"SIDE_QUESTION_NOT_FOUND", http.StatusNotFound},
		{"INVALID_ARGUMENT", http.StatusBadRequest},
		{"SIDE_QUESTION_BUDGET", http.StatusRequestEntityTooLarge},
		{"SIDE_QUESTION_OUTPUT_LIMIT", http.StatusUnprocessableEntity},
		{"SIDE_QUESTION_NO_PROVIDER", http.StatusConflict},
		{"SIDE_QUESTION_FAILED", http.StatusInternalServerError},
		{"SOMETHING_NEW_UPSTREAM", http.StatusInternalServerError},
	}
	for _, tc := range cases {
		err := errSideQuestionFromProtocol(tc.nodeCode, "节点的原文")
		var typed *sideQuestionError
		if !errors.As(err, &typed) {
			t.Fatalf("%s: not a sideQuestionError: %v", tc.nodeCode, err)
		}
		if typed.status != tc.want {
			t.Fatalf("%s: status = %d want %d", tc.nodeCode, typed.status, tc.want)
		}
		if typed.code != tc.nodeCode || err.Error() != "节点的原文" {
			t.Fatalf("%s: code/message mangled: %q %q", tc.nodeCode, typed.code, err.Error())
		}
	}
}

// TestHandleSideQuestionPassesNodeCodeThrough pins the dispatch layer: the
// node's code rides to the caller through fail verbatim, and the host's own
// failures keep SIDE_QUESTION_FAILED except the store's NOT_FOUND. Flattening
// the code here is what made the shell's NOT_FOUND branch unreachable.
func TestHandleSideQuestionPassesNodeCodeThrough(t *testing.T) {
	t.Run("node refusal keeps its code", func(t *testing.T) {
		service, pool, agent, sent := newSideQuestionTestService(t)
		session := createTestSession(t, service, "owner", "side-question")
		var workers sync.WaitGroup
		var mu sync.Mutex
		code, message := "", ""
		release := make(chan struct{})
		handler := service.handleSideQuestion(t.Context(), &workers,
			func(string, string, protobuf.Message) error { return nil },
			func(_ string, got string, err error) {
				mu.Lock()
				code, message = got, err.Error()
				mu.Unlock()
				close(release)
			})
		ask := &sidequestion.ProtocolMessage{Message: &sidequestion.ProtocolMessage_Ask{Ask: &sidequestion.AskRequest{
			SessionId: session.Session.Id, Question: "在吗",
		}}}
		if err := handler(t.Context(), &aop.Envelope{Id: "req-7"}, ask, nil); err != nil {
			t.Fatalf("dispatch returned: %v", err)
		}
		go func() {
			envelope := <-sent
			pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id,
				aop.NewProtocolError("SIDE_QUESTION_BUDGET", "旁路上下文压缩后仍超过模型预算，请缩小问题范围")))
		}()
		select {
		case <-release:
		case <-time.After(time.Second):
			t.Fatal("fail was never called")
		}
		workers.Wait()
		if code != "SIDE_QUESTION_BUDGET" {
			t.Fatalf("code = %q want SIDE_QUESTION_BUDGET", code)
		}
		if !strings.Contains(message, "预算") {
			t.Fatalf("message = %q", message)
		}
	})
	t.Run("unknown session keeps NOT_FOUND", func(t *testing.T) {
		service, _, _, _ := newSideQuestionTestService(t)
		var workers sync.WaitGroup
		var mu sync.Mutex
		code := ""
		release := make(chan struct{})
		handler := service.handleSideQuestion(t.Context(), &workers,
			func(string, string, protobuf.Message) error { return nil },
			func(_ string, got string, _ error) {
				mu.Lock()
				code = got
				mu.Unlock()
				close(release)
			})
		ask := &sidequestion.ProtocolMessage{Message: &sidequestion.ProtocolMessage_Ask{Ask: &sidequestion.AskRequest{
			SessionId: "not-in-store", Question: "在吗",
		}}}
		if err := handler(t.Context(), &aop.Envelope{Id: "req-8"}, ask, nil); err != nil {
			t.Fatalf("dispatch returned: %v", err)
		}
		select {
		case <-release:
		case <-time.After(time.Second):
			t.Fatal("fail was never called")
		}
		workers.Wait()
		mu.Lock()
		defer mu.Unlock()
		if code != "SIDE_QUESTION_NOT_FOUND" {
			t.Fatalf("code = %q want SIDE_QUESTION_NOT_FOUND", code)
		}
	})
}

// TestSideQuestionEndpointCodeStatuses pins the REST face for the structured
// codes: budget 413, output limit 422, no provider 409, generic failure 500 —
// each with the node's reason verbatim.
func TestSideQuestionEndpointCodeStatuses(t *testing.T) {
	cases := []struct {
		nodeCode string
		want     int
	}{
		{"SIDE_QUESTION_BUDGET", http.StatusRequestEntityTooLarge},
		{"SIDE_QUESTION_OUTPUT_LIMIT", http.StatusUnprocessableEntity},
		{"SIDE_QUESTION_NO_PROVIDER", http.StatusConflict},
		{"SIDE_QUESTION_FAILED", http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.nodeCode, func(t *testing.T) {
			service, pool, agent, sent := newSideQuestionTestService(t)
			session := createTestSession(t, service, "owner", "side-question")
			recorder := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				request := httptest.NewRequest(http.MethodPost, "/api/sessions/side-question/side-question",
					bytes.NewBufferString(`{"question":"在吗"}`))
				request.SetPathValue("sessionID", session.Session.Id)
				service.serveSideQuestion(recorder, request)
			}()
			envelope := <-sent
			pool.handleAgentEnvelope(agent, aop.Reply(envelope.Id,
				aop.NewProtocolError(tc.nodeCode, "节点的原文")))
			<-done
			if recorder.Code != tc.want {
				t.Fatalf("%s: status = %d want %d body=%s", tc.nodeCode, recorder.Code, tc.want, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), "节点的原文") {
				t.Fatalf("%s: node reason missing: %s", tc.nodeCode, recorder.Body.String())
			}
		})
	}
}
