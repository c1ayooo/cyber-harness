// The project command fence (4zdesign/20): a command section inside the same
// manifest document as the traffic table. Where the traffic table judges one
// attributed request, this judges one command-like tool call on two axes at
// once — the TARGETS the command touches (extracted lexically from the
// command text) and the CONTENT the command is (a regex over the raw text).
// One row is an object {id, action, target, content, desc}; both cells must
// match for the row to win; first hit wins; a miss falls to the section
// default (the control plane stores review, the refuse-and-queue fallback the
// traffic fence fixed too).
//
// The extraction is deliberately lexical and therefore blind by construction:
// targets inside files, variables or scripts are invisible. The refusal text
// says so — the fence refuses what it can see and never claims coverage it
// does not have; the content axis, the instance red lines and the policy
// judge remain the backstops for what it cannot.

package scoperules

import (
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
)

// CommandRule is one project command-fence row. Target is the fence's host
// vocabulary (*, bare domain, CIDR) — the same shapes and canonical form the
// traffic table's host column uses, matched with the same hostMatches. An
// uncompiled Content is a Go regexp over the raw command text; "*" is the
// match-everything literal.
type CommandRule struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Target  string `json:"target"`
	Content string `json:"content"`
	Desc    string `json:"desc,omitempty"`

	re *regexp.Regexp // compiled at Parse; nil for "*"
}

// CommandSection is the command fence half of one manifest rule set.
type CommandSection struct {
	Enabled       bool          `json:"enabled"`
	DefaultAction string        `json:"default_action"`
	Rules         []CommandRule `json:"rules,omitempty"`
}

// validCommandTarget reports whether one target cell names something the host
// matcher can judge: "*", an IP/CIDR, or a bare domain (the traffic table's
// host shapes; the control plane normalizes the same vocabulary).
func validCommandTarget(raw string) bool {
	if raw == "*" {
		return true
	}
	// No spaces, userinfo or path separators; the CIDR slash is handled below.
	if raw == "" || strings.ContainsAny(raw, " \t\r\n@") {
		return false
	}
	if isCIDRShape(raw) {
		_, err := netip.ParsePrefix(raw)
		return err == nil
	}
	if strings.Contains(raw, "/") {
		return false
	}
	if _, err := netip.ParseAddr(strings.Trim(raw, "[]")); err == nil {
		return true
	}
	// Bare domain: labels of letters/digits/hyphen with aalphabetic TLD.
	for _, label := range strings.Split(strings.TrimSuffix(raw, "."), ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r >= 'A' && r <= 'Z') {
				return false
			}
		}
	}
	return true
}

func isCIDRShape(raw string) bool {
	return strings.Count(raw, "/") == 1 && !strings.HasPrefix(raw, "/")
}

// parseCommandSection validates the command half of one manifest document.
// Validation is unconditional — a disabled section with an uncompilable regex
// must not wait for the operator to flip the switch to fail.
func parseCommandSection(section *CommandSection) error {
	if section.Enabled == false && len(section.Rules) == 0 && section.DefaultAction == "" {
		return nil // absent section
	}
	if !validAction[section.DefaultAction] {
		return fmt.Errorf("scope rules: command default_action %q is not record/review/block", section.DefaultAction)
	}
	if len(section.Rules) > maxRules {
		return fmt.Errorf("scope rules: command section has more than %d rows", maxRules)
	}
	for i := range section.Rules {
		rule := &section.Rules[i]
		rule.Target = strings.ToLower(strings.TrimSpace(rule.Target))
		if !validAction[rule.Action] {
			return fmt.Errorf("scope rules: command rule %q action %q is not record/review/block", rule.ID, rule.Action)
		}
		if !validCommandTarget(rule.Target) {
			return fmt.Errorf("scope rules: command rule %q target %q is not *, a domain, an IP or a CIDR", rule.ID, rule.Target)
		}
		content := strings.TrimSpace(rule.Content)
		if content == "" {
			return fmt.Errorf("scope rules: command rule %q has no content cell", rule.ID)
		}
		if content == "*" {
			rule.re = nil
		} else {
			re, err := regexp.Compile(content)
			if err != nil {
				return fmt.Errorf("scope rules: command rule %q content does not compile: %v", rule.ID, err)
			}
			rule.re = re
		}
		rule.Content = content
	}
	return nil
}

