package scoperules

import (
	"net/url"
	"strings"
)

// canonicalPath normalizes a request path into the form the server will
// actually act on. The path ruleMatches receives is the escaped RequestURI()
// form (query string included); compared as a raw string, /%61dmin,
// /x/../admin, //admin and /admin;x=1 all slip past a deny row on /admin,
// while /api/../admin lands inside an allow row on /api/ — yet the server
// reads every one of them as /admin. The fence must compare against the same
// form the server sees, or deny rows are bypassed by encodings, dot segments
// and path parameters while allow rows are broken open by relative traversal.
// Percent-decoding runs exactly once and keeps the original on error;
// everything else is unambiguous text normalization. The order of the steps
// matters: the query string is split off first and appended back verbatim,
// and decoding happens before slash merging and dot-segment resolution
// (/%2f and /%2e must become / and . before those steps can see them).
func canonicalPath(path string) string {
	// The query string (everything from the first ?) is set aside and
	// appended back verbatim.
	body := path
	query := ""
	if i := strings.IndexByte(body, '?'); i >= 0 {
		query = body[i:]
		body = body[:i]
	}
	// Percent-decode once; keep the original if decoding fails.
	if decoded, err := url.PathUnescape(body); err == nil {
		body = decoded
	}
	// Backslashes are slashes.
	body = strings.ReplaceAll(body, "\\", "/")
	// Merge consecutive slashes (empty segments drop).
	segments := make([]string, 0, strings.Count(body, "/")+1)
	for _, seg := range strings.Split(body, "/") {
		if seg == "" {
			continue
		}
		// Strip each segment from the ; onward; drop segments left empty.
		if i := strings.IndexByte(seg, ';'); i >= 0 {
			seg = seg[:i]
		}
		if seg == "" {
			continue
		}
		segments = append(segments, seg)
	}
	// Resolve dot segments: . drops; .. pops the previous segment, or drops
	// when already at the root.
	resolved := make([]string, 0, len(segments))
	for _, seg := range segments {
		switch seg {
		case ".":
		case "..":
			if len(resolved) > 0 {
				resolved = resolved[:len(resolved)-1]
			}
		default:
			resolved = append(resolved, seg)
		}
	}
	// Join on / and guarantee a leading /; an empty result is /. When the
	// path ended in a /, keep the trailing slash (net/http's cleanPath does
	// the same): normalization must not turn the directory form /api/ into
	// /api, or it would fall outside the /api/ allow prefix itself.
	out := "/" + strings.Join(resolved, "/")
	if len(resolved) > 0 && strings.HasSuffix(body, "/") {
		out += "/"
	}
	return out + query
}
