package mcp

import (
	"regexp"
	"strings"
)

// kasPlaceholder is the reference KAS expands in every string of a file-based server entry: its
// expandEnvironmentVariables regexp (kiro-cli 3.5.0 acp-server.js, the function before resolveServerEnv,
// near char 3,744,843). Re-check it at a kiro-cli bump. The optional env:/input: prefix is marotte's
// addition: those VS Code and Cursor spellings never match KAS's regexp, so KAS leaves them literal.
var kasPlaceholder = regexp.MustCompile(`\$\{(?:(env|input):)?([A-Za-z_][A-Za-z0-9_]*)\}`)

// EnvLookup reads one name from the environment kiro-cli runs with; ok is false for a name it does not hold.
type EnvLookup func(name string) (value string, ok bool)

// ExpandLikeKAS is s as KAS's expandEnvironmentVariables (mM, kiro-cli 3.9.0) expands a field of a server with no
// env of its own: an unprefixed ${NAME} lookup holds becomes its value unless the value starts with "()" after a
// trim; every other reference stays literal.
func ExpandLikeKAS(s string, lookup EnvLookup) string {
	return kasPlaceholder.ReplaceAllStringFunc(s, func(ref string) string {
		m := kasPlaceholder.FindStringSubmatch(ref)
		if m[1] != "" {
			return ref
		}
		v, ok := lookup(m[2])
		if !ok || strings.HasPrefix(strings.TrimSpace(v), "()") {
			return ref
		}
		return v
	})
}

// EnvRefCause says why KAS will hand a server a ${NAME} reference as literal text.
type EnvRefCause string

// EnvRefResolved is a probe's answer for a name kiro-cli's environment carries. EnvRefWithheld is a
// name marotte's credential screen drops from that environment, EnvRefUnset one it does not hold
// (or holds as a value starting with "()", which KAS refuses to expand). envRefUnsupported is an
// env: or input: reference, which KAS never expands.
const (
	EnvRefResolved    EnvRefCause = ""
	EnvRefWithheld    EnvRefCause = "withheld"
	EnvRefUnset       EnvRefCause = "unset"
	envRefUnsupported EnvRefCause = "unsupported"
)

// EnvProbe answers how kiro-cli's environment holds name. It must not return a value.
type EnvProbe func(name string) EnvRefCause

// EnvRef is one reference a server will receive literally. Name is the text between ${ and }, so an
// unsupported reference keeps its prefix ("env:GITHUB_TOKEN"). Never a value.
type EnvRef struct {
	Name  string      `json:"name"`
	Cause EnvRefCause `json:"cause"`
}

// unresolvedRefs lists, in first-seen order and once per name, the references in the strings
// renderKASServers emits for sv that KAS will leave literal. As in KAS's resolveServerEnv, env
// values expand against the process environment only, and every other field also against the
// names the rendered env declares. A nil probe reports every identifier reference resolved.
func unresolvedRefs(sv *Server, probe EnvProbe) []EnvRef {
	var env []keyPair
	var fields []string
	switch sv.Transport {
	case TransportStdio:
		env = sv.Env
		fields = append([]string{sv.Command}, sv.Args...)
	case transportHTTP, transportSSE:
		fields = append(fields, sv.URL)
		fields = appendValues(fields, sv.Headers)
		fields = append(fields, sv.OAuthClientID, sv.OAuthRedirectURI, sv.OAuthClientMetadataURL, sv.OAuthIssuer)
	case transportRegistry:
		env = sv.Env
		fields = appendValues(fields, sv.Headers)
	default:
		return nil
	}
	declared := make(map[string]bool, len(env))
	for _, kv := range env {
		declared[kv.Name] = true
	}
	var out []EnvRef
	seen := map[string]bool{}
	scan := func(s string, ownEnv map[string]bool) {
		for _, m := range kasPlaceholder.FindAllStringSubmatch(s, -1) {
			prefix, name := m[1], m[2]
			ref := EnvRef{Name: name}
			switch {
			case prefix != "":
				ref = EnvRef{Name: prefix + ":" + name, Cause: envRefUnsupported}
			case ownEnv[name] || probe == nil:
				continue
			default:
				ref.Cause = probe(name)
			}
			if ref.Cause == EnvRefResolved || seen[ref.Name] {
				continue
			}
			seen[ref.Name] = true
			out = append(out, ref)
		}
	}
	for _, f := range fields {
		scan(f, declared)
	}
	for _, kv := range env {
		scan(kv.Value, nil)
	}
	return out
}

func appendValues(dst []string, pairs []keyPair) []string {
	for _, kv := range pairs {
		dst = append(dst, kv.Value)
	}
	return dst
}
