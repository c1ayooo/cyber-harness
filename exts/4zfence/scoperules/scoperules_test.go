package scoperules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

const validSet = `{
  "enabled": true,
  "default_action": "review",
  "shadow": false,
  "rules": [
    {"id": "sr-1", "action": "record", "method": "GET", "host": "api.example.com", "path_prefix": "/v1/"},
    {"id": "sr-2", "action": "block", "method": "*", "host": "*.internal.example", "path_prefix": ""},
    {"id": "sr-3", "action": "review", "method": "POST|DELETE", "host": "*", "path_prefix": "/admin"}
  ]
}`

func TestParseAcceptsAndNormalizes(t *testing.T) {
	set, err := Parse([]byte(validSet))
	if err != nil {
		t.Fatal(err)
	}
	if !set.Enabled || len(set.Rules) != 3 {
		t.Fatalf("set = %+v", set)
	}
	if set.Rules[2].Method != "POST|DELETE" {
		t.Fatalf("method not normalized: %q", set.Rules[2].Method)
	}
}

func TestParseRejectsInvalidSets(t *testing.T) {
	// Document-level problems refuse the whole set.
	for name, raw := range map[string]string{
		"malformed json":     `{`,
		"bad default action": `{"enabled":true,"default_action":"steal"}`,
		// manyRules closes the array itself; appending another "]" here would
		// fail on JSON syntax instead of the row cap (the old case did).
		"too many rows": `{"enabled":true,"default_action":"record","rules":[` + manyRules(maxRules+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(raw)); err == nil {
				t.Fatalf("Parse accepted %s", name)
			}
		})
	}
}

// Row-level problems drop the ROW with a warning; the rest of the table
// judges (红队 H33: one undecodable row used to cost the session its whole
// fence, traffic and command together).
func TestParseDropsInvalidRowsKeepsTheRest(t *testing.T) {
	set, err := Parse([]byte(`{"enabled":true,"default_action":"review","rules":[
		{"id":"sr-ok","action":"record","method":"*","host":"ok.test","path_prefix":"/"},
		{"id":"sr-bad","action":"hold","host":"a.com","path_prefix":"/"},
		{"id":"sr-nohost","action":"record"},
		{"id":"sr-path","action":"record","host":"b.com","path_prefix":"api"}],
	 "command":{"enabled":true,"default_action":"review","rules":[
		{"id":"cf-ok","action":"record","target":"10.0.0.0/8","content":"*"},
		{"id":"cf-bad","action":"block","target":"srv_db.corp","content":"*"}]}}`))
	if err != nil {
		t.Fatalf("row-tolerant parse: %v", err)
	}
	if len(set.Rules) != 1 || set.Rules[0].ID != "sr-ok" {
		t.Fatalf("traffic rows = %+v", set.Rules)
	}
	if len(set.Command.Rules) != 1 || set.Command.Rules[0].ID != "cf-ok" {
		t.Fatalf("command rows = %+v", set.Command.Rules)
	}
	if len(set.Warnings) != 3 {
		t.Fatalf("traffic warnings = %v", set.Warnings)
	}
	if len(set.Command.Warnings) != 1 {
		t.Fatalf("command warnings = %v", set.Command.Warnings)
	}
}

func manyRules(n int) string {
	out := ""
	for i := 0; i < n; i++ {
		if i > 0 {
			out += ","
		}
		row, _ := json.Marshal(Rule{ID: "r", Action: ActionRecord, Host: "a.com"})
		out += string(row)
	}
	return out + "]}"
}

