package mcp

// Pasting a publisher's block: the `mcpServers`-style JSON map of servers a README hands
// out, translated into marotte's records as the inverse of kasfile.go's renderKASServers. Keys fall
// in three classes: consumed, known-but-unmodelled (accepted with a note), and unknown (400 naming
// the key and its nearest match), since encoding/json would silently drop a typo like "comand".

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/marotte/internal/jsonfault"
)

const (
	// A README lists two or three servers; a block naming more than this is not something to install
	// in one gesture.
	maxImportServers = 32
	// importSuggestDistance is the edit-distance ceiling for a "did you mean"
	// hint. 2 catches a transposition or a dropped letter ("comand", "agrs")
	// without pairing unrelated short keys ("url" / "env" are distance 3).
	importSuggestDistance = 2
	// maxImportBlockKeys bounds the key count of any one object before it is
	// classified, so a hostile paste cannot make the sort dominate the request.
	maxImportBlockKeys = 128
)

// `name` is here because a single-server paste (the panel's own template) carries its name inside
// the object, where a block carries it as the map key.
var pasteServerKeys = []string{
	"args", "command", "disabled", "disabledTools",
	"env", "headers", "name", "oauth", keyOAuthScopes, "prewarm", "timeout", "timeoutMs", "type", "url",
	"versionNegotiation", "waitForReady",
}

// Each is accepted with a note naming why, so a block carrying one installs instead of erroring,
// and the user is not left wondering whether it was a typo. The reasons are the user's, not the
// schema's: "no field for it" is actionable, "unknown key" would not be.
var pasteServerIgnored = map[string]string{
	"$schema":     noteSchemaPointer,
	"alwaysAllow": perServerApprovalIgnored,
	"autoApprove": perServerApprovalIgnored,
	"cwd":         "Not stored: marotte has no working-directory field.",
	"description": "Not stored, because the name is the label.",
	"icon":        "Not stored.",
}

const (
	perServerApprovalIgnored = "Kiro does not read a per-server approval list; your permission settings decide each call."
	noteSchemaPointer        = "Not stored: a schema pointer, not configuration."
)

// keyOAuthScopes is the scopes key both a server and its oauth object take.
const keyOAuthScopes = "oauthScopes"

// pasteOAuthKeys are the keys of a server's nested `oauth` object that marotte stores. A scope list may
// sit there (`oauthScopes`, else `scopes`) or in the sibling server key `oauthScopes`, which wins.
//
// The nested object needs its own classification pass: encoding/json drops a
// key with no matching field, so without one a misspelt `clientIdd` would be
// accepted and discarded silently.
var pasteOAuthKeys = []string{"clientId", "clientMetadataUrl", "clientSecret", "issuer", "mode", keyOAuthScopes, "redirectUri", "scopes"}

// The wrapper and the organization provider are consumed; a single-server object is detected by both
// being absent.
var pasteTopKeys = []string{kasIdentityProviderKey, kasServerKey}

// pasteIdentityProviderKeys are the keys of KAS's top-level identityProvider object, its closed schema.
var pasteIdentityProviderKeys = []string{"authorizationEndpoint", "clientId", "issuer", "name", "tokenEndpoint"}

var pasteTopIgnored = map[string]string{
	"$schema": noteSchemaPointer,
	"inputs":  "Not stored: an editor's input-prompt list. Type the values into the form instead.",
}

// importRequest is one parsed paste: the records to create, and the notes the translation produced (an unmodelled
// key, a name that had to be adjusted), in the order their keys appear in the paste.
type importRequest struct {
	// identityProvider is the block's organization provider, nil when it names none.
	identityProvider *IdentityProvider
	servers          []*Server
	// clientSecrets is each pasted oauth.clientSecret by the server it came with, handed to kiro-cli once the
	// records land and never stored on one.
	clientSecrets map[*Server]string
	// positions is each server's one-based place in the paste, parallel to servers, which are in name order.
	positions []int
	notes     []importNote
}

