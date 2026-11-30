package proxy

// Production ingress policy for the proxy hub (红队 HTTP-3, 2026-11-29):
// the hub is the model tools' egress proxy, not the host's general-purpose
// pipe. Unauthenticated local callers used to count as "the host's own
// plumbing" and forwarded unjudged — with an explicit block row just as
// passably as without one. LeaseAuth admits only requests carrying a live
// correlation lease (the per-call credentials Egress hands the tool), so the
// fence judges everything that leaves through it and a released call cannot
// leave a standing hole.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	aop "github.com/chainreactors/cyber/aop"
)

// errNoLease is the denial an unauthenticated (or stale-credential) caller
// sees; the lib answers HTTP 407 with it.
var errNoLease = errors.New("proxy ingress requires a live egress lease (the per-call credentials); rerun through the tool")

// LeaseAuth admits only requests whose Proxy-Authorization names a live
// correlation lease. Install it at the composition root: SetProxyAuth(hub.LeaseAuth).
func (h *Hub) LeaseAuth(r *http.Request) error {
	token := leaseTokenOf(r)
	if token == "" {
		return errNoLease
	}
	h.correlationMu.RLock()
	_, live := h.correlations[token]
	h.correlationMu.RUnlock()
	if !live {
		return errNoLease
	}
	return nil
}

// leaseTokenOf reads the username the client sent in Proxy-Authorization
// (Basic, username = the route token; Egress issues it with an empty
// password, the credential form every client transmits).
func leaseTokenOf(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Proxy-Authorization"))
	const prefix = "Basic "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(prefix):]))
	if err != nil {
		return ""
	}
	credentials := string(raw)
	if i := strings.IndexByte(credentials, ':'); i >= 0 {
		credentials = credentials[:i]
	}
	return strings.TrimSpace(credentials)
}

// authorizeConnect is the auth-stage ingress check: the installed policy
// first (LeaseAuth in production), then — relay mode never runs the
// interceptor on a CONNECT (the lib transponds it raw) — the fence's
// host-form verdict, applied here where the authority is already on the
// request (红队 HTTP-1). A refused tunnel answers 407 and is never
// established.
func (h *Hub) authorizeConnect(req *http.Request) error {
	return h.authorizeConnectScope(req)
}

// authorizeConnectScope judges a CONNECT at the auth stage, in every capture
// mode (红队 HTTP-1): the interceptor never sees a CONNECT here — the
// lib transponds it raw, and relay mode does not apply a judge's refusal —
// so this is the only place a tunnel is judged. A verdict that is not a
// plain record refuses the tunnel with 407; a record or an unattributed
// request (no live lease, no judge) goes through.
func (h *Hub) authorizeConnectScope(req *http.Request) error {
	if h.scopeJudge == nil {
		return nil
	}
	token := leaseTokenOf(req)
	h.correlationMu.RLock()
	lease, live := h.correlations[token]
	h.correlationMu.RUnlock()
	if !live || token == "" {
		return nil // unattributed: the ingress policy owns this decision
	}
	lease.mu.Lock()
	released := lease.released
	lease.mu.Unlock()
	if released {
		return errNoLease
	}
	invocation := lease.invocation
	call := &aop.ToolCall{Name: ScopeCallToolName, Arguments: &aop.EncodedValue{Data: []byte(`{"method":"CONNECT","url":"` + req.Host + `"}`)}}
	decision := h.scopeJudge.JudgeScopeConnect(ScopeRequest{
		Invocation: invocation, Call: call,
		Operation: lease.operation,
	})
	if !decision.Judged || decision.Action == ActionRecord {
		return nil
	}
	if decision.Hold != nil && decision.Hold(context.Background()) {
		return nil
	}
	reason := decision.Reason
	if reason == "" {
		reason = "范围外 CONNECT"
	}
	return fmt.Errorf("范围外目标拒绝建立隧道：%s", reason)
}