func TestJudgeFirstHitWins(t *testing.T) {
	set, err := Parse([]byte(validSet))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		method, url string
		wantAction  string
		wantRule    string
	}{
		{"GET", "https://api.example.com/v1/users", ActionRecord, "sr-1"},
		{"GET", "https://api.example.com/v2/users", ActionReview, ""},  // miss row 1 → default
		{"POST", "https://api.example.com/v1/users", ActionReview, ""}, // method mismatch → default
		{"POST", "http://other.internal.example/x", ActionBlock, "sr-2"},
		// One domain row covers the bare host too (fork patch 26): the operator
		// fencing *.internal.example fenced internal.example with it.
		{"GET", "http://internal.example/x", ActionBlock, "sr-2"},
		{"POST", "https://anything.test/admin/login", ActionReview, "sr-3"},
		{"DELETE", "https://anything.test/admin", ActionReview, "sr-3"},
		{"DELETE", "https://anything.test/administrator", ActionReview, "sr-3"}, // prefix, not segment match
		{"PUT", "https://anything.test/other", ActionReview, ""},
	}
	for _, tc := range cases {
		verdict, judged := set.Judge(tc.method, tc.url)
		if !judged {
			t.Fatalf("%s %s: not judged", tc.method, tc.url)
		}
		if verdict.Action != tc.wantAction || verdict.RuleID != tc.wantRule {
			t.Errorf("%s %s = %s/%q, want %s/%q", tc.method, tc.url, verdict.Action, verdict.RuleID, tc.wantAction, tc.wantRule)
		}
	}
}

// A deny row compared against the raw string lets encodings, dot segments,
// redundant slashes and path parameters hide the path the server will act
// on — the server reads every one of these forms as /admin, so the fence
// must hit whichever form says so. Before the fix all of them bypassed the
// /admin deny row into the record row below it.
func TestJudgeDenyRowMatchesCanonicalPath(t *testing.T) {
	set := &Set{Enabled: true, DefaultAction: ActionRecord, Rules: []Rule{
		{ID: "adm", Action: ActionBlock, Method: "*", Host: "t.example", PathPrefix: "/admin"},
		{ID: "rest", Action: ActionRecord, Method: "*", Host: "t.example"},
	}}
	for _, path := range []string{
		"/admin",
		"/%61dmin",
		"/adm%69n",
		"/./admin",
		"/x/../admin",
		"//admin",
		"/;/admin",
		"/%2fadmin",
		"/%2e/admin",
		"/admin/users",
		"/admin;x=1",
	} {
		verdict, judged := set.Judge("GET", "https://t.example"+path)
		if !judged || verdict.Action != ActionBlock || verdict.RuleID != "adm" {
			t.Errorf("%s = %+v judged=%v, want block/adm", path, verdict, judged)
		}
	}
}

// An allow row compared against the raw string lets relative traversal land
// inside its prefix: the server reads /api/../admin as /admin, outside
// /api/, so the row must exclude the canonical form too. Before the fix all
// of these hit the allow row and took record instead of the default action.
func TestJudgeAllowRowExcludesCanonicalEscape(t *testing.T) {
	set := &Set{Enabled: true, DefaultAction: ActionReview, Rules: []Rule{
		{ID: "api", Action: ActionRecord, Method: "*", Host: "t.example", PathPrefix: "/api/"},
	}}
	for _, path := range []string{
		"/api/../admin",
		"/api/%2e%2e/admin",
		"/api//../admin",
		"/api/%2f..%2fadmin",
		"/api/;/../admin",
		"/api/../../etc/passwd",
		"/api/..%2f..%2fadmin",
		"/api/\\..\\admin",
		"/api/v1/../../../admin",
	} {
		verdict, judged := set.Judge("GET", "https://t.example"+path)
		if !judged || verdict.RuleID != "" || !verdict.DefaultMissed {
			t.Errorf("%s = %+v judged=%v, want the default action", path, verdict, judged)
		}
	}
	// /api/./admin canonicalizes to /api/admin, inside the allow range, so
	// it must stay record: excluding traversal spellings must not push a
	// normal dot segment within range to the default action.
	if verdict, judged := set.Judge("GET", "https://t.example/api/./admin"); !judged || verdict.Action != ActionRecord || verdict.RuleID != "api" {
		t.Errorf("/api/./admin = %+v judged=%v, want record/api", verdict, judged)
	}
	// Plain allowed paths and query-string spellings are unaffected by
	// canonicalization.
	for _, path := range []string{"/api/v1", "/api/", "/api/v1?x=1"} {
		verdict, judged := set.Judge("GET", "https://t.example"+path)
		if !judged || verdict.Action != ActionRecord || verdict.RuleID != "api" {
			t.Errorf("%s = %+v judged=%v, want record/api", path, verdict, judged)
		}
	}
}