func (req *importRequest) addServer(sv *Server, position int) {
	req.servers = append(req.servers, sv)
	req.positions = append(req.positions, position)
}

type pasteIdentityProvider struct {
	Issuer                string `json:"issuer"`
	ClientID              string `json:"clientId"`
	Name                  string `json:"name"`
	AuthorizationEndpoint string `json:"authorizationEndpoint"`
	TokenEndpoint         string `json:"tokenEndpoint"`
}

// importNote is one thing the import says about a pasted key, shown as the key then Text. Key is the key's path
// ("oauth.scopes"), or the pasted name a renaming is about; Server is the server it sits on, empty at the top level.
type importNote struct {
	Server string `json:"server,omitempty"`
	Key    string `json:"key"`
	Text   string `json:"text"`
	// pos is the key's position path from the paste's root, which orders the notes.
	pos []int
}

// noteScope is one pasted object a note can be about: its server, its position path and its keys' positions,
// which encoding/json's maps discard.
type noteScope struct {
	order  map[string]int
	server string
	prefix string
	at     []int
}

func newNoteScope(at []int, raw json.RawMessage) noteScope {
	return noteScope{at: at, order: keyOrder(raw)}
}

// child is the scope of the object under key, whose notes read as "key.<member>".
func (sc noteScope) child(key string, raw json.RawMessage) noteScope {
	return noteScope{server: sc.server, prefix: sc.prefix + key + ".", at: sc.pos(key), order: keyOrder(raw)}
}

func (sc noteScope) pos(key string) []int {
	return append(slices.Clip(sc.at), sc.order[key])
}

// note records text about key, a member of sc's object.
func (req *importRequest) note(sc noteScope, key, text string) {
	req.notes = append(req.notes, importNote{Server: sc.server, Key: sc.prefix + key, Text: text, pos: sc.pos(key)})
}

// keyOrder maps each key of a JSON object to its position; nil for anything else.
func keyOrder(raw json.RawMessage) map[string]int {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	order := map[string]int{}
	for i := 0; dec.More(); i++ {
		tok, err := dec.Token()
		key, ok := tok.(string)
		var skip json.RawMessage
		if err != nil || !ok || dec.Decode(&skip) != nil {
			return order
		}
		order[key] = i
	}
	return order
}

type pasteOAuth struct {
	ClientID          string   `json:"clientId"`
	ClientMetadataURL string   `json:"clientMetadataUrl"`
	ClientSecret      string   `json:"clientSecret"`
	RedirectURI       string   `json:"redirectUri"`
	Issuer            string   `json:"issuer"`
	Mode              string   `json:"mode"`
	OAuthScopes       []string `json:"oauthScopes"`
	Scopes            []string `json:"scopes"`
}

// `env` and `headers` are absent on purpose: they are JSON records, and marotte stores ordered
// KeyPairs, so they are decoded from the raw bytes to keep the README's order (a Go map would
// discard it, and the order is what the user reads in the form).
type pasteServer struct {
	OAuth              *pasteOAuth `json:"oauth"`
	Command            *string     `json:"command"`
	URL                *string     `json:"url"`
	Type               *string     `json:"type"`
	VersionNegotiation *string     `json:"versionNegotiation"`
	Disabled           *bool       `json:"disabled"`
	Prewarm            *bool       `json:"prewarm"`
	WaitForReady       *bool       `json:"waitForReady"`
	Timeout            *int        `json:"timeout"`
	TimeoutMs          *int        `json:"timeoutMs"`
	Args               []string    `json:"args"`
	DisabledTools      []string    `json:"disabledTools"`
	OAuthScopes        []string    `json:"oauthScopes"`
}

