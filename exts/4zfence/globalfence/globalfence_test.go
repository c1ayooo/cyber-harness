package globalfence

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const validSet = `{
  "enabled_commands": true,
  "commands": [
    {"id": "gf-1", "pattern": "rm\\s+-rf\\s+/", "desc": "递归强删根目录", "action": "deny"},
    {"id": "gf-2", "pattern": "^curl\\b", "desc": "外联 curl", "action": "review"}
  ],
  "enabled_domains": true,
  "domains": [
    {"id": "gf-10", "host": "gov.cn"},
    {"id": "gf-11", "host": "10.0.0.0/8"}
  ]
}`

// One instance fence registers per session the turn belongs to; a disabled
// list keeps its rows but hits nothing, and the judges read the newest set.
func TestParseAndJudge(t *testing.T) {
	if err := testStore.SetRules("sess-g", []byte(validSet)); err != nil {
		t.Fatal(err)
	}
	if rule, hit := testStore.JudgeCommand("sess-g", "rm -rf / --no-preserve-root"); !hit || rule.ID != "gf-1" || rule.Action != ActionDeny {
		t.Fatalf("command deny = %+v hit=%v", rule, hit)
	}
	if rule, hit := testStore.JudgeCommand("sess-g", "curl https://example.test"); !hit || rule.Action != ActionReview {
		t.Fatalf("command review = %+v hit=%v", rule, hit)
	}
	if _, hit := testStore.JudgeCommand("sess-g", "gogo -i 10.0.0.1"); hit {
		t.Fatal("unmatched command hit")
	}
	if rule, hit := testStore.DomainHit("sess-g", "www.gov.cn"); !hit || rule.ID != "gf-10" {
		t.Fatalf("subdomain of a denied domain: %+v hit=%v", rule, hit)
	}
	if rule, hit := testStore.DomainHit("sess-g", "gov.cn"); !hit || rule.ID != "gf-10" {
		t.Fatalf("bare denied domain: %+v hit=%v", rule, hit)
	}
	if rule, hit := testStore.DomainHit("sess-g", "10.9.9.9"); !hit || rule.ID != "gf-11" {
		t.Fatalf("CIDR-denied literal: %+v hit=%v", rule, hit)
	}
	if _, hit := testStore.DomainHit("sess-g", "notgov.cn"); hit {
		t.Fatal("suffix-only domain hit")
	}
}

// The switches are the operator's red-line switches: off means the list keeps
// its rows but judges nothing — the same honesty the project fence's draft
// mode has.
func TestSwitchesGateTheLists(t *testing.T) {
	disabled := `{"enabled_commands": false, "commands": [{"id": "gf-1", "pattern": "rm -rf /", "action": "deny"}], "enabled_domains": false, "domains": [{"id": "gf-10", "host": "gov.cn"}]}`
	if err := testStore.SetRules("sess-off", []byte(disabled)); err != nil {
		t.Fatal(err)
	}
	if _, hit := testStore.JudgeCommand("sess-off", "rm -rf /"); hit {
		t.Fatal("disabled command list hit")
	}
	if _, hit := testStore.DomainHit("sess-off", "gov.cn"); hit {
		t.Fatal("disabled domain list hit")
	}
}

// An invalid set is refused and leaves the previous one untouched: the control
// plane re-sends every turn, so one malformed payload must not open a hole.
func TestInvalidSetKeepsThePrevious(t *testing.T) {
	if err := testStore.SetRules("sess-k", []byte(validSet)); err != nil {
		t.Fatal(err)
	}
	broken := []string{
		`{"enabled_commands":true,"commands":[{"id":"x","pattern":"(","action":"deny"}]}`,
		`{"enabled_commands":true,"commands":[{"id":"x","pattern":"ok","action":"nuke"}]}`,
		`{"enabled_domains":true,"domains":[{"id":"x","host":"a..example"}]}`,
	}
	for _, raw := range broken {
		if err := testStore.SetRules("sess-k", []byte(raw)); err == nil {
			t.Fatalf("invalid set accepted: %s", raw)
		}
	}
	if _, hit := testStore.JudgeCommand("sess-k", "rm -rf /"); !hit {
		t.Fatal("invalid sets wiped the previous fence")
	}
}