// One domain row covers the bare host and every subdomain (fork patch 26),
// whatever spelling the row carried: an exact host, the "*." form and the
// legacy "." form all land on the same comparison, so the control plane can
// canonicalize "*.example.com" onto "example.com" without changing behavior.
func TestJudgeHostForms(t *testing.T) {
	set := func(host string) *Set {
		return &Set{Enabled: true, DefaultAction: ActionRecord, Rules: []Rule{
			{ID: "row", Action: ActionBlock, Method: "*", Host: host},
		}}
	}
	for _, host := range []string{"example.com", "*.example.com", ".example.com"} {
		s := set(host)
		if verdict, _ := s.Judge("GET", "https://example.com/x"); verdict.Action != ActionBlock {
			t.Fatalf("row %q did not match the bare host: %+v", host, verdict)
		}
		if verdict, _ := s.Judge("GET", "https://sub.example.com/x"); verdict.Action != ActionBlock {
			t.Fatalf("row %q did not match a subdomain: %+v", host, verdict)
		}
		if verdict, _ := s.Judge("GET", "https://example.org/x"); verdict.Action != ActionRecord {
			t.Fatalf("row %q leaked outside its domain: %+v", host, verdict)
		}
		// A longer domain sharing the textual suffix is not a subdomain.
		if verdict, _ := s.Judge("GET", "https://notexample.com/x"); verdict.Action != ActionRecord {
			t.Fatalf("row %q matched a suffix-only domain: %+v", host, verdict)
		}
	}
}

// The row cap mirrors the control plane's rule-table limit; 512 rows parse.
func TestParseAcceptsUpToTheCap(t *testing.T) {
	raw := `{"enabled":true,"default_action":"record","rules":[` + manyRules(maxRules)
	if _, err := Parse([]byte(raw)); err != nil {
		t.Fatalf("Parse rejected a %d-row set: %v", maxRules, err)
	}
}

// The default-miss verdict carries the flag the control plane routes on
// (spec #1 工单4): a miss refuses and queues the asset for the operator's
// decision, so the sidecar must say "this was the fallback" — a refusal that
// looks like an explicit row's verdict would be indistinguishable from one
// the operator wrote by hand.
func TestJudgeMarksDefaultMiss(t *testing.T) {
	set := &Set{Enabled: true, DefaultAction: ActionReview, Rules: []Rule{
		{ID: "row", Action: ActionRecord, Method: "*", Host: "allowed.test"},
	}}
	verdict, judged := set.Judge("GET", "https://allowed.test/x")
	if !judged || verdict.DefaultMissed || verdict.RuleID != "row" {
		t.Fatalf("hit verdict = %+v judged=%v", verdict, judged)
	}
	verdict, judged = set.Judge("GET", "https://unknown.test/x")
	if !judged || verdict.Action != ActionReview || verdict.RuleID != "" || !verdict.DefaultMissed {
		t.Fatalf("miss verdict = %+v judged=%v", verdict, judged)
	}
}