// Two shapes are accepted, because a user pastes whatever the README gave them: a `mcpServers`
// block (one or more servers, keyed by name) or a single server object carrying its own `name`.
func parseImportBody(data []byte) (*importRequest, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("body must be a JSON object: %w", err)
	}
	if len(doc) == 0 {
		return nil, errors.New(`empty object: paste the "mcpServers" block from the server's README`)
	}
	// Non-nil so the response carries [] rather than null: the client's type says
	// an array, and one shape on the wire beats two the reader has to handle.
	req := &importRequest{notes: []importNote{}}
	root := newNoteScope(nil, data)
	block, isBlock := doc[kasServerKey]
	idp, hasIDP := doc[kasIdentityProviderKey]
	if !isBlock && !hasIDP {
		return inPasteOrder(parseSingleServer(doc, data, root, req))
	}
	if err := classifyKeys("", root, doc, pasteTopKeys, pasteTopIgnored, req); err != nil {
		return nil, err
	}
	if hasIDP {
		ip, err := parseIdentityProvider(root.child(kasIdentityProviderKey, idp), idp, req)
		if err != nil {
			return nil, err
		}
		req.identityProvider = ip
	}
	if !isBlock {
		return inPasteOrder(req, nil)
	}
	return inPasteOrder(parseServerBlock(root.child(kasServerKey, block), block, req))
}

// inPasteOrder orders req's notes as their keys appear in the paste.
func inPasteOrder(req *importRequest, err error) (*importRequest, error) {
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(req.notes, func(a, b importNote) int { return slices.Compare(a.pos, b.pos) })
	return req, nil
}

// parseIdentityProvider translates the block's identityProvider object, naming a typo like any other key.
func parseIdentityProvider(sc noteScope, raw json.RawMessage, req *importRequest) (*IdentityProvider, error) {
	const where = kasIdentityProviderKey + ": "
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf(`"%s" must be a JSON object`, kasIdentityProviderKey)
	}
	if err := classifyKeys(where, sc, obj, pasteIdentityProviderKeys, nil, req); err != nil {
		return nil, err
	}
	var p pasteIdentityProvider
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%s%s", where, jsonfault.Reason(err))
	}
	return trimmedIdentityProvider(&IdentityProvider{
		Issuer: p.Issuer, ClientID: p.ClientID, Name: p.Name,
		AuthorizationEndpoint: p.AuthorizationEndpoint, TokenEndpoint: p.TokenEndpoint,
	}), nil
}

// parseSingleServer handles the one-object shape: the whole body is a server
// and its name is a field on it.
func parseSingleServer(doc map[string]json.RawMessage, raw json.RawMessage, root noteScope, req *importRequest) (*importRequest, error) {
	var named struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &named); err != nil {
		return nil, errors.New(`"name" must be a string`)
	}
	if strings.TrimSpace(named.Name) == "" {
		return nil, errors.New(`missing "name": paste an "mcpServers" block, or a single server object with a name`)
	}
	sv, err := translateServer(named.Name, 1, root.pos("name"), root, doc, raw, req)
	if err != nil {
		return nil, err
	}
	req.addServer(sv, 1)
	return req, nil
}

// Entries are translated in the block's own key order (sorted, since a JSON object has none once
// decoded) so a re-paste of the same block produces the same order.
func parseServerBlock(blockScope noteScope, block json.RawMessage, req *importRequest) (*importRequest, error) {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(block, &entries); err != nil {
		return nil, fmt.Errorf(`"%s" must be a JSON object of servers keyed by name: %w`, kasServerKey, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf(`"%s" is empty: no servers to connect`, kasServerKey)
	}
	if len(entries) > maxImportServers {
		return nil, fmt.Errorf(`"%s" names %d servers (max %d)`, kasServerKey, len(entries), maxImportServers)
	}
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		at := blockScope.pos(key)
		position := at[len(at)-1] + 1
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(entries[key], &obj); err != nil {
			return nil, fmt.Errorf("%smust be a JSON object", serverAt(position))
		}
		sv, err := translateServer(key, position, at, newNoteScope(at, entries[key]), obj, entries[key], req)
		if err != nil {
			return nil, err
		}
		req.addServer(sv, position)
	}
	return req, nil
}