// The target extractor. Order matters: URLs are consumed first so their host
// is taken once; version comparisons (`==`, `>=`, …) and file-suffix shapes
// are excluded so package versions and local scripts do not become targets.
var (
	urlRe      = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s'"<>]+`)
	ipv4Re     = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	cidrRe     = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}/\d{1,2}`)
	hostPortRe = regexp.MustCompile(`\b((?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}):\d{2,5}\b`)
	domainRe   = regexp.MustCompile(`\b((?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+(?:com|net|org|cn|io|dev|test|local|edu|gov|mil|int|info|biz|ru|uk|de|jp|kr|fr|hk|tw|sg|au|ca|br|in|nl|se|no|fi|ch|it|es|us))\b`)
	userAtRe   = regexp.MustCompile(`[a-zA-Z0-9._-]+@((?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}|(?:\d{1,3}\.){3}\d{1,3})`)
	// Tokens whose last label is a document/script suffix are files, not
	// hosts. The list is the suffixes this codebase's own commands produce;
	// a real host spelled exactly like one goes through URL extraction.
	fileSuffixes = map[string]bool{
		"sh": true, "py": true, "go": true, "js": true, "ts": true, "json": true,
		"yaml": true, "yml": true, "txt": true, "md": true, "conf": true,
		"log": true, "csv": true, "xml": true, "html": true, "css": true,
		"sql": true, "tar": true, "gz": true, "zip": true, "png": true,
		"jpg": true, "jpeg": true, "pdf": true, "bin": true, "pcap": true,
		"bak": true, "so": true, "rpm": true, "deb": true, "exe": true,
	}
	// Comparison operators that turn the next number into a version, not a
	// target ("opencv-python==4.10.0.84").
	versionAfter = func(s string, idx int) bool {
		return idx > 0 && strings.ContainsRune("=<~>", rune(s[idx-1]))
	}
)

// CommandTargets extracts the addresses one command text touches, deduplicated
// and loopback-free. It is the fence's whole object vision: everything not
// returned here is invisible to the object axis, and the judge says so in its
// refusal text.
func CommandTargets(raw string) []string {
	seen := map[string]bool{}
	// normalize lowercases, strips the authority trappings and applies the
	// exemptions; ok is false for a host the fence must not name (loopback,
	// local suffix, a file-shaped token). The candidates carry the normalized
	// value: the refusal quotes targets the way the matcher sees them.
	normalize := func(host string) (string, bool) {
		host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[].,\"'"))
		if host == "" || seen[host] {
			return "", false
		}
		if host == "localhost" {
			return "", false
		}
		if addr, err := netip.ParseAddr(host); err == nil && addr.IsLoopback() {
			return "", false
		}
		if strings.HasSuffix(host, ".local") {
			return "", false
		}
		return host, true
	}

	// Candidates are collected with their byte offset so the output keeps the
	// command's own reading order — the refusal lists targets the way the
	// executor wrote them, not the extractor's pass order.
	type candidate struct {
		at   int
		host string
	}
	var found []candidate
	push := func(at int, host string) {
		if normalized, ok := normalize(host); ok {
			seen[normalized] = true
			found = append(found, candidate{at, normalized})
		}
	}

	rest := urlRe.ReplaceAllStringFunc(raw, func(m string) string {
		host := m
		if i := strings.Index(host, "://"); i >= 0 {
			host = host[i+3:]
		}
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
		if i := strings.IndexAny(host, "/?#"); i >= 0 {
			host = host[:i]
		}
		// A host may carry a port; the splitter below handles v4 and [v6].
		if i := strings.LastIndex(host, ":"); i >= 0 && !strings.Contains(host[i:], "]") {
			host = host[:i]
		}
		push(strings.Index(raw, host), host)
		return strings.Repeat(" ", len(m)) // keep offsets stable for later passes
	})

	for _, loc := range cidrRe.FindAllStringIndex(rest, -1) {
		push(loc[0], rest[loc[0]:loc[1]])
		for i := loc[0]; i < loc[1]; i++ {
			rest = rest[:i] + " " + rest[i+1:] // the network address is spent
		}
	}
	for _, loc := range userAtRe.FindAllStringSubmatchIndex(rest, -1) {
		push(loc[2], rest[loc[2]:loc[3]])
	}
	for _, loc := range hostPortRe.FindAllStringSubmatchIndex(rest, -1) {
		push(loc[2], rest[loc[2]:loc[3]])
	}
	for _, loc := range domainRe.FindAllStringSubmatchIndex(rest, -1) {
		tok := rest[loc[2]:loc[3]]
		if !fileSuffixes[strings.ToLower(tok[strings.LastIndex(tok, ".")+1:])] {
			push(loc[2], tok)
		}
	}
	for _, loc := range ipv4Re.FindAllStringIndex(rest, -1) {
		if versionAfter(rest, loc[0]) {
			continue // a version comparison, not a target
		}
		m := rest[loc[0]:loc[1]]
		if addr, err := netip.ParseAddr(m); err == nil && !addr.IsLoopback() {
			push(loc[0], m)
		}
	}

	sort.SliceStable(found, func(i, j int) bool { return found[i].at < found[j].at })
	out := make([]string, 0, len(found))
	for _, c := range found {
		out = append(out, c.host)
	}
	return out
}

// commandTargetMatches reports whether one extracted target falls inside a
// row's target cell — the traffic table's host grammar, reused verbatim so a
// CIDR row means the same range to both tables. A CIDR argument (an nmap
// range) matches when the row contains the argument's network address.
func commandTargetMatches(pattern, target string) bool {
	if strings.Contains(target, "/") {
		prefix, err := netip.ParsePrefix(target)
		if err != nil {
			return hostMatches(pattern, target)
		}
		return hostMatches(pattern, prefix.Masked().Addr().String())
	}
	return hostMatches(pattern, target)
}

// JudgeCommand judges one command text. judged is false for a disabled section
// (or a nil set): the caller must not invent a verdict. A row wins when its
// content cell matches the raw text AND every extracted target falls inside
// its target cell; a command with no visible targets passes the object axis
// vacuously (the fence refuses objects it can see, not work it cannot read).
func (s *Set) JudgeCommand(raw string) (Verdict, bool) {
	if s == nil || !s.Command.Enabled {
		return Verdict{}, false
	}
	targets := CommandTargets(raw)
	for i := range s.Command.Rules {
		rule := &s.Command.Rules[i]
		if rule.re != nil && !rule.re.MatchString(raw) {
			continue
		}
		if rule.Target != "*" {
			inRange := true
			for _, t := range targets {
				if !commandTargetMatches(rule.Target, t) {
					inRange = false
					break
				}
			}
			if len(targets) > 0 && !inRange {
				continue
			}
		}
		// The hit reason describes the cells without the target= token: that
		// token names REFUSED targets on the wire, and a hit must never be
		// misread as one by the control plane's parser.
		return Verdict{Action: rule.Action, RuleID: rule.ID,
			Reason: fmt.Sprintf("命中命令围栏规则 %s（对象 %s / 内容 %s）", rule.ID, rule.Target, rule.Content),
			Shadow: s.Shadow}, true
	}
	verdict := Verdict{Action: s.Command.DefaultAction,
		Reason:        "命令未命中命令围栏规则，按默认动作 " + s.Command.DefaultAction,
		Shadow:        s.Shadow,
		DefaultMissed: true}
	if len(targets) > 0 {
		verdict.Reason += "；范围外 target=" + strings.Join(targets, " target=") +
			"（对象为词法提取，只覆盖直接写在命令里的地址）"
	}
	return verdict, true
}
