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
	"strconv"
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
	// Warnings names the rows Parse dropped; the caller logs them.
	Warnings []string `json:"-"`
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
// parseCommandSection validates the command half of one manifest document.
// Like the traffic table it tolerates bad ROWS: a row the node cannot judge
// (bad action, unusable target, uncompilable regex) is dropped with a
// warning and the rest judges — one undecodable row must not cost the
// session its whole fence (红队 H33). Document-level problems (an unusable
// default action) are still errors.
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
	kept := make([]CommandRule, 0, len(section.Rules))
	for i := range section.Rules {
		rule := &section.Rules[i]
		rule.Target = strings.ToLower(strings.TrimSpace(rule.Target))
		content := strings.TrimSpace(rule.Content)
		switch {
		case !validAction[rule.Action]:
			section.Warnings = append(section.Warnings,
				fmt.Sprintf("command rule %q dropped: action %q is not record/review/block", rule.ID, rule.Action))
		case !validCommandTarget(rule.Target):
			section.Warnings = append(section.Warnings,
				fmt.Sprintf("command rule %q dropped: target %q is not *, a domain, an IP or a CIDR", rule.ID, rule.Target))
		case content == "":
			section.Warnings = append(section.Warnings,
				fmt.Sprintf("command rule %q dropped: no content cell", rule.ID))
		default:
			if content == "*" {
				rule.re = nil
			} else {
				re, err := regexp.Compile(content)
				if err != nil {
					section.Warnings = append(section.Warnings,
						fmt.Sprintf("command rule %q dropped: content does not compile: %v", rule.ID, err))
					continue
				}
				rule.re = re
			}
			rule.Content = content
			kept = append(kept, *rule)
		}
	}
	section.Rules = kept
	return nil
}