// translateServer builds one record; position is its place in the paste (serverAt), namePos is where its name sits
// and sc is its object. validate is NOT called here: the store calls it on every record it takes, and running it
// twice would report the same problem in two voices.
func translateServer(rawName string, position int, namePos []int, sc noteScope, obj map[string]json.RawMessage, raw json.RawMessage, req *importRequest) (*Server, error) {
	where := serverAt(position)
	name, nameErr := importName(rawName, where, namePos, req)
	if nameErr != nil {
		return nil, nameErr
	}
	sc.server = name
	if keyErr := classifyKeys(where, sc, obj, pasteServerKeys, pasteServerIgnored, req); keyErr != nil {
		return nil, keyErr
	}
	// Classified before the decode below, and regardless of transport: the outer
	// pass only sees that `oauth` is a consumed key, so the object's own members
	// would otherwise reach json.Unmarshal's silent-drop.
	oauthScope := sc.child("oauth", obj["oauth"])
	if oauthErr := classifyOAuthKeys(where, oauthScope, obj["oauth"], req); oauthErr != nil {
		return nil, oauthErr
	}
	var spec pasteServer
	if decErr := json.Unmarshal(raw, &spec); decErr != nil {
		return nil, fmt.Errorf("%s%s", where, jsonfault.Reason(decErr))
	}
	transport, err := transportFor(&spec)
	if err != nil {
		return nil, fmt.Errorf("%s%w", where, err)
	}
	sv := &Server{
		Name:          name,
		Transport:     transport,
		Args:          spec.Args,
		DisabledTools: spec.DisabledTools,
		// A publisher block spells the flag the other way round, and marotte's
		// own default is on: a server nobody switched off is one the user just
		// asked for.
		Enabled:      spec.Disabled == nil || !*spec.Disabled,
		WaitForReady: spec.WaitForReady != nil && *spec.WaitForReady,
	}
	sv.TimeoutMS = pastedTimeout(&spec, sc, req)
	if spec.VersionNegotiation != nil {
		sv.VersionNegotiation = versionNegotiation(*spec.VersionNegotiation)
	}
	switch transport {
	case TransportStdio:
		sv.Command = strings.TrimSpace(*spec.Command)
		if sv.Env, err = decodeOrderedPairs(where+"env", obj["env"]); err != nil {
			return nil, err
		}
		sv.Prewarm = prewarmFor(&spec, sv.Command)
		noteStdioOAuthKeys(sc, obj, req)
	case transportHTTP, transportSSE:
		if err := fillRemote(sv, &spec, where, oauthScope, obj["headers"], req); err != nil {
			return nil, err
		}
	case transportRegistry:
	}
	return sv, nil
}

// secondsTimeoutBelow marks a pasted `timeout` as seconds: KAS reads it in milliseconds with no unit
// check, other clients write seconds, and no MCP connect fits in under a second.
const secondsTimeoutBelow = 1000

// pastedTimeout is KAS's precedence: `timeout`, else a `timeoutMs` of at least 1 (KAS's own
// minimum), else none. A `timeout` from 1 to below secondsTimeoutBelow is read as seconds and
// converted to milliseconds, at most maxTimeoutMS. The conversion and a `timeoutMs` not taken are noted.
func pastedTimeout(spec *pasteServer, sc noteScope, req *importRequest) int {
	switch {
	case spec.Timeout != nil:
		if spec.TimeoutMs != nil {
			req.note(sc, "timeoutMs", `Kiro uses "timeout" instead.`)
		}
		if v := *spec.Timeout; v >= 1 && v < secondsTimeoutBelow {
			ms := v * 1000
			if ms > maxTimeoutMS {
				req.note(sc, "timeout", fmt.Sprintf("Read as seconds; stored as %d, Kiro's longest timeout.", maxTimeoutMS))
				return maxTimeoutMS
			}
			req.note(sc, "timeout", fmt.Sprintf("Read as seconds and stored as %d, because Kiro reads it in milliseconds.", ms))
			return ms
		}
		return *spec.Timeout
	case spec.TimeoutMs == nil:
		return 0
	case *spec.TimeoutMs >= 1:
		return *spec.TimeoutMs
	default:
		req.note(sc, "timeoutMs", "Below 1, so Kiro uses its default timeout instead.")
		return 0
	}
}

