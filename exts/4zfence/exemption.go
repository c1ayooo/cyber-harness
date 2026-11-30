package fence

import (
	"net/url"
	"strings"
)

// ControlPlaneExemption returns the proxy's request-exemption hook (seam G2)
// for one control plane, named by the server URL this node serves it on: the
// fence is a statement about the target range, so
// the executor's calls to its own control plane must always work — forwarded
// unjudged and uncaptured, and capturing them would leak their Authorization
// headers into the traffic view (fork patch 36). The exemption covers exactly
// the platform's own endpoint — the server URL's host:port, spelled as
// configured (case-insensitive host, the scheme's default port filled in).
// Every other endpoint is a target like any other: judged and captured, on
// loopback too, in every other spelling — a differently-spelled loopback host
// is not known to be the platform, and a name-form equivalence (the whole
// 127.0.0.0/8 family, localhost↔literals) is exactly the matching that
// leaked the exemption to loopback targets before 2026-11-30. The executor's
// own bookkeeping calls carry the configured spelling, so exact endpoint
// equality is enough; a hand-spelled variant that misses is judged and
// refuses like any out-of-range call. An empty or unparseable URL exempts
// nothing.
//
// The policy lives here since E3: the proxy carries a generic exemption hook,
// the composition wires this constructor's result into it. The hook reads the
// request URL, so the comparison can weigh the port.
func ControlPlaneExemption(serverURL string) func(requestURL string) bool {
	platformHost, platformPort := endpointOf(serverURL)
	if platformHost == "" {
		return func(string) bool { return false }
	}
	return func(requestURL string) bool {
		host, port := endpointOf(requestURL)
		return host != "" && port == platformPort && host == platformHost
	}
}

// endpointOf parses one URL — the server URL, or a proxied request URL — into
// its endpoint: the lowercase host and the effective port, the explicit one or
// the scheme's default when absent (http 80, https 443). A URL without a host
// (or one that does not parse) has no endpoint and matches nothing.
func endpointOf(raw string) (host, port string) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", ""
	}
	host = strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", ""
	}
	if port = parsed.Port(); port == "" {
		switch parsed.Scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return host, port
}
