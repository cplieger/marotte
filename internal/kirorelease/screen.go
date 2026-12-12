// Credential names a kiro-cli spawn or an agent command would inherit are dropped. A denylist, because build tools
// read an unenumerable environment; a drop, because refusing would refuse the chat. The screen keeps a credential
// out of command output by accident, not out of a deliberate read: a command can still read /proc and /config.

package kirorelease

import (
	"strings"
)

// EnvAllowVar is the operator override: comma-separated names to pass through anyway. Composition reads it; this
// package reads no environment. A name-shape denylist will catch a non-credential, and a guard with no way past it
// gets disabled.
const EnvAllowVar = "MAROTTE_ALLOW_BRIDGE_ENV"

// credentialEnvSuffixes catch the two conventional credential shapes, `*_TOKEN` and `*_SECRET`, which cover every
// forge and registry spelling (TestScreenEnv_DropsEveryNameTheDecisionNames pins them). Case-sensitive like
// POSIX: a case variant is a variable nobody reads.
var credentialEnvSuffixes = []string{"_TOKEN", "_SECRET"}

// KiroAPIKeyVar is kiro-cli's headless API-key credential; composition reports at boot when it is allowlisted.
const KiroAPIKeyVar = "KIRO_API_KEY" //nolint:gosec // G101: an environment variable NAME, not a credential

// credentialEnvNames are credentials ending in `_ID` or `_KEY`, suffixes too broad for rules. KAS prefers an env API
// key to the relay's login, so an inherited KiroAPIKeyVar replaces the signed-in identity. AWS_REGION, AWS_PROFILE
// and AWS_DEFAULT_REGION are configuration, so no `AWS_` prefix rule.
var credentialEnvNames = map[string]struct{}{
	"AWS_ACCESS_KEY_ID":     {},
	"AWS_SECRET_ACCESS_KEY": {},
	KiroAPIKeyVar:           {},
}

// ParseEnvAllowlist turns the operator's comma-separated EnvAllowVar value into a set; nil for blank input.
// Composition owns the environment read.
func ParseEnvAllowlist(raw string) map[string]struct{} {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	out := make(map[string]struct{})
	for name := range strings.SplitSeq(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out[name] = struct{}{}
		}
	}
	return out
}

// Withholds reports whether the credential screen drops name from a spawn's environment, given the operator's
// allowlist (a ParseEnvAllowlist result).
func Withholds(name string, allowed map[string]struct{}) bool {
	if _, ok := allowed[name]; ok {
		return false
	}
	if _, ok := credentialEnvNames[name]; ok {
		return true
	}
	for _, suffix := range credentialEnvSuffixes {
		// A variable named exactly `_TOKEN` is read by nobody.
		if len(name) > len(suffix) && strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// ScreenEnv is inherited minus every name Withholds drops, with the dropped names in order. A caller appends its
// own overlay after it unscreened: os/exec keeps a key's last value, so screening the overlay could resolve PATH
// out of the wrong install.
func ScreenEnv(inherited []string, allowed map[string]struct{}) (env, dropped []string) {
	env = make([]string, 0, len(inherited))
	for _, kv := range inherited {
		// `KEY=` is an assignment; an entry with no `=` (seen on exotic platforms) is classified by its whole text.
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			name = kv
		}
		if Withholds(name, allowed) {
			dropped = append(dropped, name)
			continue
		}
		env = append(env, kv)
	}
	return env, dropped
}
