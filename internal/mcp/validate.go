package mcp

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/core/urlform"
)

// Package-level errors. All HTTP handlers map these to 4xx responses;
// anything else is a 500. errPersist wraps the underlying filesystem
// error from SaveJSON's temp+rename so writeErr can route mutator
// failures to 500 with a generic body (no filesystem path leaked to
// the browser) while the full error still shows up in slog.
var (
	errNotFound     = errors.New("server not found")
	errNameConflict = errors.New("server name already exists")
	errPersist      = errors.New("persist failed")

	// ErrPersistMarshal and ErrPersistWrite sub-classify errPersist (errors.Is still matches it), so
	// the HTTP layer logs a marshal bug and a transient write failure at different levels.
	errPersistMarshal = fmt.Errorf("%w: marshal", errPersist)
	errPersistWrite   = fmt.Errorf("%w: write", errPersist)
)

// errRecordTooLarge refuses a save whose record or KAS file would be over the cap the next boot reads it with.
var errRecordTooLarge = fmt.Errorf("the MCP configuration would be larger than %d MiB; remove a server or shorten its values", recordMaxBytes>>20)

// errRecordHeld is the parent of every refusal while load left the record unread in place (Store.recordHeld).
var errRecordHeld = errors.New("MCP changes are refused")

var (
	errRecordOversized = fmt.Errorf("%w: mcp.json is larger than %d MiB, so marotte left it and the agent's MCP file as they are; shrink it by hand and restart marotte", errRecordHeld, recordMaxBytes>>20)
	errRecordUnread    = fmt.Errorf("%w: mcp.json could not be read, so marotte left it and the agent's MCP file as they are; fix its permissions and restart marotte", errRecordHeld)
	errRecordUnmoved   = fmt.Errorf("%w: mcp.json could not be parsed or moved aside, so marotte left it and the agent's MCP file as they are; fix or remove it and restart marotte", errRecordHeld)
)

// nameMaxLen is the byte bound on a server name.
//
// The name becomes the agent's tool prefix (mcp_<name>_<tool>), so the bound is
// a property of that namespace rather than of any one admission door — which is
// why it is exported beside the validator instead of appearing as a literal in
// each caller.
const nameMaxLen = 64

// nameLeadRune reports whether r may open a name. Deliberately ASCII-only: the
// name becomes the agent's tool prefix, and a non-ASCII prefix is not something
// the tool namespace accepts.
//
// This and nameAllowedRune are the ONLY executable statement of the charset in the
// package: a second copy (a regexp, a hard-coded grammar string) drifts from it.
func nameLeadRune(r rune) bool {
	return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
}

// nameAllowedRune reports whether r may appear anywhere in a name (position 2
// onward). The leading position is narrower — see nameLeadRune.
func nameAllowedRune(r rune) bool {
	return nameLeadRune(r) || r >= '0' && r <= '9' || r == '_' || r == '-'
}

// nameGrammar is prose built from nameMaxLen, so it cannot drift into a second grammar restating
// the charset or the bound.
func nameGrammar() string {
	return "a letter, then letters, digits, underscores or hyphens, up to " +
		strconv.Itoa(nameMaxLen) + " characters"
}

// validateName is the ONE admission rule for a server name, implemented
// directly from the rune predicates and the length constant.
//
// Three doors reach a name and they must agree: Validate, parseServerID,
// and paste.go's sanitizeName (which REPAIRS rather than rejects). All
// three read the same two predicates, so agreement is structural.
func validateName(name string) error {
	if err := checkName(name); err != nil {
		return &fieldError{Field: fieldName, Msg: err.Error()}
	}
	return nil
}

// checkName is the rule itself, returning a plain error so the attribution wrapper
// above is the only place that knows about form fields.
func checkName(name string) error {
	if name == "" {
		return fmt.Errorf("name must be %s", nameGrammar())
	}
	if len(name) > nameMaxLen {
		return fmt.Errorf("name too long: %d bytes (max %d)", len(name), nameMaxLen)
	}
	for i, r := range name {
		ok := nameAllowedRune(r)
		if i == 0 {
			ok = nameLeadRune(r)
		}
		if !ok {
			return fmt.Errorf("name must be %s", nameGrammar())
		}
	}
	return nil
}

