// Package globalfence is the node-side state for the control plane's
// instance-wide red lines (4zrcin spec #1 工单3): command patterns that may
// never execute and domains that may never be reached, on every project and
// every node the instance drives. The set rides every turn as the
// 4zrcin.GlobalFence fork extension and registers per session, exactly like
// the project scope rules it sits above — a restarted host picks the newest
// payload up on the next turn instead of a stale push-once copy.
//
// The lists are deny-lists over the allowlist fence: a global hit wins before
// the project fence is consulted, so a project that allowlists gov.cn still
// cannot reach it. An absent or disabled list fences nothing.
package globalfence

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"sync"

	"github.com/chainreactors/cyber/exts/4zfence/scoperules"
)

// Actions for a command rule: deny refuses outright, review holds the call
// on the ordinary approval lifecycle.
const (
	ActionDeny   = "deny"
	ActionReview = "review"
)

var validAction = map[string]bool{ActionDeny: true, ActionReview: true}

// CommandRule is one never-execute (or always-ask) pattern. The compiled form
// lives beside it after Parse; the JSON shape is the control plane's wire
// contract.
type CommandRule struct {
	ID      string `json:"id"`
	Pattern string `json:"pattern"`
	Desc    string `json:"desc,omitempty"`
	Action  string `json:"action"`

	re *regexp.Regexp
}

// DomainRule is one never-reach identity: a bare domain (the domain and its
// whole subdomain tree), or a CIDR block matched against the target's
// resolved address — the same shapes and matching semantics as the project
// fence's host column, so the two lists cannot disagree about what a row
// means.
type DomainRule struct {
	ID   string `json:"id"`
	Host string `json:"host"`
}

// Set is one parsed instance fence. The switches are honest states, not
// convenience flags: a disabled list keeps its rows but judges nothing, and
// flipping it back on needs no retype.
type Set struct {
	EnabledCommands bool          `json:"enabled_commands"`
	Commands        []CommandRule `json:"commands,omitempty"`
	EnabledDomains  bool          `json:"enabled_domains"`
	Domains         []DomainRule  `json:"domains,omitempty"`
	// EnabledAllowDomains gates the default-allow list (fork patch 37):
	// infrastructure names — DNS/DoH endpoints, passive intel sources — the
	// executor may always reach, on every project the instance drives. The
	// deny list still wins: a red line refuses even when the name is on this
	// list, because the fence's promise is about the target range, not about
	// the operator's own infrastructure.
	EnabledAllowDomains bool         `json:"enabled_allow_domains"`
	AllowDomains        []DomainRule `json:"allow_domains,omitempty"`
	// BuiltinEnabled gates the engine's built-in non-executable list for this
	// session, and BuiltinDisabled names the rows the operator switched off.
	// The payload only ever carries the operator's deviation from the factory
	// state (everything on), so an absent builtin_enabled key parses as on.
	BuiltinEnabled  bool     `json:"builtin_enabled"`
	BuiltinDisabled []string `json:"builtin_disabled,omitempty"`

	// disabledRows is the lookup form of BuiltinDisabled, built at Parse; the
	// parsed Set is read-only afterwards, so sharing it (inheritance) shares
	// the map safely.
	disabledRows map[string]bool
	// Warnings names the rows Parse dropped (row-level tolerance): the
	// caller logs them.
	Warnings []string `json:"-"`
}

