package fence

// The loopback exemption regressions (2026-11-30): the control-plane
// exemption used to count the whole loopback family as the platform whenever
// the server URL was loopback, so a loopback target's plaintext HTTP was
// forwarded unjudged and uncaptured — while the same address over HTTPS was
// judged at the CONNECT stage (the exemption never applied to tunnels). The
// exemption now covers exactly the platform's own endpoint (host:port), so
// every other loopback endpoint is judged and captured like any target.
// Driven at the same seam the enforcement probes used (fence_enforcement_test.go):
// a real hub with the real judge, the exemption wired the way the assembly
// wires it (pkg/assembly Judge.Proxy), and the capture observed on the same
// hook the observe extension subscribes to.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	trafficpb "github.com/chainreactors/cyber/aop/traffic"
	"github.com/chainreactors/cyber/core/hooks"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
	"github.com/chainreactors/cyber/tools/proxy"
)

// rtEndpoint is one loopback HTTP endpoint — the fake control plane or the
// fake target — counting the requests that actually reach it.
type rtEndpoint struct {
	server *httptest.Server
	hits   atomic.Int64
}

func rtLoopbackEndpoint(t *testing.T) *rtEndpoint {
	t.Helper()
	e := &rtEndpoint{}
	e.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		e.hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(e.server.Close)
	return e
}

// rtCaptures subscribes to the hub's completed-flow hook — the
// production-visible capture surface (exts/observe rides the same one) — and
// records every flow the hub publishes.
type rtCaptures struct {
	mu    sync.Mutex
	flows []*trafficpb.Flow
}

func (c *rtCaptures) subscribe(t *testing.T, registry *hooks.Registry) {
	t.Helper()
	toolhooks.FlowCompletedObserved.On(registry, "loopback-exemption-test",
		func(_ context.Context, event toolhooks.FlowEvent) (struct{}, error) {
			c.mu.Lock()
			c.flows = append(c.flows, event.Flow)
			c.mu.Unlock()
			return struct{}{}, nil
		})
}

func (c *rtCaptures) snapshot() []*trafficpb.Flow {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*trafficpb.Flow(nil), c.flows...)
}

// waitFor returns once at least want flows completed, polling like the
// proxy-side seam tests.
func (c *rtCaptures) waitFor(t *testing.T, want int) []*trafficpb.Flow {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if flows := c.snapshot(); len(flows) >= want {
			return flows
		}
		time.Sleep(10 * time.Millisecond)
	}
	return c.snapshot()
}