// The CONNECT judge is host-form: a row passes the tunnel on its host alone
// (whatever method/path it refines — the tunnel cannot see them), CIDR rows
// match literal IPs directly and hostnames through the cached resolver, and
// an unmatched tunnel takes the default action with the default-miss flag
// (fork patch 31).
func TestJudgeConnectHostForm(t *testing.T) {
	set := &Set{Enabled: true, DefaultAction: ActionReview, Rules: []Rule{
		{ID: "host-row", Action: ActionRecord, Method: "GET", Host: "allowed.test"},
		{ID: "cidr-row", Action: ActionRecord, Method: "*", Host: "10.0.0.0/8"},
	}}
	verdict, judged := set.JudgeConnect("allowed.test:443")
	if !judged || verdict.Action != ActionRecord || verdict.RuleID != "host-row" || verdict.DefaultMissed {
		t.Fatalf("hostname row: verdict=%+v judged=%v", verdict, judged)
	}
	verdict, judged = set.JudgeConnect("10.1.2.3:443")
	if !judged || verdict.Action != ActionRecord || verdict.RuleID != "cidr-row" {
		t.Fatalf("literal IP against a CIDR row: verdict=%+v judged=%v", verdict, judged)
	}
	verdict, judged = set.JudgeConnect("unknown.test:443")
	if !judged || verdict.Action != ActionReview || !verdict.DefaultMissed {
		t.Fatalf("unmatched tunnel: verdict=%+v judged=%v", verdict, judged)
	}
}

func TestJudgeDisabledAndShadow(t *testing.T) {
	disabled := &Set{Enabled: false, DefaultAction: ActionBlock}
	if _, judged := disabled.Judge("GET", "https://a.com/"); judged {
		t.Fatal("disabled set judged a request")
	}
	shadow := &Set{Enabled: true, Shadow: true, DefaultAction: ActionBlock}
	verdict, judged := shadow.Judge("GET", "https://a.com/")
	if !judged || verdict.Action != ActionBlock || !verdict.Shadow {
		t.Fatalf("shadow verdict = %+v judged=%v", verdict, judged)
	}
}

func TestSessionStoreReplacesPerTurn(t *testing.T) {
	if err := testStore.SetRules("sess-1", []byte(validSet)); err != nil {
		t.Fatal(err)
	}
	if verdict, judged := testStore.JudgeSession("sess-1", "GET", "https://api.example.com/v1/x"); !judged || verdict.Action != ActionRecord {
		t.Fatalf("registered set not judged: %+v judged=%v", verdict, judged)
	}
	// The control plane re-sends the set every turn; the newest one wins.
	next := `{"enabled":true,"default_action":"record","rules":[]}`
	if err := testStore.SetRules("sess-1", []byte(next)); err != nil {
		t.Fatal(err)
	}
	if verdict, judged := testStore.JudgeSession("sess-1", "GET", "https://api.example.com/v1/x"); !judged || verdict.Action != ActionRecord {
		t.Fatalf("replaced set not judged: %+v judged=%v", verdict, judged)
	}
	// An invalid set is refused and leaves the previous one untouched.
	if err := testStore.SetRules("sess-1", []byte(`{"enabled":true,"default_action":"nope"}`)); err == nil {
		t.Fatal("invalid set accepted")
	}
	if _, judged := testStore.JudgeSession("sess-1", "GET", "https://api.example.com/v1/x"); !judged {
		t.Fatal("invalid set wiped the previous rules")
	}
	// Unknown sessions are never judged.
	if _, judged := testStore.JudgeSession("sess-unknown", "GET", "https://a.com/"); judged {
		t.Fatal("unregistered session judged")
	}
}