// Unregistered sessions are never fenced: the proxy must not inherit one
// session's red lines into another's traffic.
func TestUnknownSessionIsUnfenced(t *testing.T) {
	if err := testStore.SetRules("sess-u", []byte(validSet)); err != nil {
		t.Fatal(err)
	}
	if _, hit := testStore.JudgeCommand("sess-other", "rm -rf /"); hit {
		t.Fatal("unregistered session inherited the command fence")
	}
	if _, hit := testStore.DomainHit("sess-other", "gov.cn"); hit {
		t.Fatal("unregistered session inherited the domain fence")
	}
}

// A child session inherits the parent's registered fence (fork patch 33), the
// same mechanism the project scope rules use: a subagent's fresh session id
// never sees a RunTurnRequest, so without the copy its commands and tunnels
// would fence nothing.
func TestInheritSessionRules(t *testing.T) {
	if err := testStore.SetRules("sess-parent", []byte(`{
		"enabled_commands": true,
		"commands": [{"id": "gf-1", "pattern": "shutdown\\s+-h\\b", "action": "deny"}],
		"enabled_domains": true,
		"domains": [{"id": "gf-10", "host": "gov.cn"}]
	}`)); err != nil {
		t.Fatal(err)
	}
	testStore.InheritSessionRules("sess-parent", "sess-child")
	if _, hit := testStore.JudgeCommand("sess-child", "shutdown -h now"); !hit {
		t.Fatal("child command judged nothing")
	}
	if _, hit := testStore.DomainHit("sess-child", "www.gov.cn"); !hit {
		t.Fatal("child domain judged nothing")
	}

	testStore.InheritSessionRules("sess-ghost", "sess-orphan")
	if _, hit := testStore.JudgeCommand("sess-orphan", "shutdown -h now"); hit {
		t.Fatal("unknown parent fenced the child")
	}
	if _, hit := testStore.DomainHit("sess-orphan", "www.gov.cn"); hit {
		t.Fatal("unknown parent fenced the child domain")
	}
}

