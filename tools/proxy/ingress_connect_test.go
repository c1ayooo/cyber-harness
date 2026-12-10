package proxy

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chainreactors/cyber/core/operation"
	"github.com/chainreactors/proxyclient"
)

// auditConnectJudge counts where the judge is consulted: CONNECT tunnels and
// plain requests each land on their own method.
type auditConnectJudge struct{ connects, requests atomic.Int32 }

func (j *auditConnectJudge) JudgeScopeRequest(ScopeRequest) ScopeDecision {
	j.requests.Add(1)
	return ScopeDecision{}
}

func (j *auditConnectJudge) JudgeScopeConnect(ScopeRequest) ScopeDecision {
	j.connects.Add(1)
	return ScopeDecision{Judged: true, Action: ActionBlock, Reason: "audit: tunnel refused", Refusal: refusalFor("audit")}
}

// TestAuditConnectJudgedInEveryCaptureMode reproduces the relay-mode hole:
// with capture off (relay mode, cyberhub.mitm = false) the auth-stage CONNECT
// guard tested
// h.recording first and skipped the judge entirely, so a blocked tunnel was
// still established — the proxy lib does not apply the addon's refusal to a
// CONNECT it transponds raw. CONNECT is judged once, at the auth stage, in
// every capture mode; plain requests still judge exactly once on the
// interceptor path.
func TestAuditConnectJudgedInEveryCaptureMode(t *testing.T) {
	for _, capture := range []bool{true, false} {
		capture := capture
		t.Run(map[bool]string{true: "capture-on", false: "capture-off"}[capture], func(t *testing.T) {
			target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "ok")
			}))
			defer target.Close()
			resource := newHub(NewState(""), nil, t.TempDir(), capture, nil)
			if err := resource.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			defer resource.Close(context.Background())
			hub := resource.Hub
			judge := &auditConnectJudge{}
			hub.SetScopeJudge(judge)
			ctx := operation.ContextWithInvocation(t.Context(), operation.Invocation{SessionID: "s1", CallID: "c1"})
			ctx, cancel := operation.Begin(ctx, "audit", "http")
			defer cancel(nil)
			serverAddr := target.Listener.Addr().String()
			route, _, release := hub.egress(ctx, proxyclient.Dial(func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, serverAddr)
			}))
			defer release()
			proxyURL, err := url.Parse(route)
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{
				Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			}}
			resp, err := client.Get("https://out-of-range.example/")
			// The tunnel must be refused in BOTH modes — before the fix,
			// capture=false let the CONNECT through and this request succeeded.
			if err == nil {
				resp.Body.Close()
				t.Fatalf("capture=%v: out-of-range CONNECT established (status %d), want tunnel refused", capture, resp.StatusCode)
			}
			if got := judge.connects.Load(); got != 1 {
				t.Fatalf("capture=%v: JudgeScopeConnect called %d times, want 1", capture, got)
			}
			client.Get("http://out-of-range.example/plain")
			// Plain requests judge once through the addon, regardless of mode.
			if got := judge.requests.Load(); got != 1 {
				t.Fatalf("capture=%v: JudgeScopeRequest called %d times, want 1", capture, got)
			}
		})
	}
}