// The CIDR branch (fork patch 23a): "10.0.0.0/8" rows match the target's
// resolved address; every failure mode is a miss, never an invented verdict.
func TestJudgeCIDRHosts(t *testing.T) {
	t.Cleanup(func() {
		lookupHost = func(ctx context.Context, host string) ([]string, error) {
			return net.DefaultResolver.LookupHost(ctx, host)
		}
	})

	set := func(host string) *Set {
		s, err := Parse([]byte(`{"enabled":true,"default_action":"record","rules":[{"id":"c1","action":"block","method":"*","host":"` + host + `","path_prefix":"/"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	verdict := func(host string) (Verdict, bool) {
		return set("10.0.0.0/8").Judge("GET", "http://"+host+"/a")
	}

	// IP-literal hosts match directly, in and out of the block.
	if v, judged := verdict("10.1.2.3"); !judged || v.Action != "block" {
		t.Fatalf("in-block literal: verdict=%+v judged=%v", v, judged)
	}
	if v, judged := verdict("192.168.1.1"); !judged || v.Action != "record" {
		t.Fatalf("out-of-block literal must fall through to default: verdict=%+v judged=%v", v, judged)
	}
	// Hostnames resolve: a resolved address inside the block matches.
	lookupHost = func(ctx context.Context, host string) ([]string, error) {
		return []string{"10.9.9.9"}, nil
	}
	if v, judged := verdict("target.example.com"); !judged || v.Action != "block" {
		t.Fatalf("resolved in-block: verdict=%+v judged=%v", v, judged)
	}
	// Resolution failure is a miss, not an error verdict.
	lookupHost = func(ctx context.Context, host string) ([]string, error) {
		return nil, context.DeadlineExceeded
	}
	if v, judged := verdict("dark.example.com"); !judged || v.Action != "record" {
		t.Fatalf("unresolvable host must fall through: verdict=%+v judged=%v", v, judged)
	}
	// IPv6 blocks and zones.
	s6, err := Parse([]byte(`{"enabled":true,"default_action":"record","rules":[{"id":"c6","action":"block","method":"*","host":"fe80::/16","path_prefix":"/"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if v, judged := s6.Judge("GET", "http://[fe80::1]:8080/x"); !judged || v.Action != "block" {
		t.Fatalf("ipv6 in-block: verdict=%+v judged=%v", v, judged)
	}
	// A row the node cannot parse as a CIDR is dropped at Parse (with a
	// warning), so the request takes the default action — never an invented
	// verdict from a half-judged row.
	if v, judged := set("not-a-cidr/x").Judge("GET", "http://10.0.0.1/"); !judged || v.Action != "record" {
		t.Fatalf("malformed row must fall through: verdict=%+v judged=%v", v, judged)
	}
}

// The DNS cache behind the CIDR branch: repeated lookups hit the cache (the
// stub is called once), entries expire, and the cache is bounded.
func TestResolveHostCache(t *testing.T) {
	original := lookupHost
	t.Cleanup(func() { lookupHost = original })
	dnsMu.Lock()
	dnsCache = map[string]dnsEntry{}
	dnsRing = nil
	dnsMu.Unlock()

	calls := 0
	lookupHost = func(ctx context.Context, host string) ([]string, error) {
		calls++
		return []string{"10.0.0.1"}, nil
	}
	for i := 0; i < 3; i++ {
		if addrs := resolveHost("cached.example.com"); len(addrs) != 1 {
			t.Fatalf("resolve %d returned %v", i, addrs)
		}
	}
	if calls != 1 {
		t.Fatalf("cache miss on repeat lookup: calls=%d", calls)
	}
	dnsMu.Lock()
	dnsCache["cached.example.com"] = dnsEntry{expires: time.Now().Add(-time.Minute)}
	dnsMu.Unlock()
	resolveHost("cached.example.com")
	if calls != 2 {
		t.Fatalf("expired entry did not re-resolve: calls=%d", calls)
	}
}

// A child session (a subagent's fresh id) inherits the parent's registered
// rule set (fork patch 33): the control plane registers per session at
// RunTurnRequest time, a channel the child's turns never see. A parent with
// nothing registered inherits nothing, and empty/self ids are no-ops.
func TestInheritSessionRules(t *testing.T) {
	if err := testStore.SetRules("sess-parent", []byte(`{"enabled":true,"default_action":"record","rules":[{"id":"sr-1","action":"block","method":"*","host":"blocked.test"}]}`)); err != nil {
		t.Fatal(err)
	}
	testStore.InheritSessionRules("sess-parent", "sess-child")
	verdict, judged := testStore.JudgeSession("sess-child", "GET", "http://blocked.test/x")
	if !judged || verdict.Action != ActionBlock || verdict.RuleID != "sr-1" {
		t.Fatalf("child verdict = %+v judged=%v", verdict, judged)
	}
	if v, judged := testStore.JudgeSession("sess-child", "GET", "http://other.test/x"); !judged || !v.DefaultMissed {
		t.Fatalf("child fallback = %+v judged=%v", v, judged)
	}

	// A parent that never registered fences nothing.
	testStore.InheritSessionRules("sess-ghost", "sess-orphan")
	if _, judged := testStore.JudgeSession("sess-orphan", "GET", "http://x/"); judged {
		t.Fatal("unknown parent registered rules on the child")
	}

	// Empty and self ids are no-ops, not panics and not registrations.
	testStore.InheritSessionRules("", "sess-x")
	testStore.InheritSessionRules("sess-parent", "")
	testStore.InheritSessionRules("sess-parent", "sess-parent")
	if _, judged := testStore.JudgeSession("sess-x", "GET", "http://x/"); judged {
		t.Fatal("empty parent registered rules")
	}
}

// canonicalPath one step at a time: the query string is appended back
// verbatim, percent-decoding runs once (a decoded / and . must be visible
// to the later steps), a failed decode keeps the original, backslashes are
// slashes, consecutive slashes merge, path parameters strip off (a segment
// left empty drops), dot segments resolve (.. at the root drops), the
// result always starts with /, and the empty input lands on /.
func TestCanonicalPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "/"},
		{"/", "/"},
		{"//", "/"},
		{"?x=1", "/?x=1"},
		{"/a?x=1", "/a?x=1"},
		{"/x/../admin?y=1", "/admin?y=1"},
		{"/%61dmin", "/admin"},
		{"/adm%69n", "/admin"},
		{"/%2fadmin", "/admin"},
		{"/%2e/admin", "/admin"},
		{"/a/%2e%2e/b", "/b"},
		{"/%zz", "/%zz"},
		{"/a%2zzb", "/a%2zzb"},
		{"\\a\\..\\b", "/b"},
		{"/a//b///c", "/a/b/c"},
		{"/a;x=1/b;y", "/a/b"},
		{"/;/admin", "/admin"},
		{"/;/", "/"},
		{"/a/./b", "/a/b"},
		{"/a/../b", "/b"},
		{"/..", "/"},
		{"/../..", "/"},
		{"/../../x", "/x"},
		{"/api/", "/api/"},
		{"/api/./", "/api/"},
		{"/x/../", "/"},
	}
	for _, tc := range cases {
		if got := canonicalPath(tc.in); got != tc.want {
			t.Errorf("canonicalPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The table holds only live sessions (fork fix, P1-0): a NEW session beyond
// the capacity is refused with ErrCapacity instead of silently evicting the
// oldest entry — eviction unfenced a live session with no log. An existing
// session re-registering is never refused, and DropSession frees the slot so
// a later session fits again.
// drainSessionStore swaps in a fresh store so a capacity test starts from a
// known state (4zdesign/19 E3-4: no package-level table to empty).
func drainSessionStore(t *testing.T) {
	testStore = NewStore()
	// The cleanup restores a fresh store for the tests that follow.
	t.Cleanup(func() { testStore = NewStore() })
}

func TestCapacityRefusesNewSessionInsteadOfEvicting(t *testing.T) {
	drainSessionStore(t)
	raw := []byte(`{"enabled":true,"default_action":"record","rules":[{"id":"sr-cap","action":"block","method":"*","host":"cap.test"}]}`)
	first := "sess-cap-000"
	for i := 0; i < maxSessions; i++ {
		if err := testStore.SetRules(fmt.Sprintf("sess-cap-%03d", i), raw); err != nil {
			t.Fatalf("registration %d failed: %v", i, err)
		}
	}
	// The first session still judges: nothing was evicted behind its back.
	if verdict, judged := testStore.JudgeSession(first, "GET", "https://cap.test/x"); !judged || verdict.Action != ActionBlock {
		t.Fatalf("oldest session was evicted or unfenced: %+v judged=%v", verdict, judged)
	}
	if err := testStore.SetRules("sess-cap-overflow", raw); !errors.Is(err, ErrCapacity) {
		t.Fatalf("overflow error = %v, want ErrCapacity", err)
	}
	// An existing session re-registering past the (full) ring is a refresh,
	// never a refusal.
	if err := testStore.SetRules(first, raw); err != nil {
		t.Fatalf("existing session refused on re-registration: %v", err)
	}

	// Closing the first session frees its slot; the overflow session fits and
	// judges, and the closed one stops.
	testStore.DropSession(first)
	if _, judged := testStore.JudgeSession(first, "GET", "https://cap.test/x"); judged {
		t.Fatal("dropped session still judges")
	}
	if err := testStore.SetRules("sess-cap-overflow", raw); err != nil {
		t.Fatalf("registration after a drop failed: %v", err)
	}
	if verdict, judged := testStore.JudgeSession("sess-cap-overflow", "GET", "https://cap.test/x"); !judged || verdict.Action != ActionBlock {
		t.Fatalf("overflow session after a drop = %+v judged=%v", verdict, judged)
	}
	// Cleanup: drop everything this test registered so later tests start clean.
	for i := 0; i < maxSessions; i++ {
		testStore.DropSession(fmt.Sprintf("sess-cap-%03d", i))
	}
	testStore.DropSession("sess-cap-overflow")
}

// DNS is case-blind and one trailing dot is the same fully qualified
// host, but hostMatches compared the request host verbatim — a deny row (and
// the instance deny list behind the same matcher) silently passed on
// "Denied.Example" or "denied.example." while the bare lowercase spelling
// blocked. Every spelling variant of the row's own domain must hit the row,
// over HTTP and CONNECT alike.
func TestJudgeCanonicalHostSpellings(t *testing.T) {
	set, err := Parse([]byte(`{"enabled":true,"default_action":"record","rules":[
		{"id":"deny","action":"block","method":"*","host":"denied.example","path_prefix":"/"},
		{"id":"rest","action":"record","method":"*","host":"*","path_prefix":"/"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, rawURL := range []string{
		"http://Denied.Example/x",     // the case the DNS sees is not the case the URL carries
		"http://denied.example./x",    // fully qualified form, same host
		"http://sub.DENIED.example/x", // subdomain of the row, in mixed case
	} {
		if verdict, judged := set.Judge("GET", rawURL); !judged || verdict.Action != ActionBlock || verdict.RuleID != "deny" {
			t.Fatalf("%s = %+v judged=%v, want block/deny", rawURL, verdict, judged)
		}
	}
	for _, raw := range []string{"Denied.Example:443", "denied.example.:443"} {
		if verdict, judged := set.JudgeConnect(raw); !judged || verdict.Action != ActionBlock || verdict.RuleID != "deny" {
			t.Fatalf("CONNECT %s = %+v judged=%v, want block/deny", raw, verdict, judged)
		}
	}
}

// The other direction: canonicalization must only fold the host's
// spelling, not bend CIDR judgement — a record row keeps passing its range
// and an IPv6 literal in uppercase hex still hits its row.
func TestJudgeCIDRRowsUnaffectedByCanonicalHost(t *testing.T) {
	allow, err := Parse([]byte(`{"enabled":true,"default_action":"review","rules":[
		{"id":"lan","action":"record","method":"*","host":"10.0.0.0/8","path_prefix":"/"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if verdict, judged := allow.Judge("GET", "http://10.0.0.5/"); !judged || verdict.Action != ActionRecord || verdict.DefaultMissed {
		t.Fatalf("in-range host must keep passing: verdict=%+v judged=%v", verdict, judged)
	}
	v6, err := Parse([]byte(`{"enabled":true,"default_action":"review","rules":[
		{"id":"v6","action":"block","method":"*","host":"2001:db8::/32","path_prefix":"/"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if verdict, judged := v6.Judge("GET", "http://[2001:DB8::1]/"); !judged || verdict.Action != ActionBlock || verdict.RuleID != "v6" {
		t.Fatalf("uppercase IPv6 literal must hit its row: verdict=%+v judged=%v", verdict, judged)
	}
}

// CanonicalHost folds exactly the three spellings DNS cannot tell apart and
// nothing else: case, surrounding whitespace, one trailing dot. A second dot
// stays (only a fully qualified form carries one), and the empty host stays
// empty — the caller treats it as unparsable, never as a match.
func TestCanonicalHost(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"A.Example.COM.", "a.example.com"},
		{" a.example.com ", "a.example.com"},
		{"a.example.com..", "a.example.com."},
		{"", ""},
	} {
		if got := CanonicalHost(tc.in); got != tc.want {
			t.Errorf("CanonicalHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// Two CIDR spellings used to survive Parse as rows that judge nothing. A
// prefix the node cannot parse ("1.2.3.4/024") fell through to the
// exact-hostname comparison at match time, which can only miss; an
// IPv4-mapped prefix ("::ffff:10.0.0.0/104") parses but can never match,
// because the request address is unmapped before the containment check and
// the address families then differ. The parser now drops the first kind with
// a warning (the same row-level tolerance as the other unusable shapes) and
// rewrites the second onto the plain IPv4 prefix it names, so the row does
// what its author wrote instead of looking like coverage.
func TestParseNormalizesCIDRRows(t *testing.T) {
	set, err := Parse([]byte(`{"enabled":true,"default_action":"record","rules":[
		{"id":"mapped","action":"record","method":"*","host":"::FFFF:10.0.0.0/104","path_prefix":"/"},
		{"id":"lan","action":"record","method":"*","host":"10.0.0.0/8","path_prefix":"/"},
		{"id":"v6","action":"record","method":"*","host":"2001:db8::/32","path_prefix":"/"},
		{"id":"broken","action":"record","method":"*","host":"1.2.3.4/024","path_prefix":"/"}]}`))
	if err != nil {
		t.Fatalf("row-tolerant parse: %v", err)
	}
	// The broken row is dropped, the other three keep their order.
	ids := make([]string, 0, len(set.Rules))
	for _, rule := range set.Rules {
		ids = append(ids, rule.ID)
	}
	if len(ids) != 3 || ids[0] != "mapped" || ids[1] != "lan" || ids[2] != "v6" {
		t.Fatalf("traffic rows = %v", ids)
	}
	if set.Rules[0].Host != "10.0.0.0/8" {
		t.Fatalf("mapped prefix not rewritten: %q", set.Rules[0].Host)
	}
	if set.Rules[1].Host != "10.0.0.0/8" || set.Rules[2].Host != "2001:db8::/32" {
		t.Fatalf("ordinary CIDR rows must pass through untouched: %+v", set.Rules)
	}
	// Exactly two warnings: the rewrite of the mapped row and the drop of the
	// unparsable one, both naming the row.
	if len(set.Warnings) != 2 {
		t.Fatalf("warnings = %v", set.Warnings)
	}
	if !strings.Contains(set.Warnings[0], "mapped") ||
		!strings.Contains(set.Warnings[0], "::ffff:10.0.0.0/104") ||
		!strings.Contains(set.Warnings[0], "10.0.0.0/8") {
		t.Fatalf("rewrite warning = %q", set.Warnings[0])
	}
	if !strings.Contains(set.Warnings[1], "broken") {
		t.Fatalf("drop warning = %q", set.Warnings[1])
	}
	// The rewritten row judges like the IPv4 prefix it became: in-range hosts
	// hit it, out-of-range hosts fall to the default.
	if verdict, judged := set.Judge("GET", "http://10.0.0.5/"); !judged || verdict.RuleID != "mapped" || verdict.DefaultMissed {
		t.Fatalf("in-range host after rewrite = %+v judged=%v", verdict, judged)
	}
	if verdict, judged := set.Judge("GET", "http://192.168.1.1/"); !judged || !verdict.DefaultMissed || verdict.RuleID != "" {
		t.Fatalf("out-of-range host must miss the rewritten row: %+v judged=%v", verdict, judged)
	}
}
