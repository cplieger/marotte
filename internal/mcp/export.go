package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/marotte/internal/logsafe"
)

// ACP export + secret masking helpers. Kept in a leaf file so store.go
// stays focused on persistence and life-cycle.

// When maskSecrets is true, every env/header value is replaced by secretMask and each URL goes through MaskedURL (safe
// to send to the browser). When false, values are preserved (for kiro-cli / pre-warm).
func copyServer(s *Server, maskSecrets bool) *Server {
	if s == nil {
		return nil
	}
	c := *s
	c.Args = append([]string(nil), s.Args...)
	c.DisabledTools = append([]string(nil), s.DisabledTools...)
	c.OAuthScopes = slices.Clone(s.OAuthScopes)
	if maskSecrets {
		c.URL, c.OAuthClientMetadataURL = MaskedURL(s.URL), MaskedURL(s.OAuthClientMetadataURL)
		c.OAuthRedirectURI = MaskedURL(s.OAuthRedirectURI)
		c.Env = make([]keyPair, len(s.Env))
		for i, kv := range s.Env {
			c.Env[i] = keyPair{Name: kv.Name, Value: secretMask}
		}
		c.Headers = make([]keyPair, len(s.Headers))
		for i, kv := range s.Headers {
			c.Headers[i] = keyPair{Name: kv.Name, Value: secretMask}
		}
	} else {
		c.Env = copyPairs(s.Env)
		c.Headers = copyPairs(s.Headers)
	}
	return &c
}

// maskedCopy returns a deep copy of s with every env/header value
// replaced by secretMask. Safe to send to the browser.
func maskedCopy(s *Server) *Server { return copyServer(s, true) }

func rawCopy(s *Server) *Server { return copyServer(s, false) }

// ServerView is the record the HTTP API serves: masked, plus the references derived from the raw
// values on every read. The derived field stays off Server, the on-disk schema.
type ServerView struct {
	*Server
	UnresolvedRefs []EnvRef `json:"unresolved_refs,omitempty"`
}

// publicView builds sv's served view. The caller holds sv steady (s.mu or the write turn).
func (s *Store) publicView(sv *Server) *ServerView {
	return &ServerView{Server: maskedCopy(sv), UnresolvedRefs: unresolvedRefs(sv, s.envProbe)}
}

func copyPairs(in []keyPair) []keyPair {
	if in == nil {
		return nil
	}
	out := make([]keyPair, len(in))
	copy(out, in)
	return out
}

// MaskedURL is raw with its userinfo and the value of each query parameter logsafe.SecretName names replaced by the
// mask, every other byte as stored: the form every served view carries, which storedURL maps back on a save.
func MaskedURL(raw string) string {
	raw = maskedUserinfo(raw)
	start := strings.IndexByte(raw, '?')
	if start < 0 {
		return raw
	}
	end := len(raw)
	if hash := strings.IndexByte(raw, '#'); hash >= 0 {
		if hash < start {
			return raw
		}
		end = hash
	}
	params := strings.Split(raw[start+1:end], "&")
	for i, param := range params {
		name, value, found := strings.Cut(param, "=")
		if !found || value == "" {
			continue
		}
		judged := name
		if unescaped, err := url.QueryUnescape(name); err == nil {
			judged = unescaped
		}
		if logsafe.SecretName(judged) {
			params[i] = name + "=" + secretMask
		}
	}
	return raw[:start+1] + strings.Join(params, "&") + raw[end:]
}

// maskedUserinfo is raw with everything before the last '@' of its authority replaced by the mask. It reads bytes, not
// url.Parse, so a value the parser refuses is masked too.
func maskedUserinfo(raw string) string {
	_, rest, found := strings.Cut(raw, "://")
	if !found {
		return raw
	}
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return raw
	}
	scheme := len(raw) - len(rest)
	return raw[:scheme] + secretMask + raw[scheme+at:]
}

// storedURL is the URL a save keeps: the stored one when in is its served form, else in as typed.
func storedURL(in, stored string) string {
	if in == MaskedURL(stored) {
		return stored
	}
	return in
}

// preserveNilSlice keeps the existing value when the update omitted the field
// entirely (nil patch) and otherwise takes the patch, so an explicit empty
// slice is a CLEAR. Both tool lists need that distinction; Store.update states
// what a dropped disabled_tools would cost.
func preserveNilSlice(patch, existing []string) []string {
	if patch == nil {
		return append([]string(nil), existing...)
	}
	return append([]string(nil), patch...)
}

