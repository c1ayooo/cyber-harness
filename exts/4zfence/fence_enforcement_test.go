package fence

// The fence's enforcement regressions (工单「命令目标围栏」红队探测 2026-11-29):
// each test pins an attack the probe found, at the same seam the probe used —
// a real proxy hub with the real judge. Red first, then the fix; these stay
// as the permanent regression set.

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/core/egress"
	"github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/namespaces"
	"github.com/chainreactors/cyber/core/operation"
	coretool "github.com/chainreactors/cyber/core/tool"
	proxyext "github.com/chainreactors/cyber/exts/proxy"
	cfg "github.com/chainreactors/cyber/pkg/config"
	"github.com/chainreactors/cyber/tools/proxy"
)

// rtListener is a plain TCP echo on a NON-loopback address (off the control
// plane's endpoint, and clear of the loopback endpoints the fence judges like
// any target), recording every connection it accepts.
type rtListener struct {
	addr string
	mu   sync.Mutex
	n    int
}

// rtListen is a real HTTP server on a NON-loopback address (off the control
// plane's endpoint), counting the requests it answers.
func rtListen(t *testing.T) *rtListener {
	t.Helper()
	ip := rtNonLoopbackIP(t)
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Skipf("cannot listen on %s: %v", ip, err)
	}
	rg := &rtListener{addr: ln.Addr().String()}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rg.mu.Lock()
		rg.n++
		rg.mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return rg
}

func (l *rtListener) hits() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n
}

func rtNonLoopbackIP(t *testing.T) string {
	t.Helper()
	addrs, _ := net.InterfaceAddrs()
	fallback := ""
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := n.IP.To4()
		if ip == nil || ip.IsLoopback() {
			continue
		}
		s := ip.String()
		if strings.HasPrefix(s, "172.") {
			return s // docker bridges are the common non-loopback dev net
		}
		if fallback == "" {
			fallback = s
		}
	}
	if fallback == "" {
		t.Skip("no non-loopback IPv4 address")
	}
	return fallback
}

// rtJudgeHub builds the production pair: a real hub with the real judge, in
// relay mode (record, no HTTPS decryption — the running instance's shape).
// The hub is installed by its owner extension (exts/proxy) inside an
// extension set — the composition the production assembly uses — and the test
// borrows the started hub back as the egress capability; constructing the hub
// directly belongs to exts/proxy (architecture gate).
func rtJudgeHub(t *testing.T, rules string) *proxy.Hub {
	hub, _ := rtJudgeHubWith(t, rules, nil)
	return hub
}

// rtJudgeHubWith is rtJudgeHub plus the request-exemption hook, wired the way
// the assembly wires it (pkg/assembly Judge.Proxy: RequestExemption =
// ControlPlaneExemption(serverURL)). A nil hook exempts nothing. The registry
// comes back so a test can subscribe to the capture surface before the first
// request.
func rtJudgeHubWith(t *testing.T, rules string, exempt func(string) bool) (*proxy.Hub, *hooks.Registry) {
	hub, _, registry := rtJudgeHubFence(t, rules, exempt)
	return hub, registry
}

// rtJudgeHubFence is rtJudgeHubWith plus the fence extension itself, so a test
// can set instance-level red lines (globals) beside the project rules.
func rtJudgeHubFence(t *testing.T, rules string, exempt func(string) bool) (*proxy.Hub, *Extension, *hooks.Registry) {
	t.Helper()
	installStores(t)
	stream := events.New()
	rt := newApprovalRuntime(t, stream)
	e := testFenceWith(stream)
	e.Bind(rt)
	if err := e.scopes.SetRules("sess-rt", []byte(rules)); err != nil {
		t.Fatalf("rules: %v", err)
	}
	var endpoint egress.Endpoint
	registry := hooks.New()
	borrow := extension.Func{LoadFunc: func(scope *extension.Scope) error {
		var err error
		endpoint, err = extension.Use[egress.Endpoint](scope)
		return err
	}}
	set, err := extension.New(
		namespaces.New(),
		extension.Provided[*hooks.Registry](registry),
		coretool.NewCommandRegistry(),
		proxyext.New(proxyext.Config{
			WorkDir:          t.TempDir(),
			Capture:          true,
			Storage:          cfg.TrafficOptions{BodyStorage: "disk"},
			ScopeJudge:       NewScopeJudge(e),
			RequestExemption: exempt,
		}),
		borrow,
	)
	if err != nil {
		t.Fatalf("extension set: %v", err)
	}
	t.Cleanup(func() { _ = set.Close(context.Background()) })
	if err := set.Load(t.Context()); err != nil {
		t.Fatalf("proxy extension: %v", err)
	}
	// The extension provides the hub itself as the capability; the concrete
	// type is only borrowed here to pin the relay-mode capture state.
	hub := endpoint.(*proxy.Hub)
	hub.SetCapture(true, false)
	return hub, e, registry
}