// Permissive enough for both (env disallows "-", headers disallow "_" on paper; in practice both
// fly everywhere and we let the server/ kiro-cli be the final judge).
var keyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,127}$`)

// Length caps on user-supplied fields. These are defense-in-depth
// bounds: httpserver.MaxJSONBody caps the whole PUT payload, but a single
// 500 KB env value still slows every masked read and bloats mcp.json.
// Values are generous enough to accept any realistic MCP config.
const (
	commandMax       = 512
	urlMax           = 2048
	argMax           = 4096
	maxArgs          = 64
	envValueMax      = 32 * 1024 // 32 KiB
	maxEnvEntries    = 64
	headerValueMax   = 8 * 1024 // 8 KiB
	maxHeaderEntries = 32
	disabledToolMax  = 128
	maxDisabledTools = 256
	// Real-world client IDs are typically 20–80 chars (UUID-ish or app-id-ish); 256 leaves headroom
	// and rejects clearly-malformed input.
	oauthClientIDMax = 256
	oauthScopeMax    = 256
	maxOAuthScopes   = 32
	// oauthRedirectMinPort is the OAuth relay's own floor (agent relayMinPort):
	// a privileged pin installs, then fails at the relay's paste-back step.
	oauthRedirectMinPort = 1024
)

// oauthRedirectHosts are the loopback hosts KAS serves its OAuth callback on.
var oauthRedirectHosts = []string{"localhost", loopbackIPv4}

// Adding a new transport requires only a map entry, not a control-flow change. The init() below
// validates that every known transport has a registered validator, preventing nil-call panics.
// transportSSE shares validateRemote with transportHTTP: both are remote transports whose wire
// shape is url + headers (+ optional oauth), differing only in the ACP `type` discriminator emitted
// at export time.
var transportValidators = map[Transport]func(*Server) error{
	TransportStdio:    validateStdio,
	transportHTTP:     validateRemote,
	transportSSE:      validateRemote,
	transportRegistry: validateRegistry,
}

func init() {
	for _, t := range []Transport{TransportStdio, transportHTTP, transportSSE, transportRegistry} {
		if _, ok := transportValidators[t]; !ok {
			panic("mcp: no validator registered for transport " + string(t))
		}
	}
}

// Wire field names, used for error attribution.
//
// Named rather than spelled at each site because a field name is a CONTRACT with
// the form: the client's field-to-input map keys on exactly these strings, so a
// typo here does not fail a build, it silently stops one input being marked.
const (
	fieldName          = "name"
	fieldTransport     = "transport"
	fieldCommand       = "command"
	fieldArgs          = "args"
	fieldURL           = "url"
	fieldEnvPairs      = "env"
	fieldHeaderPairs   = "headers"
	fieldDisabledTools = "disabled_tools"
	fieldTimeoutMS     = "timeout_ms"
	fieldOAuthClientID = "oauth_client_id"

	fieldOAuthClientMetadataURL = "oauth_client_metadata_url"
	fieldOAuthRedirectURI       = "oauth_redirect_uri"
	fieldOAuthIssuer            = "oauth_issuer"
	fieldOAuthMode              = "oauth_mode"
	fieldOAuthScopes            = "oauth_scopes"
	fieldVersionNegotiation     = "version_negotiation"

	fieldIDPIssuer                = "identity_provider.issuer"
	fieldIDPClientID              = "identity_provider.client_id"
	fieldIDPName                  = "identity_provider.name"
	fieldIDPAuthorizationEndpoint = "identity_provider.authorization_endpoint"
	fieldIDPTokenEndpoint         = "identity_provider.token_endpoint"
)

// fieldError is one validation failure, attributed to the wire field it
// came from. Msg is unchanged from what the check always said — an
// indexed message like `headers[1]: duplicate name "X"` keeps its
// index.
type fieldError struct {
	Field string `json:"field"`
	Msg   string `json:"message"`
}

func (e *fieldError) Error() string { return e.Msg }

// maxFieldErrors bounds one response's error list: accumulation turns a
// per-entry check into a per-entry ALLOCATION, so a paste naming
// thousands of bad tool names would otherwise build thousands of
// messages.
const maxFieldErrors = 32

// fieldErrs accumulates independent validation failures.
//
// Two verbs, and the difference is the whole point. addf() attributes a LEAF
// check to its field. merge() splices an error that is already attributed —
// including a joined one from a sub-validator — so nesting keeps every inner
// field instead of collapsing the group under one outer name.
type fieldErrs struct {
	errs []error
}

func (c *fieldErrs) addf(field, format string, args ...any) {
	if len(c.errs) >= maxFieldErrors {
		return
	}
	c.errs = append(c.errs, &fieldError{Field: field, Msg: fmt.Sprintf(format, args...)})
}

func (c *fieldErrs) merge(err error) {
	if err == nil || len(c.errs) >= maxFieldErrors {
		return
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			c.merge(e)
		}
		return
	}
	c.errs = append(c.errs, err)
}

func (c *fieldErrs) any() bool { return len(c.errs) > 0 }

// join returns the accumulated failures as one error, or nil.
//
// errors.Join is the idiomatic fit and needs no dependency: its Error() is the
// newline-joined messages (so every existing substring assertion still matches)
// and errors.Is/As walk into it (so the sentinels the HTTP layer routes on keep
// working through a wrap).
func (c *fieldErrs) join() error { return errors.Join(c.errs...) }

// fieldErrors flattens an error tree into the field failures it carries,
// for a caller that wants to mark inputs rather than print a paragraph.
//
// It walks BOTH wrap shapes: errors.Join's Unwrap() []error, and
// fmt.Errorf("%w")'s Unwrap() error.
func fieldErrors(err error) []fieldError {
	var out []fieldError
	var walk func(error)
	walk = func(e error) {
		if e == nil || len(out) >= maxFieldErrors {
			return
		}
		// The concrete type, deliberately, and not errors.As: As descends the
		// whole tree and would return the FIRST fieldError under a join, so the
		// walk below would never run and a three-field failure would report one.
		// A fieldError wraps nothing, so this branch terminates.
		if fe, ok := e.(*fieldError); ok {
			out = append(out, *fe)
			return
		}
		switch u := e.(type) {
		case interface{ Unwrap() []error }:
			for _, inner := range u.Unwrap() {
				walk(inner)
			}
		case interface{ Unwrap() error }:
			walk(u.Unwrap())
		}
	}
	walk(err)
	return out
}

// validate checks a fully-populated Server record before every create or update persists, the
// single source of truth. It ACCUMULATES problems, short-circuiting only on an unknown transport,
// whose per-transport check cannot run.
func validate(s *Server) error {
	var errs fieldErrs
	errs.merge(validateName(s.Name))
	errs.merge(validateTransportChain(s))
	errs.merge(validateToolNames(fieldDisabledTools, s.DisabledTools))
	if s.TimeoutMS < 0 || s.TimeoutMS > maxTimeoutMS {
		errs.addf(fieldTimeoutMS, "timeout_ms must be between 0 and %d", maxTimeoutMS)
	}
	if !s.VersionNegotiation.valid() {
		errs.addf(fieldVersionNegotiation, "version_negotiation must be %q or %q",
			versionNegotiationAuto, versionNegotiationLegacy)
	}
	return errs.join()
}

// KAS clamps a larger timeout silently, so a value past it would be stored as one number and
// enforced as another.
const maxTimeoutMS = 600_000

// validateTransportChain is the dependent run: each step's input is the previous
// step's verdict, so a failure ends the chain instead of joining a list.
func validateTransportChain(s *Server) error {
	if s.Transport == "" {
		return &fieldError{Field: fieldTransport, Msg: "transport required"}
	}
	if !s.Transport.valid() {
		return &fieldError{Field: fieldTransport, Msg: "unknown transport"}
	}
	fn, ok := transportValidators[s.Transport]
	if !ok {
		// Unreachable: init() panics on a known transport with no validator, and Valid refused the
		// rest. Not accumulated, since it describes a state the process cannot reach.
		return &fieldError{
			Field: fieldTransport,
			Msg:   "no validator registered for this transport",
		}
	}
	return fn(s)
}

// hasCtl reports whether s contains any C0 control character
// (U+0000..U+001F) or DEL (U+007F). Intentionally rejects \t — RFC 7230
// forbids non-VCHAR/SP/HTAB in header values, so this errs strict. The
// byte-wise scan is correct: every byte of a UTF-8 continuation is >
// 0x7F, so multi-byte runes can never trigger a false positive.
func hasCtl(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c < 0x20 || c == 0x7F {
			return true
		}
	}
	return false
}

// validateToolNames enforces the shared shape rules for a list of MCP
// tool names (disabled_tools): bounded count, no control
// characters, per-entry length cap. field names the list in errors.
//
// The count cap and the per-entry checks are independent, and so is each entry
// from the next, so all of them accumulate. Within one entry the two checks are
// independent too — a name can be both control-bearing and oversize, and saying
// so once per problem is the point.
func validateToolNames(field string, tools []string) error {
	var errs fieldErrs
	if len(tools) > maxDisabledTools {
		errs.addf(field, "%s: too many entries (%d, max %d)",
			field, len(tools), maxDisabledTools)
	}
	for i, t := range tools {
		if hasCtl(t) {
			errs.addf(field, "%s entry %d: control character", field, i+1)
		}
		if len(t) > disabledToolMax {
			errs.addf(field, "%s entry %d: too long (%d bytes, max %d)",
				field, i+1, len(t), disabledToolMax)
		}
	}
	return errs.join()
}

func validateStdio(s *Server) error {
	var errs fieldErrs
	errs.merge(validateCommand(s.Command))
	// One error per present field: the checks are independent, and attribution exists to mark
	// every wrong input, not one of them.
	if s.URL != "" {
		errs.addf(fieldURL, "stdio transport cannot have url")
	}
	if len(s.Headers) > 0 {
		errs.addf(fieldHeaderPairs, "stdio transport cannot have headers")
	}
	if s.OAuthClientID != "" {
		errs.addf(fieldOAuthClientID, "stdio transport cannot have oauth_client_id")
	}
	if s.OAuthClientMetadataURL != "" {
		errs.addf(fieldOAuthClientMetadataURL, "stdio transport cannot have oauth_client_metadata_url")
	}
	if s.OAuthRedirectURI != "" {
		errs.addf(fieldOAuthRedirectURI, "stdio transport cannot have oauth_redirect_uri")
	}
	if s.OAuthIssuer != "" {
		errs.addf(fieldOAuthIssuer, "stdio transport cannot have oauth_issuer")
	}
	if s.OAuthMode != "" {
		errs.addf(fieldOAuthMode, "stdio transport cannot have oauth_mode")
	}
	if len(s.OAuthScopes) > 0 {
		errs.addf(fieldOAuthScopes, "stdio transport cannot have oauth_scopes")
	}
	errs.merge(validateArgs(s.Args))
	errs.merge(validateKeyPairs(fieldEnvPairs, s.Env, maxEnvEntries, envValueMax, false))
	return errs.join()
}

// validateCommand is a DEPENDENT chain within one field: "command required"
// precedes the control-character and length checks on the same value, because
// those two have nothing to say about a value that is not there.
func validateCommand(command string) error {
	if strings.TrimSpace(command) == "" {
		return &fieldError{Field: fieldCommand, Msg: "command required for stdio transport"}
	}
	var errs fieldErrs
	if hasCtl(command) {
		errs.addf(fieldCommand, "command contains a control character")
	}
	if len(command) > commandMax {
		errs.addf(fieldCommand, "command too long: %d bytes (max %d)", len(command), commandMax)
	}
	return errs.join()
}

// validateArgs accumulates the count cap and every per-entry failure: one arg
// being wrong says nothing about the next.
func validateArgs(args []string) error {
	var errs fieldErrs
	if len(args) > maxArgs {
		errs.addf(fieldArgs, "args: too many entries (%d, max %d)", len(args), maxArgs)
	}
	for i, a := range args {
		if hasCtl(a) {
			errs.addf(fieldArgs, "args entry %d contains a control character", i+1)
		}
		if len(a) > argMax {
			errs.addf(fieldArgs, "args entry %d too long: %d bytes (max %d)", i+1, len(a), argMax)
		}
	}
	return errs.join()
}

// validateRegistry refuses the command and url the catalog supplies and the
// oauth overrides this store does not offer; env and headers are the user's
// overrides, held to the stdio env and remote header rules.
func validateRegistry(s *Server) error {
	var errs fieldErrs
	for _, f := range []struct {
		field string
		set   bool
	}{
		{fieldCommand, s.Command != ""},
		{fieldArgs, len(s.Args) > 0},
		{fieldURL, s.URL != ""},
	} {
		if f.set {
			errs.addf(f.field, "a registry server cannot have %s: the organization's catalog supplies it", f.field)
		}
	}
	for _, f := range []struct {
		field string
		set   bool
	}{
		{fieldOAuthClientID, s.OAuthClientID != ""},
		{fieldOAuthClientMetadataURL, s.OAuthClientMetadataURL != ""},
		{fieldOAuthRedirectURI, s.OAuthRedirectURI != ""},
		{fieldOAuthIssuer, s.OAuthIssuer != ""},
		{fieldOAuthMode, s.OAuthMode != ""},
		{fieldOAuthScopes, len(s.OAuthScopes) > 0},
	} {
		if f.set {
			errs.addf(f.field, "a registry server cannot have %s: sign-in overrides are not offered for registry servers", f.field)
		}
	}
	errs.merge(validateKeyPairs(fieldEnvPairs, s.Env, maxEnvEntries, envValueMax, false))
	errs.merge(validateKeyPairs(fieldHeaderPairs, s.Headers, maxHeaderEntries, headerValueMax, true))
	return errs.join()
}

func validateRemote(s *Server) error {
	var errs fieldErrs
	// One attribution per field, as in validateStdio: a pasted stdio block switched to remote
	// hits all three.
	if s.Command != "" {
		errs.addf(fieldCommand, "remote transport cannot have command")
	}
	if len(s.Args) > 0 {
		errs.addf(fieldArgs, "remote transport cannot have args")
	}
	if len(s.Env) > 0 {
		errs.addf(fieldEnvPairs, "remote transport cannot have env")
	}
	errs.merge(validateRemoteURL(s.URL))
	errs.merge(validateOAuthField(fieldOAuthClientID, s.OAuthClientID, oauthClientIDMax))
	errs.merge(validateOAuthMetadataURL(s.OAuthClientMetadataURL))
	errs.merge(validateOAuthRedirectURI(s.OAuthRedirectURI))
	errs.merge(validateIssuerURL(fieldOAuthIssuer, fieldOAuthIssuer, s.OAuthIssuer))
	errs.merge(validateOAuthMode(s))
	errs.merge(validateOAuthScopes(s.OAuthScopes))
	errs.merge(validateKeyPairs(fieldHeaderPairs, s.Headers, maxHeaderEntries, headerValueMax, true))
	return errs.join()
}

// The length and control-char checks are independent of each other and accumulate; everything after
// them is SEQUENTIAL by necessity — url.Parse has to succeed before Scheme, Host and User can be
// read, and a control character makes Parse fail with a message about syntax rather than about the
// character. Plain http to a non-loopback host mirrors KAS's insecure-url refusal: KAS refuses to
// start that server, so it is refused here, naming the field.
func validateRemoteURL(raw string) error {
	var errs fieldErrs
	if len(raw) > urlMax {
		errs.addf(fieldURL, "url too long: %d bytes (max %d)", len(raw), urlMax)
	}
	if hasCtl(raw) {
		errs.addf(fieldURL, "url contains a control character")
	}
	if errs.any() {
		return errs.join()
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return &fieldError{
			Field: fieldURL,
			Msg:   "url must be an absolute http(s) URL",
		}
	}
	if u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS {
		return &fieldError{
			Field: fieldURL,
			Msg:   "url scheme must be http or https",
		}
	}
	if err := refuseUserinfo(fieldURL, "url", u); err != nil {
		return err
	}
	if u.Scheme == schemeHTTP && !kasLoopbackHost(u.Hostname()) {
		return &fieldError{
			Field: fieldURL,
			Msg:   "url must use https, or http to localhost, 127.0.0.1 or [::1]",
		}
	}
	return nil
}

// validateOAuthMetadataURL mirrors KAS's check on clientMetadataUrl (an https
// URL with a non-root path): a value KAS rejects drops the server from its
// config with no status, so it is refused here, naming the field.
func validateOAuthMetadataURL(raw string) error {
	if raw == "" {
		return nil
	}
	if err := validateOAuthField(fieldOAuthClientMetadataURL, raw, urlMax); err != nil {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != schemeHTTPS || u.Host == "" || u.Path == "" || u.Path == "/" {
		return &fieldError{
			Field: fieldOAuthClientMetadataURL,
			Msg:   "oauth_client_metadata_url must be an https URL with a path",
		}
	}
	return refuseUserinfo(fieldOAuthClientMetadataURL, fieldOAuthClientMetadataURL, u)
}

// refuseUserinfo is the one userinfo rule for every server and provider URL: a credential there would sit outside the
// secret masking every served view applies to headers, variables and query values. The refusal names no part of it.
func refuseUserinfo(field, label string, u *url.URL) error {
	if u.User == nil {
		return nil
	}
	return &fieldError{Field: field, Msg: label + " must not contain a user name or password: put a credential in a header"}
}

// schemeHTTP is the plain-HTTP URL scheme, which shares its spelling with
// transportHTTP but is a different vocabulary.
const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// loopbackIPv4 is the IPv4 loopback host KAS accepts beside localhost.
const loopbackIPv4 = "127.0.0.1"

// kasLoopbackHost reports the hosts KAS's isHttpsOrLocalhost lets plain http reach: localhost, 127.0.0.1, or any
// spelling of the IPv6 loopback, which WHATWG canonicalises to [::1]. A zoned or IPv4-mapped address is refused, as
// in KAS. A non-canonical IPv4 spelling (127.1) is refused too, though KAS's WHATWG parser reads it as 127.0.0.1.
func kasLoopbackHost(host string) bool {
	if urlform.EqualASCIIFold(host, "localhost") || host == loopbackIPv4 {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr == netip.IPv6Loopback()
}

// validateOAuthRedirectURI mirrors KAS's three accepted redirectUri forms
// ("host:port", ":port", or an http URL with no query or fragment) on a
// loopback host, with the relay's port floor on top of KAS's 1-65535.
func validateOAuthRedirectURI(raw string) error {
	if raw == "" {
		return nil
	}
	if err := validateOAuthField(fieldOAuthRedirectURI, raw, urlMax); err != nil {
		return err
	}
	host, port, msg := splitOAuthRedirectURI(strings.TrimSpace(raw))
	switch {
	case msg != "":
	case !slices.Contains(oauthRedirectHosts, host):
		msg = "host must be localhost or 127.0.0.1"
	case port == "":
		msg = `needs a port, for example "localhost:7778"`
	default:
		n, err := strconv.Atoi(port)
		if err != nil || strings.Trim(port, "0123456789") != "" || len(port) > 5 || n < oauthRedirectMinPort || n > 65535 {
			msg = fmt.Sprintf("port must be a number between %d and 65535", oauthRedirectMinPort)
		}
	}
	if msg != "" {
		return &fieldError{Field: fieldOAuthRedirectURI, Msg: "oauth_redirect_uri " + msg}
	}
	return nil
}

// A non-empty msg is the refusal. A ":port" form keeps the loopback default host.
func splitOAuthRedirectURI(v string) (host, port, msg string) {
	const shape = `must be "host:port", ":port", or an http URL`
	switch {
	case strings.Contains(v, "://"):
		u, err := url.Parse(v)
		switch {
		case err != nil:
			return "", "", shape
		case u.Scheme != schemeHTTP:
			return "", "", "must use http: the loopback callback is served over plain HTTP"
		case u.RawQuery != "" || u.Fragment != "" || u.ForceQuery:
			return "", "", "cannot carry a query string or fragment"
		case u.User != nil:
			return "", "", "must not contain a user name or password"
		}
		return urlform.FoldHostASCII(u.Hostname()), u.Port(), ""
	case strings.HasPrefix(v, ":"):
		return loopbackIPv4, v[1:], ""
	}
	h, p, ok := strings.Cut(v, ":")
	if !ok || h == "" || strings.ContainsAny(h, " /@") {
		return "", "", shape
	}
	return h, p, ""
}

// validateOAuthMode mirrors KAS's mode rules: the enum, client-credentials needing a client ID and an issuer, and
// the pairs KAS ignores (reports in the server's ignoredFields): a redirect URI beside enterprise or
// client-credentials, an issuer beside enterprise. auto keeps a redirect URI, since its browser fallback uses it.
func validateOAuthMode(s *Server) error {
	if !s.OAuthMode.valid() {
		return &fieldError{
			Field: fieldOAuthMode,
			Msg: fmt.Sprintf("oauth_mode must be %q, %q, %q or %q",
				oauthModeBrowser, oauthModeEnterprise, oauthModeAuto, oauthModeClientCredentials),
		}
	}
	var errs fieldErrs
	switch s.OAuthMode {
	case oauthModeEnterprise:
		if s.OAuthRedirectURI != "" {
			errs.addf(fieldOAuthRedirectURI, "oauth_redirect_uri cannot be set with oauth_mode enterprise: the server then signs in through the organization provider, which does not use it")
		}
		if s.OAuthIssuer != "" {
			errs.addf(fieldOAuthIssuer, "oauth_issuer cannot be set with oauth_mode enterprise: the server then signs in through the organization provider, which does not use it")
		}
	case oauthModeClientCredentials:
		if s.OAuthClientID == "" {
			errs.addf(fieldOAuthClientID, "oauth_client_id required with oauth_mode client-credentials")
		}
		if s.OAuthIssuer == "" {
			errs.addf(fieldOAuthIssuer, "oauth_issuer required with oauth_mode client-credentials")
		}
		if s.OAuthRedirectURI != "" {
			errs.addf(fieldOAuthRedirectURI, "oauth_redirect_uri cannot be set with oauth_mode client-credentials: no browser sign-in runs, so nothing uses it")
		}
	case oauthModeBrowser, oauthModeAuto:
	}
	return errs.join()
}

// validateOAuthScopes holds each entry to an RFC 6749 section 3.3 scope-token (1*( %x21 / %x23-5B / %x5D-7E )),
// stricter than KAS's any-string list because KAS joins the entries with a space: an inner space would silently
// become two scopes.
func validateOAuthScopes(scopes []string) error {
	var errs fieldErrs
	if len(scopes) > maxOAuthScopes {
		errs.addf(fieldOAuthScopes, "oauth_scopes: too many entries (%d, max %d)", len(scopes), maxOAuthScopes)
	}
	seen := make(map[string]int, len(scopes))
	for i, sc := range scopes {
		switch {
		case sc == "":
			errs.addf(fieldOAuthScopes, "oauth_scopes entry %d is empty", i+1)
		case len(sc) > oauthScopeMax:
			errs.addf(fieldOAuthScopes, "oauth_scopes entry %d too long: %d bytes (max %d)", i+1, len(sc), oauthScopeMax)
		case strings.IndexFunc(sc, func(r rune) bool { return r < 0x21 || r > 0x7E || r == '"' || r == '\\' }) >= 0:
			errs.addf(fieldOAuthScopes, "oauth_scopes entry %d must be one scope: printable ASCII with no space, quote or backslash", i+1)
		}
		if first, dup := seen[sc]; dup {
			errs.addf(fieldOAuthScopes, "oauth_scopes entry %d repeats entry %d", i+1, first)
		} else {
			seen[sc] = i + 1
		}
	}
	return errs.join()
}

// validateOAuthField enforces the shared length cap and control-character
// rule for the optional oauth members. An empty value is allowed.
func validateOAuthField(field, value string, maxLen int) error {
	if value == "" {
		return nil
	}
	var errs fieldErrs
	if len(value) > maxLen {
		errs.addf(field, "%s too long: %d bytes (max %d)", field, len(value), maxLen)
	}
	if hasCtl(value) {
		errs.addf(field, "%s contains a control character", field)
	}
	return errs.join()
}

// validateKeyPairs enforces the shared shape rules for env entries and
// HTTP header entries: bounded entry count, regex-valid names, unique
// names (case-insensitive for headers, case-sensitive for env), control-
// character-free values, and a length cap per value. Error messages
// follow the "<kind>[i]: ..." format both call sites relied on, so the
// existing validate_test.go assertions continue to match substring-
// wise. See validateStdio / validateRemote for the call sites.
func validateKeyPairs(kind string, pairs []keyPair, maxEntries, maxValue int, caseInsensitiveDedup bool) error {
	var errs fieldErrs
	if len(pairs) > maxEntries {
		errs.addf(kind, "%s: too many entries (%d, max %d)",
			kind, len(pairs), maxEntries)
	}
	seen := make(map[string]int, len(pairs))
	for i, kv := range pairs {
		// Every check accumulates per index, the duplicate check included. A bad name still lands
		// in `seen` under its own spelling, so a repeated bad name reports both problems.
		if !keyRe.MatchString(kv.Name) {
			errs.addf(kind, "%s entry %d: bad name", kind, i+1)
		}
		key := kv.Name
		if caseInsensitiveDedup {
			key = strings.ToLower(kv.Name)
		}
		if first, dup := seen[key]; dup {
			errs.addf(kind, "%s entry %d: duplicate name, repeating entry %d", kind, i+1, first)
		} else {
			seen[key] = i + 1
		}
		if hasCtl(kv.Value) {
			errs.addf(kind, "%s entry %d: value contains a control character", kind, i+1)
		}
		if len(kv.Value) > maxValue {
			errs.addf(kind, "%s entry %d: value too long (%d bytes, max %d)",
				kind, i+1, len(kv.Value), maxValue)
		}
	}
	return errs.join()
}

// idpNameMax bounds the provider's display name, which the card and every organization row show.
const idpNameMax = 128

// validateIdentityProvider mirrors KAS's parse of the identityProvider member (issuer, a non-empty clientId, each
// URL https or on a loopback host), so a saved provider never reaches KAS as invalid-config. It accumulates.
func validateIdentityProvider(p *IdentityProvider) error {
	var errs fieldErrs
	if p.Issuer == "" {
		errs.addf(fieldIDPIssuer, "issuer required")
	} else {
		errs.merge(validateIssuerURL(fieldIDPIssuer, "issuer", p.Issuer))
	}
	if p.ClientID == "" {
		errs.addf(fieldIDPClientID, "client_id required")
	} else {
		errs.merge(validateOAuthField(fieldIDPClientID, p.ClientID, oauthClientIDMax))
	}
	errs.merge(validateOAuthField(fieldIDPName, p.Name, idpNameMax))
	errs.merge(validateIDPURL(fieldIDPAuthorizationEndpoint, "authorization_endpoint", p.AuthorizationEndpoint))
	errs.merge(validateIDPURL(fieldIDPTokenEndpoint, "token_endpoint", p.TokenEndpoint))
	return errs.join()
}

// validateIssuerURL is validateIDPURL plus RFC 8414 section 2's rule that an issuer has no query or fragment, which
// would never match the issuer its discovery document names.
func validateIssuerURL(field, label, raw string) error {
	if err := validateIDPURL(field, label, raw); err != nil {
		return err
	}
	if strings.ContainsAny(raw, "?#") {
		return &fieldError{Field: field, Msg: label + " must not contain a query or fragment"}
	}
	return nil
}

// validateIDPURL accepts an empty value; else an absolute https URL, or http on localhost, 127.0.0.1 or [::1]
// (kasLoopbackHost, which refuses a non-canonical IPv4 spelling KAS accepts), with no userinfo and any port in
// 1-65535.
func validateIDPURL(field, label, raw string) error {
	if raw == "" {
		return nil
	}
	if err := validateOAuthField(field, raw, urlMax); err != nil {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return &fieldError{Field: field, Msg: label + " must be an absolute https URL"}
	}
	if err := refuseUserinfo(field, label, u); err != nil {
		return err
	}
	switch {
	case !validPort(u.Port()):
		return &fieldError{Field: field, Msg: label + " port must be a number between 1 and 65535"}
	case u.Scheme == schemeHTTPS:
		return nil
	case u.Scheme == schemeHTTP && kasLoopbackHost(u.Hostname()):
		return nil
	}
	return &fieldError{Field: field, Msg: label + " must use https, or http on localhost, 127.0.0.1 or [::1]"}
}

// validPort accepts an absent port or one in 1-65535; url.Parse checks only that a port is digits.
func validPort(port string) bool {
	if port == "" {
		return true
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}