// The default-allow list sits between the deny list and the project fence
// (fork patch 37): infrastructure the operator always permits is exempt from
// both, and a deny red line on the same name still wins.
func TestAllowDomainHit(t *testing.T) {
	if err := testStore.SetRules("sess-allow", []byte(`{
		"enabled_domains": true,
		"domains": [{"id": "gf-deny", "host": "gov.cn"}],
		"enabled_allow_domains": true,
		"allow_domains": [{"id": "gf-allow", "host": "dns.alidns.com"}]
	}`)); err != nil {
		t.Fatal(err)
	}
	if _, hit := testStore.AllowDomainHit("sess-allow", "dns.alidns.com"); !hit {
		t.Fatal("allow list did not match")
	}
	if _, hit := testStore.AllowDomainHit("sess-allow", "sub.dns.alidns.com"); !hit {
		t.Fatal("allow list did not cover the subdomain")
	}
	// An unlisted host matches neither list.
	if _, hit := testStore.AllowDomainHit("sess-allow", "target.example"); hit {
		t.Fatal("allow list matched an unlisted host")
	}
	// The deny list outranks the allow list when both name the host.
	if err := testStore.SetRules("sess-both", []byte(`{
		"enabled_domains": true,
		"domains": [{"id": "gf-deny", "host": "dns.alidns.com"}],
		"enabled_allow_domains": true,
		"allow_domains": [{"id": "gf-allow", "host": "dns.alidns.com"}]
	}`)); err != nil {
		t.Fatal(err)
	}
	if _, hit := testStore.DomainHit("sess-both", "dns.alidns.com"); !hit {
		t.Fatal("deny list lost to the allow list")
	}
	// A disabled allow switch judges nothing.
	if err := testStore.SetRules("sess-off", []byte(`{"enabled_allow_domains": false, "allow_domains": [{"id": "gf-a", "host": "dns.alidns.com"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, hit := testStore.AllowDomainHit("sess-off", "dns.alidns.com"); hit {
		t.Fatal("disabled allow list matched")
	}
}

// The allow list validates like the deny list, with row-level tolerance: a
// wide allow row — "*" or a /0 CIDR — is dropped with a warning instead of
// refusing the whole set, because a refused set leaves the session with no
// fence at all and its deny rows die with it. Rows the matcher would never
// honestly evaluate never reach the table.
func TestParseValidatesAllowDomains(t *testing.T) {
	wide := []string{
		`{"enabled_domains":true,"domains":[{"id":"red","host":"gov.cn"}],"enabled_allow_domains":true,"allow_domains":[{"id":"wide-*","host":"*"}]}`,
		`{"enabled_domains":true,"domains":[{"id":"red","host":"gov.cn"}],"enabled_allow_domains":true,"allow_domains":[{"id":"wide-v4","host":"0.0.0.0/0"}]}`,
		`{"enabled_domains":true,"domains":[{"id":"red","host":"gov.cn"}],"enabled_allow_domains":true,"allow_domains":[{"id":"wide-v6","host":"::/0"}]}`,
	}
	for _, raw := range wide {
		set, err := Parse([]byte(raw))
		if err != nil {
			t.Fatalf("wide allow row refused the whole set (%s): %v", raw, err)
		}
		if len(set.AllowDomains) != 0 {
			t.Fatalf("wide allow row kept: %+v", set.AllowDomains)
		}
		if len(set.Warnings) != 1 {
			t.Fatalf("wide allow row warnings = %v", set.Warnings)
		}
		if !strings.Contains(set.Warnings[0], "放行全部") {
			t.Fatalf("warning does not say why: %v", set.Warnings)
		}
	}
	// The set's own deny rows survive the dropped allow row.
	store := NewStore()
	if err := store.SetRules("sess-row", []byte(wide[0])); err != nil {
		t.Fatal(err)
	}
	if _, hit := store.DomainHit("sess-row", "www.gov.cn"); !hit {
		t.Fatal("deny rows died with the dropped allow row")
	}
	if warnings := store.WarningsOf("sess-row"); len(warnings) != 1 {
		t.Fatalf("WarningsOf = %v", warnings)
	}
	if _, err := Parse([]byte(`{"enabled_allow_domains":true,"allow_domains":[{"id":"ok","host":"10.0.0.0/8"},{"id":"ok2","host":"example.com"}]}`)); err != nil {
		t.Fatalf("legitimate allow rows refused: %v", err)
	}
	set, err := Parse([]byte(`{"enabled_allow_domains":true,"allow_domains":[{"id":"ok","host":"10.0.0.0/8"},{"id":"ok2","host":"example.com"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Warnings) != 0 {
		t.Fatalf("legitimate allow rows produced warnings: %v", set.Warnings)
	}
}

// The fence table holds only live sessions (fork fix, P1-0): a NEW session
// beyond the capacity is refused with ErrCapacity instead of silently evicting
// the oldest entry, and closing a session frees its slot.
// drainSessionStore swaps in a fresh store so a capacity test starts from a
// known state (4zdesign/19 E3-4: no package-level table to empty).
func drainSessionStore(t *testing.T) {
	testStore = NewStore()
	// The cleanup restores a fresh store for the tests that follow.
	t.Cleanup(func() { testStore = NewStore() })
}

func TestCapacityRefusesNewSessionInsteadOfEvicting(t *testing.T) {
	drainSessionStore(t)
	raw := []byte(`{"enabled_commands": true, "commands": [{"id": "gf-cap", "pattern": "shutdown\\s+-h\\b", "action": "deny"}]}`)
	first := "gf-sess-000"
	for i := 0; i < maxSessions; i++ {
		if err := testStore.SetRules(fmt.Sprintf("gf-sess-%03d", i), raw); err != nil {
			t.Fatalf("registration %d failed: %v", i, err)
		}
	}
	// The first session still fences: nothing was evicted behind its back.
	if _, hit := testStore.JudgeCommand(first, "shutdown -h now"); !hit {
		t.Fatal("oldest session was evicted or unfenced")
	}
	if err := testStore.SetRules("gf-sess-overflow", raw); !errors.Is(err, ErrCapacity) {
		t.Fatalf("overflow error = %v, want ErrCapacity", err)
	}
	if err := testStore.SetRules(first, raw); err != nil {
		t.Fatalf("existing session refused on re-registration: %v", err)
	}

	testStore.DropSession(first)
	if _, hit := testStore.JudgeCommand(first, "shutdown -h now"); hit {
		t.Fatal("dropped session still fences")
	}
	if err := testStore.SetRules("gf-sess-overflow", raw); err != nil {
		t.Fatalf("registration after a drop failed: %v", err)
	}
	if _, hit := testStore.JudgeCommand("gf-sess-overflow", "shutdown -h now"); !hit {
		t.Fatal("overflow session after a drop fenced nothing")
	}
	for i := 0; i < maxSessions; i++ {
		testStore.DropSession(fmt.Sprintf("gf-sess-%03d", i))
	}
	testStore.DropSession("gf-sess-overflow")
}

// Inheritance beyond the table's capacity is an error, not a silent skip: the
// subagent tool fails the child's creation, so a delegated direction never
// starts unfenced.
func TestInheritSessionRulesRefusesAtCapacity(t *testing.T) {
	drainSessionStore(t)
	raw := []byte(`{"enabled_commands": true, "commands": [{"id": "gf-ih", "pattern": "shutdown\\s+-h\\b", "action": "deny"}]}`)
	if err := testStore.SetRules("gf-inherit-parent", raw); err != nil {
		t.Fatal(err)
	}
	// The parent occupies one slot; exactly maxSessions-1 fillers fill the
	// table, so the child's inherit is the refused (maxSessions+1)th entry.
	for i := 0; i < maxSessions-1; i++ {
		id := fmt.Sprintf("gf-inherit-%03d", i)
		if err := testStore.SetRules(id, raw); err != nil {
			t.Fatalf("registration %d failed: %v", i, err)
		}
	}
	if err := testStore.InheritSessionRules("gf-inherit-parent", "gf-inherit-child"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("inherit error = %v, want ErrCapacity", err)
	}
	if _, hit := testStore.JudgeCommand("gf-inherit-child", "shutdown -h now"); hit {
		t.Fatal("an unregistered child fenced anything")
	}
	for i := 0; i < maxSessions-1; i++ {
		testStore.DropSession(fmt.Sprintf("gf-inherit-%03d", i))
	}
	testStore.DropSession("gf-inherit-parent")
}

// The built-in list switches default to the factory state: an absent
// builtin_enabled key is on, not off — the payload only ever carries the
// operator's deviation. A disabled row id that names nothing is inert, not
// an error (the control plane drops stale ids on save; the node never
// turns a key into a hole).
func TestParseBuiltinSwitches(t *testing.T) {
	set, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !set.BuiltinEnabled || len(set.BuiltinDisabled) != 0 {
		t.Fatalf("absent keys = %v / %v, want on / none", set.BuiltinEnabled, set.BuiltinDisabled)
	}

	set, err = Parse([]byte(`{"builtin_enabled": false, "builtin_disabled": ["b-disk-dd", "row-the-node-never-had"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if set.BuiltinEnabled {
		t.Fatal("builtin_enabled: false parsed as on")
	}
	if len(set.disabledRows) != 2 || !set.disabledRows["b-disk-dd"] || !set.disabledRows["row-the-node-never-had"] {
		t.Fatalf("disabled rows = %v, want both ids recorded", set.disabledRows)
	}

	set, err = Parse([]byte(`{"builtin_enabled": true, "builtin_disabled": ["b-disk-dd"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !set.BuiltinEnabled || !set.disabledRows["b-disk-dd"] {
		t.Fatalf("explicit on + one disabled row = %v / %v", set.BuiltinEnabled, set.disabledRows)
	}
}

// The switches travel with the session store like the rest of the fence, and
// a session that never received a payload gets the factory defaults.
func TestStoreBuiltinSwitches(t *testing.T) {
	enabled, disabled := testStore.BuiltinSwitches("sess-never-registered")
	if !enabled || disabled != nil {
		t.Fatalf("unregistered session = %v / %v, want on / nil", enabled, disabled)
	}
	if err := testStore.SetRules("sess-sw", []byte(`{"builtin_enabled": false, "builtin_disabled": ["b-disk-dd"]}`)); err != nil {
		t.Fatal(err)
	}
	enabled, disabled = testStore.BuiltinSwitches("sess-sw")
	if enabled || !disabled["b-disk-dd"] {
		t.Fatalf("registered session = %v / %v, want off / b-disk-dd", enabled, disabled)
	}
	testStore.DropSession("sess-sw")
	enabled, _ = testStore.BuiltinSwitches("sess-sw")
	if !enabled {
		t.Fatal("a dropped session kept its switches")
	}
}

// Set 级判定入口（4zrcin engine-3）：外壳在登记候选资产前按项目的实例红线
// 复核，手里只有 WireSet 转出来的 Set，没有会话。判定必须不依赖 Store。
// 边界：缺席的 Set（nil）与空 Set 都不打中——三条 enabled 开关的零值是关，
// 「缺席的开关读作开」只属于 builtin_enabled（Parse 的工厂默认）。
func TestSetLevelJudge(t *testing.T) {
	set, err := Parse([]byte(validSet))
	if err != nil {
		t.Fatal(err)
	}
	if rule, hit := set.JudgeCommand("rm -rf / --no-preserve-root"); !hit || rule.ID != "gf-1" || rule.Action != ActionDeny {
		t.Fatalf("set command deny = %+v hit=%v", rule, hit)
	}
	if rule, hit := set.JudgeCommand("curl https://example.test"); !hit || rule.Action != ActionReview {
		t.Fatalf("set command review = %+v hit=%v", rule, hit)
	}
	if _, hit := set.JudgeCommand("gogo -i 10.0.0.1"); hit {
		t.Fatal("set judge hit an unmatched command")
	}
	if rule, hit := set.DomainHit("www.gov.cn"); !hit || rule.ID != "gf-10" {
		t.Fatalf("set domain deny = %+v hit=%v", rule, hit)
	}
	if _, hit := set.DomainHit("notgov.cn"); hit {
		t.Fatal("set domain hit outside the deny list")
	}
	allowSet, err := Parse([]byte(`{"enabled_allow_domains": true, "allow_domains": [{"id": "ga-1", "host": "dns.alidns.com"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if rule, hit := allowSet.AllowDomainHit("sub.dns.alidns.com"); !hit || rule.ID != "ga-1" {
		t.Fatalf("set allow-domain = %+v hit=%v", rule, hit)
	}
	if _, hit := allowSet.AllowDomainHit("example.test"); hit {
		t.Fatal("set allow hit a name not on the list")
	}
	// 空 Set 与缺席 Set：三入口都不打中，行为一致。
	empty := new(Set)
	if _, hit := empty.JudgeCommand("rm -rf /"); hit {
		t.Fatal("empty set judged a command")
	}
	if _, hit := empty.DomainHit("gov.cn"); hit {
		t.Fatal("empty set judged a domain")
	}
	if _, hit := empty.AllowDomainHit("dns.alidns.com"); hit {
		t.Fatal("empty set judged an allow domain")
	}
	var absent *Set
	if _, hit := absent.JudgeCommand("rm -rf /"); hit {
		t.Fatal("nil set judged a command")
	}
	if _, hit := absent.DomainHit("gov.cn"); hit {
		t.Fatal("nil set judged a domain")
	}
	if _, hit := absent.AllowDomainHit("dns.alidns.com"); hit {
		t.Fatal("nil set judged an allow domain")
	}
	// 禁用的列表不打中：与 Store 的开关语义一致。
	disabled, err := Parse([]byte(validSet))
	if err != nil {
		t.Fatal(err)
	}
	disabled.EnabledCommands, disabled.EnabledDomains = false, false
	if _, hit := disabled.JudgeCommand("rm -rf /"); hit {
		t.Fatal("disabled command list judged")
	}
	if _, hit := disabled.DomainHit("gov.cn"); hit {
		t.Fatal("disabled domain list judged")
	}
}

// Store 的三个同名方法改为委托后行为不变：未注册会话与空 Set 结果一致。
func TestStoreDelegatesToSet(t *testing.T) {
	store := NewStore()
	if err := store.SetRules("sess-d", []byte(validSet)); err != nil {
		t.Fatal(err)
	}
	if rule, hit := store.JudgeCommand("sess-d", "rm -rf /"); !hit || rule.ID != "gf-1" {
		t.Fatalf("store delegate = %+v hit=%v", rule, hit)
	}
	// 未注册会话（nil Set）不打中；空 Set 也不打中——两者没有差别。
	if _, hit := store.JudgeCommand("sess-missing", "rm -rf /"); hit {
		t.Fatal("unknown session judged")
	}
	if _, hit := new(Set).JudgeCommand("rm -rf /"); hit {
		t.Fatal("empty set judged via store shape")
	}
}