// Parse decodes and validates one instance fence. Every pattern must compile
// (a pattern that fails at match time would silently stop fencing) and every
// action must be deny or review.
func Parse(raw []byte) (*Set, error) {
	set := new(Set)
	if err := json.Unmarshal(raw, set); err != nil {
		return nil, fmt.Errorf("global fence: %w", err)
	}
	// The built-in list switches default to the factory state: the payload
	// only ever carries the operator's deviation, so an absent
	// builtin_enabled key is on, not off.
	switches := struct {
		Enabled *bool `json:"builtin_enabled"`
	}{}
	if err := json.Unmarshal(raw, &switches); err != nil {
		return nil, fmt.Errorf("global fence: %w", err)
	}
	set.BuiltinEnabled = switches.Enabled == nil || *switches.Enabled
	set.disabledRows = make(map[string]bool, len(set.BuiltinDisabled))
	for _, id := range set.BuiltinDisabled {
		set.disabledRows[id] = true
	}
	for i := range set.Commands {
		rule := &set.Commands[i]
		re, cerr := regexp.Compile(rule.Pattern)
		if cerr != nil {
			return nil, &InvalidSetError{ID: rule.ID, Reason: "pattern 无法编译：" + cerr.Error()}
		}
		if !validAction[rule.Action] {
			return nil, &InvalidSetError{ID: rule.ID, Reason: "action 只能是 deny 或 review"}
		}
		rule.re = re
	}
	for _, d := range set.Domains {
		if !hostShapeOK(d.Host) {
			return nil, &InvalidSetError{ID: d.ID, Reason: "host 只能是域名（含裸域与子域树）或 CIDR 网段"}
		}
	}
	// The allow list validates like the deny list, minus the two shapes that
	// would unfence everything: "*" and a zero-length CIDR cover every host,
	// which turns the default-allow list into a no-op fence. A bad row is
	// dropped with a warning instead of refusing the whole set — the set's
	// deny rows must keep working, exactly like the scope rules' row-level
	// tolerance.
	kept := set.AllowDomains[:0]
	for _, a := range set.AllowDomains {
		if !allowHostShapeOK(a.Host) {
			set.Warnings = append(set.Warnings,
				fmt.Sprintf("放行行 %q 丢弃：host 是 %q，放行全部等于关闭项目围栏", a.ID, a.Host))
			continue
		}
		kept = append(kept, a)
	}
	set.AllowDomains = kept
	return set, nil
}

// allowHostShapeOK is hostShapeOK for the default-allow list: the same host
// shapes, but "*" and a zero-prefix CIDR are refused — an allow row naming
// every host unfences the whole instance, not infrastructure.
func allowHostShapeOK(host string) bool {
	if host == "*" {
		return false
	}
	if strings.Contains(host, "/") {
		prefix, err := netip.ParsePrefix(strings.ToLower(strings.TrimSpace(host)))
		if err != nil || prefix.Bits() == 0 {
			return false
		}
		return true
	}
	return hostShapeOK(host)
}

// hostShapeOK accepts the same host shapes the control plane stores for the
// project fence: "*", a bare hostname (the row covers its subdomain tree), or
// a CIDR prefix. The control plane is the schema authority; this only refuses
// rows the matcher would never honestly evaluate.
func hostShapeOK(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || len(host) > 253 {
		return false
	}
	if host == "*" {
		return true
	}
	if strings.Contains(host, "/") {
		_, err := netip.ParsePrefix(host)
		return err == nil
	}
	body := strings.TrimPrefix(strings.TrimPrefix(host, "*."), ".")
	if body == "" || strings.Contains(body, "*") {
		return false
	}
	for _, label := range strings.Split(body, ".") {
		if label == "" {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return false
			}
		}
	}
	return true
}

// InvalidSetError names the row that failed, so a mis-typed red line is one
// log line away from a fix instead of a silent hole.
type InvalidSetError struct {
	ID     string
	Reason string
}

func (e *InvalidSetError) Error() string { return "global fence 规则 " + e.ID + "：" + e.Reason }

// ---------------------------------------------------------------------------
// session store: the agent registers one set per session on every turn.
// ---------------------------------------------------------------------------

// Store owns the per-session fence table and the rotation park (4zdesign/19
// E3-4): no package-level session state. The fence extension creates one
// store, Provides it, installs it for the judge seam's package functions,
// and uninstalls it on Close.
type Store struct {
	storeMu   sync.RWMutex
	storeSets map[string]*Set
	storeRing []string

	parkMu    sync.Mutex
	parkSets  map[string]*Set
	parkOrder []string
}

// NewStore builds an empty store.
func NewStore() *Store {
	return &Store{storeSets: map[string]*Set{}, parkSets: map[string]*Set{}}
}

// Clear forgets every session set and parked set: Close clears, so no
// state outlives the extension that owned the store.
func (s *Store) Clear() {
	s.storeMu.Lock()
	s.storeSets = map[string]*Set{}
	s.storeRing = nil
	s.storeMu.Unlock()
	s.parkMu.Lock()
	s.parkSets = map[string]*Set{}
	s.parkOrder = nil
	s.parkMu.Unlock()
}

