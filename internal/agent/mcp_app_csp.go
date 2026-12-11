package agent

import (
	"strconv"
	"strings"
)

// The bounds on a view's declared hosts. 4 KiB keeps the one CSP header well under common proxy header budgets
// (Caddy and nginx allow 8 KiB or more for all headers together).
const (
	mcpAppSourceBytes  = 253
	mcpAppSourcesLimit = 16
	mcpAppPolicyBytes  = 4 << 10
	mcpAppTooManyHosts = "too-many-hosts"
)

// mcpAppPolicy is the frame document's Content-Security-Policy at the MCP Apps extension's defaults, widened only
// by the hosts csp declares. A declared source outside the host grammar is dropped; false when a list keeps more
// than mcpAppSourcesLimit sources or the policy is over mcpAppPolicyBytes.
func mcpAppPolicy(csp *mcpAppCSP) (string, bool) {
	var res, conn, frame, base []string
	for _, l := range []struct {
		dst *[]string
		src []string
	}{{&res, csp.ResourceDomains}, {&conn, csp.ConnectDomains}, {&frame, csp.FrameDomains}, {&base, csp.BaseURIDomains}} {
		seen := make(map[string]struct{}, mcpAppSourcesLimit)
		for _, s := range l.src {
			if _, dup := seen[s]; dup || !mcpAppSource(s) {
				continue
			}
			if len(seen) == mcpAppSourcesLimit {
				return "", false
			}
			seen[s] = struct{}{}
			*l.dst = append(*l.dst, s)
		}
	}
	with := func(fixed string, srcs []string) string {
		return strings.Join(append([]string{fixed}, srcs...), " ")
	}
	orNone := func(srcs []string) string {
		if len(srcs) == 0 {
			return "'none'"
		}
		return strings.Join(srcs, " ")
	}
	p := strings.Join([]string{
		"sandbox allow-scripts", "default-src 'none'",
		with("script-src 'unsafe-inline'", res), with("style-src 'unsafe-inline'", res),
		with("img-src data:", res), with("font-src data:", res), with("media-src data:", res),
		"connect-src " + orNone(conn), "frame-src " + orNone(frame), "base-uri " + orNone(base),
		"form-action 'none'", "object-src 'none'", "worker-src 'none'", "frame-ancestors 'self'",
	}, "; ")
	return p, len(p) <= mcpAppPolicyBytes
}

// mcpAppSource reports whether s is an https or wss host-source: a host of letter, digit and hyphen labels with
// an optional "*." prefix and an optional port, and nothing else, so it cannot end a directive or add a keyword.
func mcpAppSource(s string) bool {
	if len(s) > mcpAppSourceBytes {
		return false
	}
	rest, ok := strings.CutPrefix(s, "https://")
	if !ok {
		if rest, ok = strings.CutPrefix(s, "wss://"); !ok {
			return false
		}
	}
	host, port, hasPort := strings.Cut(rest, ":")
	if hasPort {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	host = strings.TrimPrefix(host, "*.")
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || strings.Trim(label, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-") != "" {
			return false
		}
	}
	return true
}