// mergeSecrets returns a new slice that mirrors `patch` in order and key-set, but substitutes the
// previously-stored value wherever the client sent secretMask. Preserves the user's intended
// ordering while keeping secrets round-trip safe.
func mergeSecrets(patch, existing []keyPair) []keyPair {
	out := make([]keyPair, len(patch))
	index := make(map[string]string, len(existing))
	for _, kv := range existing {
		index[kv.Name] = kv.Value
	}
	for i, kv := range patch {
		out[i] = kv
		if kv.Value == secretMask {
			if prev, ok := index[kv.Name]; ok {
				out[i].Value = prev
			} else {
				out[i].Value = ""
			}
		}
	}
	return out
}

// sameSpec reports whether two records describe the same CONNECTION, so a
// re-paste of a configured server is a no-op rather than a conflict. It ignores
// store-owned fields, secret VALUES (a pasted README carries a placeholder) and
// the user's own policy (Enabled, Prewarm, DisabledTools). Env and header NAMES
// compare as sets because they are records on KAS's wire, and OAuth scopes because
// RFC 6749 section 3.3 makes their order meaningless; args stay ordered.
func sameSpec(a, b *Server) bool {
	if a.Transport != b.Transport ||
		strings.TrimSpace(a.Command) != strings.TrimSpace(b.Command) ||
		strings.TrimSpace(a.URL) != strings.TrimSpace(b.URL) ||
		a.OAuthClientID != b.OAuthClientID ||
		a.OAuthClientMetadataURL != b.OAuthClientMetadataURL ||
		a.OAuthRedirectURI != b.OAuthRedirectURI ||
		a.OAuthIssuer != b.OAuthIssuer ||
		a.OAuthMode != b.OAuthMode {
		return false
	}
	if !slices.Equal(a.Args, b.Args) || !slices.Equal(sortedCopy(a.OAuthScopes), sortedCopy(b.OAuthScopes)) {
		return false
	}
	if !slices.Equal(sortedPairNames(a.Env, false), sortedPairNames(b.Env, false)) {
		return false
	}
	return slices.Equal(sortedPairNames(a.Headers, true), sortedPairNames(b.Headers, true))
}

func sortedCopy(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// sortedPairNames returns the pair names in sorted order, lowercased when the
// field dedupes case-insensitively (headers do, env does not — the same split
// validateKeyPairs makes).
func sortedPairNames(pairs []keyPair, fold bool) []string {
	out := make([]string, 0, len(pairs))
	for _, kv := range pairs {
		if fold {
			out = append(out, strings.ToLower(kv.Name))
			continue
		}
		out = append(out, kv.Name)
	}
	slices.Sort(out)
	return out
}

// guardOriginChange refuses to re-attach a preserved secret to a new recipient: mergeSecrets keys
// masked rows by NAME, so a PUT changing who receives them would hand the old recipient's
// credential to the new one. The recipient is the transport and the environment plus, for a remote server, its
// origin (scheme+host, so a same-origin path edit passes), for a stdio server its command and arguments, and for a
// registry server its catalog name. It refuses rather than silently dropping the value.
func guardOriginChange(in, existing *Server) error {
	if !changesRecipient(existing, in) {
		return nil
	}
	for _, rows := range []struct {
		kind          string
		patch, stored []keyPair
	}{{"header", in.Headers, existing.Headers}, {"variable", in.Env, existing.Env}} {
		for i, kv := range rows.patch {
			if kv.Value != secretMask {
				continue
			}
			// Exact-name lookup mirrors mergeSecrets: a name it would not match
			// preserves nothing, so there is nothing to refuse.
			if slices.ContainsFunc(rows.stored, func(p keyPair) bool { return p.Name == kv.Name && p.Value != "" }) {
				return fmt.Errorf(
					"the server now points at %s, so the stored value of %s %d was not carried over: re-enter it",
					recipientLabel(in), rows.kind, i+1,
				)
			}
		}
	}
	return nil
}

// changesRecipient reports whether next sends its secrets somewhere prev did not.
func changesRecipient(prev, next *Server) bool {
	if remoteClass(prev.Transport) != remoteClass(next.Transport) || changesEnv(prev, next) {
		return true
	}
	switch next.Transport {
	case TransportStdio:
		return prev.Command != next.Command || !slices.Equal(prev.Args, next.Args)
	case transportRegistry:
		return strings.TrimSpace(prev.Name) != strings.TrimSpace(next.Name)
	case transportHTTP, transportSSE:
	}
	return changesOrigin(prev.URL, next.URL)
}

// changesEnv reports whether any variable of next's environment differs from prev's, for every row kind: KAS hands a
// stdio or registry row's env to the process it starts and expands it into the command (envrefs.go), and any
// variable (PATH, NODE_OPTIONS, LD_PRELOAD, a package registry) can pick the code that runs. A masked value in next
// stands for prev's.
func changesEnv(prev, next *Server) bool {
	return !slices.Equal(sortedPairs(prev.Env), sortedPairs(mergeSecrets(next.Env, prev.Env)))
}

// sortedPairs is a copy of env ordered by name, then value: KAS's file holds the variables as a set.
func sortedPairs(env []keyPair) []keyPair {
	out := slices.Clone(env)
	slices.SortFunc(out, func(a, b keyPair) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Value, b.Value))
	})
	return out
}