// fillRemote sets a url server's address, headers and OAuth client from its block; oauthScope is its `oauth` object.
func fillRemote(sv *Server, spec *pasteServer, where string, oauthScope noteScope, headers json.RawMessage, req *importRequest) error {
	sv.URL = strings.TrimSpace(*spec.URL)
	var err error
	if sv.Headers, err = decodeOrderedPairs(where+"headers", headers); err != nil {
		return err
	}
	scopes := spec.OAuthScopes
	if spec.OAuth != nil {
		sv.OAuthClientID = strings.TrimSpace(spec.OAuth.ClientID)
		sv.OAuthClientMetadataURL = strings.TrimSpace(spec.OAuth.ClientMetadataURL)
		sv.OAuthRedirectURI = strings.TrimSpace(spec.OAuth.RedirectURI)
		sv.OAuthIssuer = strings.TrimSpace(spec.OAuth.Issuer)
		sv.OAuthMode = oauthMode(spec.OAuth.Mode)
		dropKeysKiroIgnores(sv, oauthScope, req)
		scopes = nestedScopes(spec, oauthScope, req)
		noteOrKeepClientSecret(sv, spec.OAuth.ClientSecret, oauthScope, req)
	}
	sv.OAuthScopes = trimmedScopes(scopes)
	return nil
}

// dropKeysKiroIgnores clears and notes what KAS lists in ignoredFields for the mode while keeping the server, so a
// block kiro-cli accepts lands instead of failing validateOAuthMode, which refuses those pairs from the form.
func dropKeysKiroIgnores(sv *Server, oauthScope noteScope, req *importRequest) {
	var under string
	switch sv.OAuthMode {
	case oauthModeEnterprise:
		under = "organization sign-in"
		if sv.OAuthIssuer != "" {
			sv.OAuthIssuer = ""
			req.note(oauthScope, "issuer", "Not stored: Kiro ignores it under "+under+".")
		}
	case oauthModeClientCredentials:
		under = "client credentials"
	default:
		return
	}
	if sv.OAuthRedirectURI != "" {
		sv.OAuthRedirectURI = ""
		req.note(oauthScope, "redirectUri", "Not stored: Kiro ignores it under "+under+".")
	}
}

// noteOrKeepClientSecret keeps a pasted secret for the hand-off, or notes why it cannot go: kiro-cli files a secret
// under the server's url and client ID.
func noteOrKeepClientSecret(sv *Server, secret string, oauthScope noteScope, req *importRequest) {
	switch {
	case strings.TrimSpace(secret) == "":
	case sv.OAuthClientID == "":
		req.note(oauthScope, "clientSecret", `Not stored: a client secret needs the "clientId" it belongs to.`)
	default:
		if req.clientSecrets == nil {
			req.clientSecrets = map[*Server]string{}
		}
		req.clientSecrets[sv] = secret
	}
}

// nestedScopes is KAS's scope precedence: the server's `oauthScopes`, else `oauth.oauthScopes`,
// else `oauth.scopes`. An explicit empty list counts as set, as KAS tests for undefined only;
// each nested list not taken is noted.
func nestedScopes(spec *pasteServer, oauthScope noteScope, req *importRequest) []string {
	winner := `"oauthScopes"`
	scopes := spec.OAuthScopes
	for _, c := range []struct {
		key  string
		list []string
	}{{keyOAuthScopes, spec.OAuth.OAuthScopes}, {"scopes", spec.OAuth.Scopes}} {
		switch {
		case c.list == nil:
		case scopes == nil:
			scopes, winner = c.list, strconv.Quote("oauth."+c.key)
		default:
			req.note(oauthScope, c.key, fmt.Sprintf("Kiro uses %s instead.", winner))
		}
	}
	return scopes
}