// ErrCapacity reports that the per-session fence table is full. The caller
// must refuse this session's turn instead of letting it run: evicting the
// oldest entry would silently unfence a live session, and skipping the
// registration would unfence this one.
var ErrCapacity = fmt.Errorf("global fence session table is full (%d live sessions); refuse the turn", maxSessions)

const maxSessions = 64

// SetRules replaces one session's instance fence. An invalid set is an error
// and leaves the previous set in force; a session that stops sending the
// extension keeps its last set (the control plane re-sends the disabled state
// every turn, which is how a fence gets turned off). A NEW session beyond the
// table's capacity is ErrCapacity, not an eviction: the oldest live session's
// fence must never be dropped behind its back.
func (s *Store) SetRules(sessionID string, raw []byte) error {
	set, err := Parse(raw)
	if err != nil {
		return err
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if _, exists := s.storeSets[sessionID]; !exists {
		if len(s.storeRing) >= maxSessions {
			return ErrCapacity
		}
		s.storeRing = append(s.storeRing, sessionID)
	}
	s.storeSets[sessionID] = set
	return nil
}

// WarningsOf returns the row-level warnings the session's last Parse
// produced (rows dropped, rest judged). Unknown ids have none.
func (s *Store) WarningsOf(sessionID string) []string {
	s.storeMu.RLock()
	defer s.storeMu.RUnlock()
	set := s.storeSets[sessionID]
	if set == nil {
		return nil
	}
	return set.Warnings
}

// DropSession forgets one session's instance fence. Called when the session
// closes, so the table holds only live sessions. Unknown ids are a no-op.
func (s *Store) DropSession(sessionID string) {
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if _, exists := s.storeSets[sessionID]; !exists {
		return
	}
	delete(s.storeSets, sessionID)
	for i, id := range s.storeRing {
		if id == sessionID {
			s.storeRing = append(s.storeRing[:i], s.storeRing[i+1:]...)
			break
		}
	}
}

// The rotation park holds the fences of sessions closed by a rotation
// (/clear, /compact, resume) for one continuation hop. The agent rotates by
// closing the old session before opening its continuation, so the child's
// SessionStart finds the parent already gone from the live table (4zdesign/19
// appendix E2-2): without the park, inheritance silently misses and the
// child runs a turn unfenced. The park is bounded; its oldest entry is
// forgotten when a session closes by rotation and never opens a child.
// ParkSession moves one session's fence out of the live table into the
// rotation park. Unknown ids are a no-op.
func (s *Store) ParkSession(sessionID string) {
	s.storeMu.Lock()
	set, exists := s.storeSets[sessionID]
	if exists {
		delete(s.storeSets, sessionID)
		for i, id := range s.storeRing {
			if id == sessionID {
				s.storeRing = append(s.storeRing[:i], s.storeRing[i+1:]...)
				break
			}
		}
	}
	s.storeMu.Unlock()
	if !exists {
		return
	}
	s.parkMu.Lock()
	defer s.parkMu.Unlock()
	if _, exists := s.parkSets[sessionID]; !exists {
		s.parkOrder = append(s.parkOrder, sessionID)
	}
	s.parkSets[sessionID] = set
	if len(s.parkOrder) > maxSessions {
		oldest := s.parkOrder[0]
		s.parkOrder = s.parkOrder[1:]
		delete(s.parkSets, oldest)
	}
}

// TakeParkedSession removes and returns one parked fence. ok is false when
// the id has no parked fence.
func (s *Store) TakeParkedSession(sessionID string) (set *Set, ok bool) {
	s.parkMu.Lock()
	defer s.parkMu.Unlock()
	set, ok = s.parkSets[sessionID]
	if ok {
		delete(s.parkSets, sessionID)
		for i, id := range s.parkOrder {
			if id == sessionID {
				s.parkOrder = append(s.parkOrder[:i], s.parkOrder[i+1:]...)
				break
			}
		}
	}
	return set, ok
}

// BuiltinSwitches returns the built-in list switches the session carries:
// whether the list is on and which row ids are off. A session that never
// received a payload gets the factory defaults — everything on, nothing
// disabled.
func (s *Store) BuiltinSwitches(sessionID string) (enabled bool, disabled map[string]bool) {
	s.storeMu.RLock()
	set := s.storeSets[sessionID]
	s.storeMu.RUnlock()
	if set == nil {
		return true, nil
	}
	return set.BuiltinEnabled, set.disabledRows
}

// JudgeCommand matches one command's text against this set's enabled pattern
// list. It is the session-free entry (4zrcin engine-3): the shell re-checks a
// candidate asset against the project's instance red line holding only the
// WireSet, no session. hit is false when nothing matches — including when the
// list is disabled, the set is empty, or the set is nil (an unknown session
// and an empty set therefore read identically).
func (set *Set) JudgeCommand(text string) (CommandRule, bool) {
	if set == nil || !set.EnabledCommands || text == "" {
		return CommandRule{}, false
	}
	for _, rule := range set.Commands {
		if rule.re != nil && rule.re.MatchString(text) {
			return rule, true
		}
	}
	return CommandRule{}, false
}

// DomainHit reports the first deny-list entry the host (or its resolved
// address) falls under. Matching delegates to the project fence's host
// matcher, so a domain row and a scope-rule host column always mean the same
// thing.
func (set *Set) DomainHit(host string) (DomainRule, bool) {
	if set == nil || !set.EnabledDomains || host == "" {
		return DomainRule{}, false
	}
	for _, rule := range set.Domains {
		if scoperules.HostMatches(rule.Host, host) {
			return rule, true
		}
	}
	return DomainRule{}, false
}

// AllowDomainHit reports whether the host names an entry on the instance's
// default-allow list (fork patch 37): infrastructure the executor may always
// reach. Checked after the deny list — a red line wins — and before the
// project fence, so one instance-level decision covers every project.
func (set *Set) AllowDomainHit(host string) (DomainRule, bool) {
	if set == nil || !set.EnabledAllowDomains || host == "" {
		return DomainRule{}, false
	}
	for _, rule := range set.AllowDomains {
		if scoperules.HostMatches(rule.Host, host) {
			return rule, true
		}
	}
	return DomainRule{}, false
}

// JudgeCommand matches one command's text against the session's enabled
// pattern list. hit is false when nothing matches — including when the list
// is disabled or the session never registered one.
func (s *Store) JudgeCommand(sessionID, text string) (CommandRule, bool) {
	s.storeMu.RLock()
	set := s.storeSets[sessionID]
	s.storeMu.RUnlock()
	return set.JudgeCommand(text)
}

// DomainHit reports the first deny-list entry the host falls under.
func (s *Store) DomainHit(sessionID, host string) (DomainRule, bool) {
	s.storeMu.RLock()
	set := s.storeSets[sessionID]
	s.storeMu.RUnlock()
	return set.DomainHit(host)
}

// AllowDomainHit reports whether the host names an entry on the instance's
// default-allow list.
func (s *Store) AllowDomainHit(sessionID, host string) (DomainRule, bool) {
	s.storeMu.RLock()
	set := s.storeSets[sessionID]
	s.storeMu.RUnlock()
	return set.AllowDomainHit(host)
}

// InheritSessionRules copies the parent session's fence to the child slot
// (fork patch 33), the same mechanism as scoperules.InheritSessionRules: a
// subagent's fresh session id never sees a RunTurnRequest, so without the
// copy its commands and tunnels would fence nothing. The parsed Set is
// read-only after Parse, so sharing the pointer is safe. A child beyond the
// table's capacity is ErrCapacity: silently skipping would open the child
// session unfenced, so the caller must fail the child's creation instead.
func (s *Store) InheritSessionRules(parentID, childID string) error {
	if parentID == "" || childID == "" || parentID == childID {
		return nil
	}
	s.storeMu.RLock()
	set := s.storeSets[parentID]
	s.storeMu.RUnlock()
	if set == nil {
		// The parent may have closed a rotation hop ahead of this open
		// (4zdesign/19 appendix E2-2); its fence is in the rotation park.
		parked, ok := s.TakeParkedSession(parentID)
		if !ok {
			return nil
		}
		set = parked
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if _, exists := s.storeSets[childID]; !exists {
		if len(s.storeRing) >= maxSessions {
			return ErrCapacity
		}
		s.storeRing = append(s.storeRing, childID)
	}
	s.storeSets[childID] = set
	return nil
}