// The target extractor. Order matters: URLs are consumed first so their host
// is taken once; version comparisons (`==`, `>=`, `<=`, `~=`) and file-suffix
// shapes are excluded so package versions and local scripts do not become
// targets. Numeric IP spellings glibc's inet_aton also accepts (hex, mixed
// hex/octal, leading zeros) are normalized to dotted quads.
var (
	urlRe  = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s'"<>]+`)
	ipv4Re = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	// A CIDR argument carries a prefix length of 0–32: "/dev/tcp/10.0.169.5/4444"
	// must not parse as "10.0.169.5/44" (红队 OBJ-8).
	cidrRe     = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}/(3[0-2]|[12][0-9]|[0-9])\b`)
	hostPortRe = regexp.MustCompile(`\b((?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}):\d{2,5}\b`)
	// Any dotted name with an alphabetic TLD is a candidate domain; the
	// file-suffix list below separates local files from hosts. A fixed TLD
	// whitelist made every non-listed TLD (.internal, .lan, .xyz, .corp, …)
	// invisible (红队 OBJ-1) — case-blind on purpose.
	domainRe = regexp.MustCompile(`\b((?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z][a-zA-Z0-9-]{1,61})\b`)
	// user@host, including single-label hosts ("ssh admin@intranet").
	userAtRe = regexp.MustCompile(`[a-zA-Z0-9._-]{2,}@((?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z]{2,63}|(?:\d{1,3}\.){3}\d{1,3}|[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)`)
	// IPv6 candidate: three-plus colon-separated hex groups. The Go-side
	// filter below keeps only the unambiguous spellings (a "::" or a full
	// eight groups), so clock-like strings ("12:34:56") do not match
	// (红队 OBJ-3). RE2 has no lookahead, hence the candidate-then-filter.
	ipv6Re = regexp.MustCompile(`\b[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{0,4}){2,7}\b`)
	// inet_aton spellings: mixed hex/octal dotted (0x0a.0.99.1), leading-zero
	// dotted (010.000.000.001), and a full 32-bit hex number (0x0a006301).
	// A hex number without a dot is only read as an address where a target
	// can stand — the argument of a command that takes a target (nc, nmap,
	// curl…); elsewhere it is a constant in program text (0xff, 0xffffffff).
	numIPRe = regexp.MustCompile(`\b0[xX][0-9a-fA-F]{1,2}(?:\.[0-9a-fA-FxX]{1,4}){3}\b|\b0\d{1,3}(?:\.0?\d{1,3}){3}\b|\b0[xX][0-9a-fA-F]{8}\b`)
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
		// Web, bytecode and build outputs: a bare "admin.php" or "a05.jar"
		// on a command line is a file, not a host with that TLD.
		"php": true, "php3": true, "php4": true, "php5": true, "php7": true,
		"phtml": true, "jsp": true, "jspx": true, "asp": true, "aspx": true,
		"cgi": true, "jar": true, "war": true, "class": true, "dll": true,
		"o": true, "out": true, "obj": true, "elf": true, "appimage": true,
		"ini": true, "cfg": true, "toml": true, "properties": true, "lock": true,
		"tmp": true, "temp": true, "dat": true, "db": true, "sqlite": true,
		"sqlite3": true, "pem": true, "key": true, "crt": true, "cer": true,
		"h": true, "hpp": true, "c": true, "cpp": true, "cc": true, "rs": true,
		"java": true, "kt": true, "cs": true, "mjs": true, "cjs": true,
		"jsx": true, "tsx": true, "vue": true, "map": true, "bat": true,
		"ps1": true, "msi": true, "ico": true, "svg": true, "gif": true,
		"webp": true, "mp4": true, "mkv": true, "ttf": true, "woff": true,
		"woff2": true, "iso": true, "img": true, "7z": true, "rar": true,
		"xz": true, "bz2": true, "zst": true, "tgz": true, "jsonl": true,
		"ndjson": true, "fifo": true, "sock": true, "pid": true, "idx": true,
		"err": true, "raw": true, "pcapng": true, "evtx": true,
	}
	// Comparison operators that turn the next number into a version, not a
	// target ("opencv-python==4.10.0.84"). A single "=" is a variable
	// assignment ("T=10.0.99.1", "set RHOSTS=…"), and the address after it IS
	// a target the command will touch (红队 OBJ-5).
	versionAfter = func(s string, idx int) bool {
		if idx == 0 {
			return false
		}
		switch s[idx-1] {
		case '<', '>', '~':
			return true
		case '=':
			return idx >= 2 && s[idx-2] == '='
		}
		return false
	}
)

// commandTargetMatches reports whether one extracted target falls inside a
// row's target cell — the traffic table's host grammar, reused verbatim so a
// CIDR row means the same range to both tables. A CIDR argument (an nmap
// range) matches only when the row contains the ENTIRE argument range: a
// sweep wider than the row (10.0.128.0/17 against a /18 row) is not covered
// by it.
func commandTargetMatches(pattern, target string) bool {
	if strings.Contains(target, "/") {
		prefix, err := netip.ParsePrefix(target)
		if err != nil {
			return hostMatches(pattern, target)
		}
		first := prefix.Masked()
		// The last address of the arg range: set every host bit below the
		// prefix length.
		hostBits := prefix.Addr().BitLen() - prefix.Bits()
		lastAddr := first.Addr()
		if hostBits > 0 && lastAddr.Is4() {
			// Every host bit of the prefix set to one: 2^hostBits - 1. A
			// shift by 32 is undefined, so a /0 is spelled out.
			inv := ^uint32(0)
			if hostBits < 32 {
				inv = uint32(1)<<uint(hostBits) - 1
			}
			a4 := lastAddr.As4()
			v := uint32(a4[0])<<24 | uint32(a4[1])<<16 | uint32(a4[2])<<8 | uint32(a4[3])
			v |= inv
			lastAddr = netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
		}
		return hostMatches(pattern, first.Addr().String()) && hostMatches(pattern, lastAddr.String())
	}
	return hostMatches(pattern, target)
}

// commandActionSeverity orders the three actions by how much they constrain
// the invocation: among rows that all match, the most severe wins — never
// the table's row order (红队 CMD-1: an allow row above a content rule must
// not silence it).
var commandActionSeverity = map[string]int{ActionRecord: 0, ActionReview: 1, ActionBlock: 2}

// JudgeCommand judges one command text. judged is false for a disabled section
// (or a nil set): the caller must not invent a verdict. Every row whose
// content cell matches the raw text AND whose target cell covers every
// extracted target is a hit; the MOST SEVERE hit wins (block > review >
// record, ties in table order). A command with no visible targets passes the
// object axis vacuously (the fence refuses objects it can see, not work it
// cannot read). The refusal names only the targets NO row admits.
func (s *Set) JudgeCommand(raw string) (Verdict, bool) {
	if s == nil || !s.Command.Enabled {
		return Verdict{}, false
	}
	targets, opaque := commandTargets(raw)
	best := -1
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
		if best < 0 || commandActionSeverity[s.Command.Rules[i].Action] > commandActionSeverity[s.Command.Rules[best].Action] {
			best = i
		}
	}
	if best >= 0 {
		hit := &s.Command.Rules[best]
		// The hit reason describes the cells without the target= token: that
		// token names REFUSED targets on the wire, and a hit must never be
		// misread as one by the control plane's parser.
		return Verdict{Action: hit.Action, RuleID: hit.ID,
			Reason: fmt.Sprintf("命中命令围栏规则 %s（对象 %s / 内容 %s）", hit.ID, hit.Target, hit.Content),
			Shadow: s.Shadow}, true
	}
	verdict := Verdict{Action: s.Command.DefaultAction,
		Reason:        "命令未命中命令围栏规则，按默认动作 " + s.Command.DefaultAction,
		Shadow:        s.Shadow,
		DefaultMissed: true}
	if len(targets) > 0 {
		refused := refusedTargets(s, targets)
		if len(refused) > 0 {
			verdict.Reason += "；范围外 target=" + strings.Join(refused, " target=") +
				"（对象为词法提取，只覆盖直接写在命令里的地址）"
		}
	}
	// An indirect target form changes nothing here: the command still passes,
	// and the reason says the object axis saw nothing.
	if opaque {
		verdict.Reason += invisibleTargetReason
	}
	return verdict, true
}

// refusedTargets narrows the extracted targets to the ones NO record row's
// target cell admits — the allowlist is the record rows; a target admitted
// only by a block or review row is still out of range (those rows deny or
// hold, they never admit).
func refusedTargets(s *Set, targets []string) []string {
	var out []string
	for _, t := range targets {
		admitted := false
		for i := range s.Command.Rules {
			if s.Command.Rules[i].Action == ActionRecord && commandTargetMatches(s.Command.Rules[i].Target, t) {
				admitted = true
				break
			}
		}
		if !admitted {
			out = append(out, t)
		}
	}
	return out
}

// numericToIP canonicalizes the inet_aton spellings a tool accepts (hex,
// mixed hex/octal dotted, leading-zero dotted) to a dotted quad. ok is false
// for anything that does not map to exactly four octets.
func numericToIP(raw string) (string, bool) {
	parsePart := func(part string) (uint32, bool) {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, false
		}
		base, digits := 10, part
		switch {
		case strings.HasPrefix(strings.ToLower(part), "0x"):
			base, digits = 16, part[2:]
		case len(part) > 1 && part[0] == '0':
			base, digits = 8, part[1:]
		}
		if digits == "" {
			return 0, false
		}
		var v uint64
		for _, r := range digits {
			var d uint64
			switch {
			case r >= '0' && r <= '9':
				d = uint64(r - '0')
			case base == 16 && r >= 'a' && r <= 'f':
				d = uint64(r-'a') + 10
			case base == 16 && r >= 'A' && r <= 'F':
				d = uint64(r-'A') + 10
			default:
				return 0, false
			}
			v = v*uint64(base) + d
			if v > 255 {
				return 0, false
			}
		}
		return uint32(v), true
	}
	if strings.Contains(raw, ".") {
		parts := strings.Split(raw, ".")
		if len(parts) != 4 {
			return "", false
		}
		var out [4]byte
		for i, part := range parts {
			v, ok := parsePart(part)
			if !ok {
				return "", false
			}
			out[i] = byte(v)
		}
		return netip.AddrFrom4(out).String(), true
	}
	// A single hex number: split into four bytes big-endian.
	digits := strings.TrimPrefix(strings.TrimPrefix(raw, "0x"), "0X")
	if len(digits) < 2 || len(digits) > 8 {
		return "", false
	}
	v, err := strconv.ParseUint(digits, 16, 32)
	if err != nil {
		return "", false
	}
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String(), true
}