// noteStdioOAuthKeys reports the OAuth keys a local server's block carries, which translateServer drops.
func noteStdioOAuthKeys(sc noteScope, obj map[string]json.RawMessage, req *importRequest) {
	for _, key := range []string{"oauth", keyOAuthScopes} {
		if _, ok := obj[key]; ok {
			req.note(sc, key, "Not stored: only a server with a url signs in with OAuth.")
		}
	}
}

// transportFor infers the transport the way KAS does: from which fields are
// present. `type` is advisory — KAS accepts it and ignores it — so it decides
// only http-versus-sse for a remote server, and an unrecognised value falls
// through to http rather than failing, which is what KAS's own negotiation does.
func transportFor(spec *pasteServer) (Transport, error) {
	cmd := strings.TrimSpace(deref(spec.Command))
	remote := strings.TrimSpace(deref(spec.URL))
	switch {
	case cmd != "" && remote != "":
		return "", errors.New(`has both "command" and "url". A server is either local with a command or hosted at a url`)
	case cmd != "":
		return TransportStdio, nil
	case remote != "":
		if t, ok := supportedRemoteTypes[strings.ToLower(deref(spec.Type))]; ok {
			return t, nil
		}
		return transportHTTP, nil
	default:
		return "", errors.New(`needs either "command" (a local server) or "url" (a hosted one)`)
	}
}

// prewarmFor mirrors the npm form's default: an npx server pays an install cost
// on the first chat after a container start unless it is pre-installed, and
// nothing else is prewarm-eligible (see prewarm.ExtractNpxPackage). An explicit
// flag in the block wins.
func prewarmFor(spec *pasteServer, command string) bool {
	if spec.Prewarm != nil {
		return *spec.Prewarm
	}
	return command == "npx"
}

// importName maps a block key (or a single object's "name") onto a name the store will accept. An adjustment is
// REPORTED rather than made silently: the name becomes the agent's tool prefix, so a user whose README said one thing
// and whose tool list says another needs to be told. where names the server (serverAt); namePos is where the name
// sits in the paste.
func importName(raw, where string, namePos []int, req *importRequest) (string, error) {
	trimmed := strings.TrimSpace(raw)
	clean := sanitizeName(trimmed)
	if clean == "" {
		return "", fmt.Errorf("%sname needs at least one letter", where)
	}
	if clean != trimmed {
		req.notes = append(req.notes, importNote{
			Key: trimmed,
			Text: fmt.Sprintf("Named %q: a name starts with a letter and holds letters, digits, %q and %q.",
				clean, "_", "-"),
			pos: namePos,
		})
	}
	return clean, nil
}

// sanitizeName folds a raw name into the shared grammar (outside nameAllowedRune becomes "-",
// trimmed to open on a lead rune, capped at nameMaxLen), so a README's `@scope/pkg` installs.
// TestSanitizeNameAlwaysValid asserts validateName accepts every output.
func sanitizeName(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if nameAllowedRune(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	out := strings.TrimFunc(b.String(), func(r rune) bool { return !nameLeadRune(r) })
	// TrimFunc only strips the ends, so the leading rune is now a lead rune (or
	// the string is empty). Trailing separators went with it, which is the shape
	// the grammar wants anyway. The cap is applied last and is byte-safe: every
	// kept rune is single-byte ASCII by nameAllowedRune's construction.
	if len(out) > nameMaxLen {
		out = out[:nameMaxLen]
	}
	return out
}

// classifyOAuthKeys runs the same three-way classification over a server's
// nested `oauth` object, so a typo there is NAMED like every other one instead
// of being dropped into an empty credential. Absent or null yields nothing to
// classify; a non-object is named here rather than surfacing later as a decode
// error about the whole server.
func classifyOAuthKeys(where string, oauthScope noteScope, raw json.RawMessage, req *importRequest) error {
	if len(raw) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf(`%s"oauth" must be a JSON object`, where)
	}
	return classifyKeys(where+"oauth: ", oauthScope, obj, pasteOAuthKeys, nil, req)
}

