package fence

import (
	"encoding/json"
	"net/http"
	"testing"

	aop "github.com/chainreactors/cyber/aop"

	"github.com/chainreactors/cyber/exts/4zfence/scoperules"
)

// The scope-judge policy pieces that moved here in E3 (the proxy keeps only
// the seam): the control-plane exemption, the passive Sec-Fetch-Dest
// reading, and the 403 refusal body. They were upstream-adjacent behavior in
// tools/proxy before; the tables below pin the semantics that did not move.

func TestControlPlaneExemptionIsPlatformPlumbing(t *testing.T) {
	// The exemption covers exactly the platform's own endpoint — the server
	// URL's host:port, spelled as configured. Every other endpoint is a
	// target: judged and captured, on loopback too, in every other spelling —
	// the name-form equivalence is the matching that leaked the exemption to
	// loopback targets before 2026-11-30 (then: the whole loopback family
	// counted as the platform whenever the server URL was loopback, so a
	// loopback target's plaintext HTTP never reached the judge or the capture
	// while the same address over HTTPS was judged at the CONNECT stage).
	tables := []struct {
		name   string
		server string
		exempt []string
		judged []string
	}{
		{
			name:   "loopback literal platform",
			server: "http://127.0.0.1:8080",
			exempt: []string{
				"http://127.0.0.1:8080/api/intents/in_x/run",
				"http://127.0.0.1:8080",
				"HTTP://127.0.0.1:8080/x",
			},
			judged: []string{
				"http://127.0.0.1:9999/admin", // another loopback port: a target
				"http://127.0.0.1/admin",      // port 80: not the platform's
				"http://127.0.0.2:8080/admin", // another loopback literal: a target
				"http://[::1]:8080/admin",     // the platform serves on 127.0.0.1
				"http://localhost:8080/admin", // a name-form: not known to be the platform
				"https://example.com:8080/x",  // a foreign host at the same port
				"http://127.0.0.1:8080.evil.test/",
			},
		},
		{
			name:   "localhost platform",
			server: "http://localhost:8080",
			exempt: []string{
				"http://localhost:8080/api/facts",
				"http://LOCALHOST:8080/x",
			},
			judged: []string{
				"http://127.0.0.1:8080/admin", // a literal: not known to be the platform
				"http://[::1]:8080/admin",
				"http://127.0.0.2:8080/admin",
				"http://localhost:9999/admin",
			},
		},
		{
			name:   "foreign host with scheme default port",
			server: " HTTPS://Ctrl.Example ",
			exempt: []string{
				"https://ctrl.example/api/facts",
				"https://ctrl.example:443/x",
			},
			judged: []string{
				"http://ctrl.example/x",       // port 80: a different endpoint
				"https://ctrl.example:8443/x", // an explicit different port
				"https://sub.ctrl.example/x",
			},
		},
	}
	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			exempt := ControlPlaneExemption(table.server)
			for _, u := range table.exempt {
				if !exempt(u) {
					t.Fatalf("platform endpoint judged: %s", u)
				}
			}
			for _, u := range table.judged {
				if exempt(u) {
					t.Fatalf("target endpoint exempt: %s", u)
				}
			}
		})
	}
	// A server URL without a host (or one that does not parse) exempts
	// nothing, and an empty or hostless request URL is never exempt.
	for _, server := range []string{"", "   ", "file:///opt/data", "://broken"} {
		if exempt := ControlPlaneExemption(server); exempt("http://127.0.0.1:80/x") || exempt("") {
			t.Fatalf("server %q exempted something", server)
		}
	}
	none := ControlPlaneExemption("http://127.0.0.1:8080")
	for _, u := range []string{"", "not a url", "/path/only"} {
		if none(u) {
			t.Fatalf("request URL %q exempt", u)
		}
	}
}

func TestControlPlaneExemptionCoversTheProductAPIBase(t *testing.T) {
	// 4zrcin's local host serves the Hub on one loopback port and the console
	// API on another; session tools call the console base, so that endpoint is
	// platform plumbing too. Failure mode: every /agent/... bookkeeping call
	// was judged and captured (Authorization header included) because only the
	// Hub endpoint matched.
	t.Setenv("ZRCIN_CONTROL_PLANE_URL", "http://127.0.0.1:8090")
	exempt := ControlPlaneExemption("http://127.0.0.1:18766")
	for _, u := range []string{
		"http://127.0.0.1:8090/agent/p-1/api/facts?intent=in_1&kind=playbook",
		"http://127.0.0.1:8090/runs/r_1/events/tail",
		"http://127.0.0.1:18766/aop/x",
	} {
		if !exempt(u) {
			t.Fatalf("platform endpoint judged: %s", u)
		}
	}
	for _, u := range []string{
		"http://127.0.0.1:8091/agent/p-1/api/facts", // another loopback port
		"http://localhost:8090/agent/p-1/api/facts", // another spelling
		"http://127.0.0.1:8090.evil.test/x",
	} {
		if exempt(u) {
			t.Fatalf("target endpoint exempt: %s", u)
		}
	}
}

func TestScopeRequestPassiveReadsFetchDest(t *testing.T) {
	call := func(arguments string) *aop.ToolCall {
		return &aop.ToolCall{Arguments: &aop.EncodedValue{Data: []byte(arguments)}}
	}
	for arguments, want := range map[string]bool{
		`{"dest":"script"}`:   true,
		`{"dest":"STYLE"}`:    true,
		`{"dest":" image "}`:  true,
		`{"dest":"document"}`: false,
		`{"dest":""}`:         false,
		// The legacy wire format carries the judge's verdict directly.
		`{"passive":true}`:                   true,
		`{}`:                                 false,
		`{"dest":"document","passive":true}`: false,
	} {
		if got := scopeRequestPassive(call(arguments)); got != want {
			t.Fatalf("scopeRequestPassive(%s) = %v, want %v", arguments, got, want)
		}
	}
}

// The refusal body explains itself (fork patch 34): pending marks the
// allowlist fallback only, and the reason carries the verdict prose.
func TestScopeRefusalBody(t *testing.T) {
	verdict := scoperules.Verdict{Action: scoperules.ActionReview, Reason: "范围外",
		DefaultMissed: true}
	refusal := scopeRefusal("https://outside.test/app.js", verdict)
	if refusal.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", refusal.StatusCode)
	}
	if got, want := refusal.Header.Get("Content-Type"), "application/json"; got != want {
		t.Fatalf("content type = %q, want %q", got, want)
	}
	var body struct {
		Error   string `json:"error"`
		Host    string `json:"host"`
		Reason  string `json:"reason"`
		Pending bool   `json:"pending"`
	}
	if err := json.Unmarshal(refusal.Body, &body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if body.Error != "scope_rules_refused" || body.Host != "outside.test" || body.Reason != "范围外" || !body.Pending {
		t.Fatalf("refusal body = %+v", body)
	}
	// An explicit review row is not the allowlist fallback: no pending mark.
	explicit := scoperules.Verdict{Action: scoperules.ActionReview, Reason: "敏感"}
	body = struct {
		Error   string `json:"error"`
		Host    string `json:"host"`
		Reason  string `json:"reason"`
		Pending bool   `json:"pending"`
	}{}
	if err := json.Unmarshal(scopeRefusal("https://inside.test/x", explicit).Body, &body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if body.Pending {
		t.Fatalf("explicit review row marked pending: %+v", body)
	}
}