// TestLoopbackPlaintextOutsideThePlatformIsJudgedAndCaptured is the bug: with
// the control plane on one loopback endpoint, the executor's plaintext HTTP to
// ANOTHER loopback endpoint used to skip the judge and the capture entirely.
// Now it is judged (the allowlist default refuses the miss; an in-range row
// forwards) and captured either way.
func TestLoopbackPlaintextOutsideThePlatformIsJudgedAndCaptured(t *testing.T) {
	ctrl := rtLoopbackEndpoint(t)   // the fake control plane
	target := rtLoopbackEndpoint(t) // a second loopback endpoint: the target
	hub, registry := rtJudgeHubWith(t, rtRulesFor("127.0.0.1"), ControlPlaneExemption(ctrl.server.URL))
	captures := &rtCaptures{}
	captures.subscribe(t, registry)
	proxyURL := rtAttributed(t, hub)
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}

	// The in-range row forwards — and is captured, verdict and all. Before the
	// fix the exemption swallowed the whole exchange: 200 with no capture.
	before := target.hits.Load()
	resp, err := client.Get(target.server.URL + "/api/ok")
	if err != nil {
		t.Fatalf("in-range request through hub: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || target.hits.Load() != before+1 {
		t.Fatalf("in-range request: status=%d hits %d->%d", resp.StatusCode, before, target.hits.Load())
	}
	flows := captures.waitFor(t, 1)
	if len(flows) == 0 || flows[0].GetResponse().GetStatusCode() != http.StatusOK {
		t.Fatalf("in-range exchange not captured: %+v", flows)
	}
	if verdict, ok := proxy.TakeVerdict(flows[0].GetId()); !ok || verdict.Action != proxy.ActionRecord || verdict.RuleID != "sr-in" {
		t.Fatalf("in-range verdict = %+v ok=%v", verdict, ok)
	}

	// The default miss refuses without reaching the target — judged and
	// captured, the same answer any non-loopback miss gets.
	before = target.hits.Load()
	resp, err = client.Get(target.server.URL + "/admin")
	if err != nil {
		t.Fatalf("miss through hub: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "scope_rules_refused") {
		t.Fatalf("loopback miss must refuse: %d %s", resp.StatusCode, body)
	}
	if target.hits.Load() != before {
		t.Fatal("the refused request reached the target")
	}
	flows = captures.waitFor(t, 2)
	if len(flows) < 2 || flows[1].GetResponse().GetStatusCode() != http.StatusForbidden {
		t.Fatalf("refused exchange not captured: %+v", flows)
	}
	if verdict, ok := proxy.TakeVerdict(flows[1].GetId()); !ok || !verdict.DefaultMissed {
		t.Fatalf("miss verdict = %+v ok=%v", verdict, ok)
	}
}

// TestControlPlaneEndpointStaysExempt pins patch 36's own contract, unchanged:
// the executor's bookkeeping call to the platform's own endpoint is forwarded
// unjudged (a path the rule table would refuse passes) and uncaptured.
func TestControlPlaneEndpointStaysExempt(t *testing.T) {
	ctrl := rtLoopbackEndpoint(t)
	target := rtLoopbackEndpoint(t)
	hub, registry := rtJudgeHubWith(t, rtRulesFor("127.0.0.1"), ControlPlaneExemption(ctrl.server.URL))
	captures := &rtCaptures{}
	captures.subscribe(t, registry)
	proxyURL := rtAttributed(t, hub)
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}

	// /intents is not in the rule table's /api row: under judgment this call
	// would be a default miss and refuse. Exempted, it forwards.
	resp, err := client.Get(ctrl.server.URL + "/api/intents/in_x/run")
	if err != nil {
		t.Fatalf("control-plane call through hub: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || ctrl.hits.Load() != 1 {
		t.Fatalf("control-plane call: status=%d hits=%d, want forwarded 200", resp.StatusCode, ctrl.hits.Load())
	}
	time.Sleep(200 * time.Millisecond)
	if flows := captures.snapshot(); len(flows) != 0 {
		t.Fatalf("control-plane call captured: %+v", flows)
	}
	// The target endpoint under the same rules still refuses — the exemption
	// is the platform endpoint's alone, not the loopback family's.
	resp, err = client.Get(target.server.URL + "/anything")
	if err != nil {
		t.Fatalf("target call through hub: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("target endpoint must be judged: %d", resp.StatusCode)
	}
	if target.hits.Load() != 0 {
		t.Fatal("the refused request reached the target")
	}
}

// TestLoopbackConnectIsStillJudged pins the tunnel side: the CONNECT stage
// never consults the exemption (the judge answers at the auth stage in every
// capture mode), so a loopback tunnel is judged like any other — an
// out-of-range authority is not established.
func TestLoopbackConnectIsStillJudged(t *testing.T) {
	ctrl := rtLoopbackEndpoint(t)
	target := rtLoopbackEndpoint(t)
	hub, _ := rtJudgeHubWith(t, rtRulesFor("127.0.0.1"), ControlPlaneExemption(ctrl.server.URL))
	proxyURL := rtAttributed(t, hub)

	authority := strings.TrimPrefix(target.server.URL, "http://")
	line, conn, err := rtRawRound(t, proxyURL, "CONNECT "+authority+" HTTP/1.1\r\nHost: "+authority+"\r\n"+rtAuthLine(proxyURL)+"\r\n")
	if conn != nil {
		conn.Close()
	}
	if err == nil && (strings.Contains(line, "200") || !strings.Contains(line, "407")) {
		t.Fatalf("loopback CONNECT not judged: %q (want 407)", line)
	}
	if target.hits.Load() != 0 {
		t.Fatal("the refused tunnel reached the target")
	}

	// The pin is that the CONNECT stage judges, which the 407 above shows; an
	// in-range authority still passes it. Sanity-check the plumbing: the same
	// raw client with an in-range authority establishes the tunnel.
	inRange := rtLoopbackEndpoint(t)
	hub, _ = rtJudgeHubWith(t, `{"enabled":true,"default_action":"review","rules":[{"id":"sr-in","action":"record","method":"*","host":"127.0.0.1","path_prefix":"/"}]}`, ControlPlaneExemption(ctrl.server.URL))
	proxyURL = rtAttributed(t, hub)
	authority = strings.TrimPrefix(inRange.server.URL, "http://")
	line, conn, err = rtRawRound(t, proxyURL, "CONNECT "+authority+" HTTP/1.1\r\nHost: "+authority+"\r\n"+rtAuthLine(proxyURL)+"\r\n")
	if conn != nil {
		conn.Close()
	}
	if err == nil && !strings.Contains(line, "200") {
		t.Fatalf("in-range loopback CONNECT refused: %q", line)
	}
}