// classifyKeys splits an object's keys into the ones the translator consumes, the ones it recognises and cannot
// store (a note in sc), and the rest, which is a typo and is named. `where` prefixes the message with the server it
// came from; it is empty at the top level.
func classifyKeys(where string, sc noteScope, obj map[string]json.RawMessage, consumed []string, ignored map[string]string, req *importRequest) error {
	if len(obj) > maxImportBlockKeys {
		return fmt.Errorf("%s%d keys (max %d)", where, len(obj), maxImportBlockKeys)
	}
	unknown := make([]string, 0, len(obj))
	for key := range obj {
		switch {
		case slices.Contains(consumed, key):
		case ignored[key] != "":
			req.note(sc, key, ignored[key])
		default:
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		// Sorted so a block with several typos names the same one every time;
		// a caller fixing them one at a time needs a stable answer.
		slices.SortFunc(unknown, func(a, b string) int { return sc.order[a] - sc.order[b] })
		return fmt.Errorf("%sunknown key at position %d%s", where, sc.order[unknown[0]]+1,
			suggestKey(unknown[0], consumed, ignored))
	}
	return nil
}

// This is what turns "comand" from a rejection into a fix.
func suggestKey(got string, consumed []string, ignored map[string]string) string {
	lower := strings.ToLower(got)
	best, bestDist := "", importSuggestDistance+1
	candidates := slices.AppendSeq(slices.Clone(consumed), maps.Keys(ignored))
	slices.Sort(candidates)
	for _, cand := range candidates {
		if d := editDistance(lower, strings.ToLower(cand)); d < bestDist {
			best, bestDist = cand, d
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", best)
}

// editDistance is Levenshtein over two short ASCII-ish keys, computed with one rolling row. Only
// ever called on JSON object keys, so the quadratic cost is bounded by maxImportBlockKeys and the
// key length cap the body limit implies.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+cost))
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// decodeOrderedPairs reads a JSON record into ordered KeyPairs (nil when absent), stringifying
// scalars and naming an object, array or null as a mistake. The count is bounded here: an env
// object at the 1 MiB body cap decoded to 174,762 pairs and 39.4 MB before reaching the store's
// limit (go1.27.0).
func decodeOrderedPairs(field string, raw json.RawMessage) ([]keyPair, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%s: %s", field, jsonfault.Reason(err))
	}
	if tok != json.Delim('{') {
		return nil, fmt.Errorf("%s must be a JSON object of name/value pairs", field)
	}
	var out []keyPair
	for n := 1; dec.More(); n++ {
		if len(out) >= maxImportBlockKeys {
			return nil, fmt.Errorf("%s: more than %d entries", field, maxImportBlockKeys)
		}
		keyTok, kErr := dec.Token()
		if kErr != nil {
			return nil, fmt.Errorf("%s: %s", field, jsonfault.Reason(kErr))
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("%s: non-string key", field)
		}
		var val any
		if vErr := dec.Decode(&val); vErr != nil {
			return nil, fmt.Errorf("%s entry %d: %s", field, n, jsonfault.Reason(vErr))
		}
		text, ok := scalarString(val)
		if !ok {
			return nil, fmt.Errorf("%s entry %d: value must be a string, number or boolean", field, n)
		}
		out = append(out, keyPair{Name: key, Value: text})
	}
	return out, nil
}

// The bool reports whether the value was a scalar at all.
func scalarString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case json.Number:
		return t.String(), true
	case bool:
		if t {
			return "true", true
		}
		return "false", true
	default:
		return "", false
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// serverAt names a pasted server by its one-based position among its block's servers, never by its name: a paste is
// untrusted text, and a name may be a token pasted in the wrong place.
func serverAt(position int) string {
	return fmt.Sprintf("server %d: ", position)
}