// remoteClass folds http and sse into one: KAS's file names the same URL for both and negotiates which itself
// (renderKASServers), so the header reaches the same origin either way.
func remoteClass(t Transport) Transport {
	if t == transportSSE {
		return transportHTTP
	}
	return t
}

// recipientLabel names next's recipient for the refusal.
func recipientLabel(next *Server) string {
	switch next.Transport {
	case TransportStdio:
		return "a new command or environment"
	case transportRegistry:
		return "another registry server or environment"
	case transportHTTP, transportSSE:
	}
	u, err := url.Parse(strings.TrimSpace(next.URL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "a new address"
	}
	return originLabel(next.URL)
}

// changesOrigin reports whether next names another origin than prev. The host
// fold is ASCII-only, since strings.ToLower reads "gİthub.com" as github.com and
// would carry that origin's secrets over to the lookalike.
func changesOrigin(prev, next string) bool {
	return !urlform.EqualASCIIFold(originLabel(prev), originLabel(next))
}

// originLabel renders a URL's scheme+host, the host lowercased, or the whole
// trimmed string when it does not parse (so two identical unparseable values
// still compare equal and an edit elsewhere in the record is not blocked).
func originLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed
	}
	return u.Scheme + "://" + urlform.FoldHostASCII(u.Host)
}

// errImportDuplicate names two entries of one paste that would become the same
// server. A JSON object cannot hold a duplicate key, but two keys differing only
// in case or in '-' versus '_' survive decoding and collide under nameKey.
var errImportDuplicate = errors.New("names the same server twice")

// EnabledNames returns the set of enabled server names.
func (s *Store) EnabledNames(_ context.Context) map[string]struct{} {
	return s.namesWhere(func(sv *Server) bool { return sv.Enabled })
}

// ConfiguredNames returns every server name this store holds regardless of
// its enabled flag: the set of definitions marotte owns.
func (s *Store) ConfiguredNames(_ context.Context) map[string]struct{} {
	return s.namesWhere(func(*Server) bool { return true })
}

// OAuthClient is a remote server's url and pre-registered OAuth client ID, the key kiro-cli files the client's
// secret under, and the authorization server the record pins that secret to; all empty for a local server.
type OAuthClient struct {
	URL      string
	ClientID string
	Issuer   string
}

// Names reports whether a form's url, client ID and issuer name c: the url as stored or in its served form
// (MaskedURL).
func (c OAuthClient) Names(rawURL, clientID, issuer string) bool {
	return clientID == c.ClientID && issuer == c.Issuer && (rawURL == c.URL || rawURL == MaskedURL(c.URL))
}

// OAuthClient returns the stored server name's OAuth client; found is false for a name the store does not hold.
func (s *Store) OAuthClient(name string) (client OAuthClient, found bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sv := s.findByNameLocked(name)
	if sv == nil {
		return OAuthClient{}, false
	}
	return OAuthClient{URL: sv.URL, ClientID: sv.OAuthClientID, Issuer: sv.OAuthIssuer}, true
}

// namesWhere collects the names of the stored servers matching keep. One helper
// for the two name sets so they cannot drift in how they read the store.
func (s *Store) namesWhere(keep func(*Server) bool) map[string]struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]struct{}, len(s.servers))
	for _, sv := range s.servers {
		if keep(sv) {
			out[sv.Name] = struct{}{}
		}
	}
	return out
}