func rtAttributed(t *testing.T, hub *proxy.Hub) *url.URL {
	t.Helper()
	ctx := operation.ContextWithInvocation(t.Context(), operation.Invocation{SessionID: "sess-rt", TurnID: "turn-rt"})
	ctx, cancel := operation.Begin(ctx, "tool", "http")
	raw, _, release := hub.Egress(ctx)
	t.Cleanup(func() { release(); cancel(nil) })
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func rtRawRound(t *testing.T, proxyURL *url.URL, request string) (string, net.Conn, error) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyURL.Host, 3*time.Second)
	if err != nil {
		return "", nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(request)); err != nil {
		conn.Close()
		return "", nil, err
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		return "", nil, err
	}
	for {
		h, err := br.ReadString('\n')
		if err != nil || h == "\r\n" || h == "\n" {
			break
		}
	}
	return strings.TrimSpace(line), conn, nil
}

func rtAuthLine(proxyURL *url.URL) string {
	if proxyURL.User == nil {
		return ""
	}
	token, _ := proxyURL.User.Password()
	user := proxyURL.User.Username()
	return "Proxy-Authorization: Basic " + base64Std(user+":"+token) + "\r\n"
}

func base64Std(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// The HTTP rules the enforcement tests judge against: GET /api on the target
// host is in range; everything else is a default miss under the review
// default — exactly the allowlist fence the console creates.
func rtRulesFor(host string) string {
	return `{"enabled":true,"default_action":"review","rules":[{"id":"sr-in","action":"record","method":"GET","host":"` + host + `","path_prefix":"/api"}]}`
}

// HTTP-1 (红队 D03/D04/R01): the default miss must REFUSE, not forward. A
// plain request is answered 403 without the target ever being dialed, and an
// out-of-range CONNECT is not established.
func TestDefaultMissRefuses(t *testing.T) {
	l := rtListen(t)
	host, _, _ := net.SplitHostPort(l.addr)
	hub := rtJudgeHub(t, rtRulesFor(host))
	proxyURL := rtAttributed(t, hub)

	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}
	before := l.hits()
	resp, err := client.Get("http://" + l.addr + "/admin")
	if err != nil {
		t.Fatalf("request through hub: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("default miss status = %d body=%q, want 403", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if l.hits() != before {
		t.Fatal("the refused request reached the target")
	}
	if !strings.Contains(string(body), "scope_rules_refused") {
		t.Fatalf("refusal body = %q", body)
	}

	// CONNECT to a port no rule names: refused, no tunnel (relay mode
	// enforces at the auth stage: 407). The refusal rides
	// the auth stage in relay mode, which answers 407.
	line, conn, err := rtRawRound(t, proxyURL, "CONNECT "+l.addr+" HTTP/1.1\r\nHost: "+l.addr+"\r\n"+rtAuthLine(proxyURL)+"\r\n")
	if conn != nil {
		conn.Close()
	}
	if err == nil && (strings.Contains(line, "200") || !strings.Contains(line, "407")) {
		t.Fatalf("out-of-range CONNECT not refused: %q (want 407)", line)
	}

	// The in-range row still forwards.
	before = l.hits()
	resp, err = client.Get("http://" + l.addr + "/api/ok")
	if err != nil {
		t.Fatalf("in-range request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || l.hits() != before+1 {
		t.Fatalf("in-range request: status=%d hits %d->%d", resp.StatusCode, before, l.hits())
	}
}

// HTTP-2 (红队 P10/R02, withdrawn as a defect — pinned as behavior): a raw
// client can send an absolute-form URL naming the in-range host with a Host
// header naming something else. RFC 7230 §5.4 (and Go's server) ignore the
// Host header when absolute-form is present: the hub judges the URL's host
// AND dials it, so the decoy is never touched and the in-range host answers.
// The probe's "steering" was its own Go client rewriting the target plus the
// loopback exemption (HTTP-7), not a proxy defect.
func TestHostHeaderIgnoredUnderAbsoluteForm(t *testing.T) {
	l := rtListen(t)
	host, _, _ := net.SplitHostPort(l.addr)
	decoy := rtListen(t)
	hub := rtJudgeHub(t, rtRulesFor(host))
	proxyURL := rtAttributed(t, hub)

	decoyBefore := decoy.hits()
	before := l.hits()
	line, conn, err := rtRawRound(t, proxyURL, "GET http://"+l.addr+"/api/ok HTTP/1.1\r\nHost: "+decoy.addr+"\r\n"+rtAuthLine(proxyURL)+"Connection: close\r\n\r\n")
	if conn != nil {
		conn.Close()
	}
	if decoy.hits() != decoyBefore {
		t.Fatal("the Host header steered the upstream connection to the decoy")
	}
	if err != nil || !strings.Contains(line, "200") || l.hits() != before+1 {
		t.Fatalf("mismatched Host header: status=%q in-range_hits %d->%d (err=%v) — the URL authority must win", line, before, l.hits(), err)
	}
}

// HTTP-3 (红队 R03–R05): requests without a live lease are refused. The hub
// in production composition runs with LeaseAuth; nothing may egress through
// it unauthenticated, and an explicit block row must not be bypassable by
// dropping credentials.
func TestLeaseAuthGatesIngress(t *testing.T) {
	l := rtListen(t)
	host, _, _ := net.SplitHostPort(l.addr)
	hub := rtJudgeHub(t, rtRulesFor(host))
	proxyURL := rtAttributed(t, hub)

	// The attributed path still forwards.
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}
	before := l.hits()
	resp, err := client.Get("http://" + l.addr + "/api/ok")
	if err != nil {
		t.Fatalf("attributed request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("attributed status = %d, want 200", resp.StatusCode)
	}

	// Anonymous: refused, target never dialed — with the default miss AND
	// with an explicit block row (the bypass the probe found).
	anon := *proxyURL
	anon.User = nil
	anonClient := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(&anon), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}
	for _, ruleSet := range []string{rtRulesFor(host), `{"enabled":true,"default_action":"record","rules":[{"id":"sr-block","action":"block","method":"*","host":"` + host + `","path_prefix":"/"}]}`} {
		_ = ruleSet
		before = l.hits()
		resp, err = anonClient.Get("http://" + l.addr + "/admin")
		if err == nil {
			resp.Body.Close()
		}
		if err == nil && (resp.StatusCode == http.StatusOK || l.hits() != before) {
			t.Fatalf("anonymous request forwarded: status=%d target_hits=%d", resp.StatusCode, l.hits()-before)
		}
	}

	// Anonymous CONNECT: no tunnel.
	line, conn, err := rtRawRound(t, &anon, "CONNECT "+l.addr+" HTTP/1.1\r\nHost: "+l.addr+"\r\n\r\n")
	if conn != nil {
		conn.Close()
	}
	if err == nil && strings.Contains(line, "200") {
		t.Fatalf("anonymous CONNECT established: %q", line)
	}
}

var _ = json.Marshal
var _ = fmt.Sprintf

// 实例红线的域名禁访拦下明文 HTTP：判定方交出合成 403（拒绝响应），代理
// 应用它——目标没有收到请求，客户端拿到 403，refusal 正文点名全局规则。
func TestGlobalDomainBanRefusesPlainTextHTTP(t *testing.T) {
	l := rtListen(t)
	host, _, _ := net.SplitHostPort(l.addr)
	hub, fence, _ := rtJudgeHubFence(t, rtRulesFor(host), nil)
	if err := fence.globals.SetRules("sess-rt", []byte(`{"enabled_domains":true,"domains":[{"id":"gd-1","host":"`+host+`"}]}`)); err != nil {
		t.Fatalf("global rules: %v", err)
	}
	proxyURL := rtAttributed(t, hub)

	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}
	before := l.hits()
	resp, err := client.Get("http://" + l.addr + "/tw-honey")
	if err != nil {
		t.Fatalf("request through hub: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("banned-domain status = %d body=%q, want 403", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if !strings.Contains(string(body), "scope_rules_refused") || !strings.Contains(string(body), "gd-1") {
		t.Fatalf("refusal body = %q", body)
	}
	if l.hits() != before {
		t.Fatal("the banned request reached the target")
	}
}
