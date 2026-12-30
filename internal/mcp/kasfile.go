package mcp

// marotte RENDERS KAS's own MCP config file from its store and sends nothing
// inline: the file hot-reloads and keeps the `oauth`, `cwd` and `timeout` fields
// the inline path drops, and KAS merges `client > file-based`, so any inline entry
// would shadow the file. marotte owns three top-level keys: `mcpServers` and
// `identityProvider`, rendered from the store, and `powers.mcpServers`, which
// WritePowersServers renders; each writer replaces only its own. `env`/`headers` are records on the
// wire, so the store keeps the ordered form, and `type` is emitted only for a
// registry entry, since KAS infers every other transport from the fields present.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/userjson"
	"github.com/cplieger/marotte/internal/workspace"
)

// kasServerKey is the top-level key marotte owns in KAS's config file.
const kasServerKey = "mcpServers"

// kasIdentityProviderKey is the top-level key KAS reads the organization identity provider from, which marotte owns
// like kasServerKey: a provider written by hand or by `kiro-cli mcp idp setup` is reverted.
const kasIdentityProviderKey = "identityProvider"

// kasPowersKey is the top-level key KAS READS for installed legacy Powers'
// servers (`powers.mcpServers`); KAS never writes it. WritePowersServers owns it,
// and writeKASConfig preserves it verbatim.
const kasPowersKey = "powers"

// The file is a handful of server declarations; a larger one is refused, neither merged into nor overwritten.
const kasFileMaxBytes = 4 << 20

// kasServer is one entry of KAS's `mcpServers` map, matching its
// McpServerWireSchema. Only the fields marotte has a value for are
// emitted: every one is `omitempty`, because an explicit null or zero is
// a different declaration than an absent field.
//
// Deliberately absent: `cwd` (no field for it, and HealKASConfig reverts a hand-added one).
type kasServer struct {
	// Type is emitted for a registry entry only, where it is the declaration.
	Type               string            `json:"type,omitempty"`
	Command            string            `json:"command,omitempty"`
	Args               []string          `json:"args,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	URL                string            `json:"url,omitempty"`
	VersionNegotiation string            `json:"versionNegotiation,omitempty"`
	Headers            map[string]string `json:"headers,omitempty"`
	OAuth              *kasOAuth         `json:"oauth,omitempty"`
	OAuthScopes        []string          `json:"oauthScopes,omitempty"`
	DisabledTools      []string          `json:"disabledTools,omitempty"`
	// Timeout is milliseconds, and it is both KAS's connect timeout and the
	// budget a waitForReady server gets inside a prompt. Zero is KAS's default.
	Timeout int `json:"timeout,omitempty"`
	// WaitForReady makes KAS hold a prompt until this server's connection
	// attempt settles; a server still connecting past Timeout fails the turn.
	WaitForReady bool `json:"waitForReady,omitempty"`
	// Disabled keeps a switched-off server IN the file rather than omitting it.
	// KAS then reports it with status "disabled" instead of not knowing about it,
	// which is the difference between "off" and "gone" in the UI.
	Disabled bool `json:"disabled,omitempty"`
}

// kasOAuth is KAS's oauth schema; kascap's TestMCPFileSchemaOAuthKeysMatchRender holds it to the bundle's keys.
type kasOAuth struct {
	ClientID          string `json:"clientId,omitempty"`
	RedirectURI       string `json:"redirectUri,omitempty"`
	ClientMetadataURL string `json:"clientMetadataUrl,omitempty"`
	Mode              string `json:"mode,omitempty"`
	Issuer            string `json:"issuer,omitempty"`
}

// kasIdentityProvider is KAS's identityProvider schema. Each optional member is omitted when unset: KAS refuses an
// empty name, and an empty endpoint is not a URL.
type kasIdentityProvider struct {
	Issuer                string `json:"issuer"`
	ClientID              string `json:"clientId"`
	Name                  string `json:"name,omitempty"`
	AuthorizationEndpoint string `json:"authorizationEndpoint,omitempty"`
	TokenEndpoint         string `json:"tokenEndpoint,omitempty"`
}

// renderKASServers maps the store's servers onto KAS's map shape. Secrets are
// included, so the result must not be logged.
//
// Every server is rendered, enabled or not: a disabled one carries
// `disabled: true`, so KAS reports it disabled rather than not knowing it.
func renderKASServers(servers []*Server, policy kasRenderPolicy) map[string]kasServer {
	out := make(map[string]kasServer, len(servers))
	for _, s := range servers {
		if s == nil || s.Name == "" {
			continue
		}
		entry := kasServer{
			DisabledTools:      s.DisabledTools,
			Timeout:            s.TimeoutMS,
			WaitForReady:       policy.waitAll || s.WaitForReady,
			VersionNegotiation: string(s.VersionNegotiation),
			Disabled:           !s.Enabled,
		}
		switch s.Transport {
		case TransportStdio:
			entry.Command = s.Command
			entry.Args = s.Args
			entry.Env = pairsRecord(s.Env)
		case transportHTTP, transportSSE:
			// One branch for both: KAS negotiates HTTP vs SSE itself.
			entry.URL = s.URL
			entry.Headers = pairsRecord(s.Headers)
			oauth := kasOAuth{
				ClientID:          s.OAuthClientID,
				RedirectURI:       s.OAuthRedirectURI,
				ClientMetadataURL: s.OAuthClientMetadataURL,
				Mode:              string(s.OAuthMode),
				Issuer:            s.OAuthIssuer,
			}
			if oauth != (kasOAuth{}) {
				entry.OAuth = &oauth
			}
			entry.OAuthScopes = s.OAuthScopes
		case transportRegistry:
			entry.Type = string(transportRegistry)
			entry.Env = pairsRecord(s.Env)
			entry.Headers = pairsRecord(s.Headers)
		default:
			// An unknown transport has neither a command nor a url, so KAS would
			// reject it as "must specify a command or url". Skip it rather than
			// write a declaration that can only produce a warning.
			continue
		}
		out[s.Name] = entry
	}
	return out
}

// kasRenderPolicy is the per-write decision a render takes, RESOLVED rather
// than a settings key: this package has no business holding the settings
// vocabulary.
type kasRenderPolicy struct {
	// waitAll marks every server waitForReady (the mcp_wait_for_ready setting).
	// A server's own pasted value still applies when it is false.
	waitAll bool
}

// pairsRecord flattens ordered KeyPairs into KAS's record shape. Later entries
// win on a duplicate name, which is the same resolution the inline path's own
// record build produced.
func pairsRecord(in []keyPair) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for _, kv := range in {
		out[kv.Name] = kv.Value
	}
	return out
}

// bootReconcile renders the server set into KAS's config file before New returns. An existing file
// it cannot read is left as it is and the write fails with ErrKASUnreadable.
func (s *Store) bootReconcile(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.recordHeld != nil {
		return nil
	}
	doc, _, err := s.readKASDoc()
	if err != nil {
		return err
	}
	policy, _ := s.renderPolicy(ctx)
	return s.writeKASConfigWith(ctx, doc, s.servers, policy)
}

// renderKASIdentityProvider is the identityProvider member a write puts in KAS's file: the configured provider, the
// member as the file has it while the record's own is held unreadable, and nil (absent) otherwise.
func (s *Store) renderKASIdentityProvider(file json.RawMessage) (json.RawMessage, error) {
	switch {
	case s.identityProvider != nil:
		p := s.identityProvider
		data, err := json.Marshal(kasIdentityProvider{
			Issuer: p.Issuer, ClientID: p.ClientID, Name: p.Name,
			AuthorizationEndpoint: p.AuthorizationEndpoint, TokenEndpoint: p.TokenEndpoint,
		})
		if err != nil {
			return nil, fmt.Errorf("%w kas mcp.json: %w", errPersistMarshal, err)
		}
		return data, nil
	case s.heldIdentityProvider != nil:
		return file, nil
	}
	return nil, nil
}

// setKASMember puts value in doc under key, or deletes the key for a nil value.
func setKASMember(doc *kasDoc, key string, value json.RawMessage) {
	if value == nil {
		delete(doc.members, key)
		return
	}
	doc.members[key] = value
}

// writeKASConfigWith puts the rendered servers and identity provider into doc, a readKASDoc result, and writes it,
// keeping every top-level key it does not own. MUST be called on the write turn, or before New
// returns: it records the wait value the file now holds.
func (s *Store) writeKASConfigWith(ctx context.Context, doc *kasDoc, servers []*Server, policy kasRenderPolicy) error {
	data, err := s.renderKASConfig(doc, servers, policy)
	if err != nil {
		return err
	}
	return s.writeKASBytes(ctx, data, policy)
}

// renderKASConfig is writeKASConfigWith's file bytes, size-checked, with nothing written.
func (s *Store) renderKASConfig(doc *kasDoc, servers []*Server, policy kasRenderPolicy) ([]byte, error) {
	rendered, err := s.renderServersKey(servers, doc.members[kasServerKey], policy)
	if err != nil {
		return nil, err
	}
	idp, err := s.renderKASIdentityProvider(doc.members[kasIdentityProviderKey])
	if err != nil {
		return nil, err
	}
	doc.members[kasServerKey] = rendered
	setKASMember(doc, kasIdentityProviderKey, idp)
	return renderKASDocBytes(doc)
}

// writeKASBytes writes a renderKASConfig result and records the wait value the file now holds.
func (s *Store) writeKASBytes(ctx context.Context, data []byte, policy kasRenderPolicy) error {
	if err := s.writeKASFile(ctx, data); err != nil {
		return err
	}
	s.rendered.Store(&renderedWait{waitForReady: policy.waitAll, known: true})
	return nil
}

// renderServersKey is the `mcpServers` member a write puts in KAS's file: servers rendered, plus
// each entry of file (the member as read) whose nameKey s.held names and no rendered server has, as
// the file has it. That keeps an unreadable store entry's last declaration until the user fixes or
// deletes it. nameKey, not the exact key, because heldNameErr refuses by nameKey.
func (s *Store) renderServersKey(servers []*Server, file json.RawMessage, policy kasRenderPolicy) (json.RawMessage, error) {
	rendered := renderKASServers(servers, policy)
	out := make(map[string]any, len(rendered))
	owned := make(map[string]bool, len(rendered))
	for name := range rendered {
		out[name] = rendered[name]
		owned[nameKey(name)] = true
	}
	if len(s.held) > 0 {
		held := make(map[string]bool, len(s.held))
		for name := range s.held {
			held[nameKey(name)] = true
		}
		for name, entry := range objectOrEmpty(file) {
			if key := nameKey(name); held[key] && !owned[key] {
				out[name] = entry
			}
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("%w kas mcp.json: %w", errPersistMarshal, err)
	}
	return data, nil
}

// writeKASDoc writes doc with only marotte's own keys changed. 0600: the file holds header values
// and OAuth client secrets, and KAS reads it as the same user.
func (s *Store) writeKASDoc(ctx context.Context, doc *kasDoc) error {
	data, err := renderKASDocBytes(doc)
	if err != nil {
		return err
	}
	return s.writeKASFile(ctx, data)
}

// renderKASDocBytes is doc's file bytes, refused past the size readKASDoc accepts back.
func renderKASDocBytes(doc *kasDoc) ([]byte, error) {
	data, err := doc.render()
	if err != nil {
		return nil, err
	}
	if len(data) > kasFileMaxBytes {
		return nil, errRecordTooLarge
	}
	return data, nil
}

func (s *Store) writeKASFile(ctx context.Context, data []byte) error {
	if _, err := filesafe.WriteFile(ctx, s.kasPath, data,
		filesafe.WithMode(0o600), filesafe.WithMkdirMode(0o700)); err != nil {
		return fmt.Errorf("%w: %w", errPersistWrite, err)
	}
	return nil
}

// WritePowersServers renders `powers.mcpServers` from the installed legacy
// Powers, keeping every other key, and reports whether the file changed. An
// unchanged block is not rewritten, because every write makes KAS reload its MCP
// servers. An empty set removes the member, and `powers` with it when nothing
// else is left in it. The write turn excludes persist and RenderKASConfig, which
// rewrite the same file.
func (s *Store) WritePowersServers(ctx context.Context, servers map[string]json.RawMessage) (bool, error) {
	if err := s.acquireWrite(ctx); err != nil {
		return false, err
	}
	defer s.releaseWrite()
	doc, fresh, err := s.readKASDoc()
	if err != nil {
		return false, err
	}
	rawBlock, hasBlock := doc.members[kasPowersKey]
	block := objectOrEmpty(rawBlock)
	if !fresh && powersBlockMatches(block, hasBlock, servers) {
		return false, nil
	}
	var resent *renderedWait
	if fresh {
		// The file held no document, so marotte's own keys go back with the block.
		policy, _ := s.renderPolicy(ctx)
		rendered, err := s.renderServersKey(s.servers, nil, policy)
		if err != nil {
			return false, err
		}
		idp, err := s.renderKASIdentityProvider(nil)
		if err != nil {
			return false, err
		}
		doc.members[kasServerKey] = rendered
		setKASMember(doc, kasIdentityProviderKey, idp)
		resent = &renderedWait{waitForReady: policy.waitAll, known: true}
	}
	if err := setOrDelete(block, kasServerKey, servers); err != nil {
		return false, err
	}
	if err := setOrDelete(doc.members, kasPowersKey, block); err != nil {
		return false, err
	}
	if err := s.writeKASDoc(ctx, doc); err != nil {
		return true, err
	}
	if resent != nil {
		s.rendered.Store(resent)
	}
	return true, nil
}

// powersBlockMatches reports whether the decoded `powers` block already holds
// exactly servers in its normalized form, so no write is needed.
func powersBlockMatches(block map[string]json.RawMessage, hasBlock bool, servers map[string]json.RawMessage) bool {
	rawCurrent, hasCurrent := block[kasServerKey]
	if len(servers) == 0 {
		return !hasCurrent && (!hasBlock || len(block) > 0)
	}
	return sameServers(objectOrEmpty(rawCurrent), servers)
}

func setOrDelete(obj map[string]json.RawMessage, key string, value map[string]json.RawMessage) error {
	if len(value) == 0 {
		delete(obj, key)
		return nil
	}
	rendered, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("%w kas mcp.json: %w", errPersistMarshal, err)
	}
	obj[key] = rendered
	return nil
}

// objectOrEmpty decodes a member that must be a JSON object. Anything else,
// null included, reads as an empty map the caller can write into.
func objectOrEmpty(raw json.RawMessage) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]json.RawMessage{}
	}
	return out
}

// sameServers compares two server sets by their compacted JSON, so a reindented
// file reads as unchanged.
func sameServers(a, b map[string]json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for name, av := range a {
		bv, ok := b[name]
		if !ok {
			return false
		}
		var ab, bb bytes.Buffer
		if json.Compact(&ab, av) != nil || json.Compact(&bb, bv) != nil || !bytes.Equal(ab.Bytes(), bb.Bytes()) {
			return false
		}
	}
	return true
}

// RenderKASConfig re-renders KAS's config file from the stored servers, for an
// mcp_wait_for_ready flip: KAS hot-reloads the file, so running chats take the
// change now rather than at their next start. It reads the setting on the write
// turn, so it renders the newest stored value; a setting that cannot be read
// writes nothing and leaves RenderedWaitForReady as it was. It waits for the turn
// only while ctx lasts, returning ctx's error and writing nothing.
func (s *Store) RenderKASConfig(ctx context.Context) error {
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	policy, readable := s.renderPolicy(ctx)
	if !readable || s.recordHeld != nil {
		return nil
	}
	doc, _, err := s.readKASDoc()
	if err != nil {
		return err
	}
	return s.writeKASConfigWith(ctx, doc, s.servers, policy)
}

// RenderedWaitForReady reports the mcp_wait_for_ready value KAS's config file
// was last written with; known is false until a write of it succeeds. It takes
// no lock, so it answers while a render or a persist holds the store.
func (s *Store) RenderedWaitForReady() (waitForReady, known bool) {
	r := s.renderedState()
	return r.waitForReady, r.known
}

// ErrKASUnreadable refuses a write over a KAS config file that exists but is not a JSON object
// marotte can read, in the commented JSON KAS reads (kasjsonc.go): rewriting it would drop every
// key marotte does not own. The store logs each refusal of one file state once, so a caller
// retrying it need not log it again.
var ErrKASUnreadable = errors.New("kas mcp.json is not a readable JSON object")

// kasUnreadableHint is ErrKASUnreadable's text for the person whose save it refused.
const kasUnreadableHint = "marotte could not read ~/.kiro/settings/mcp.json, so it left the file unchanged. The file must be one JSON object under 4 MB; comments and trailing commas are fine. Fix the file or move it aside, then save again."

// kasEncodingHint is ErrKASUnreadable's text when the cause is the file's encoding. kiro-cli reads the
// file as UTF-8 too, so it loads none of the servers in it.
func kasEncodingHint(enc *userjson.EncodingError) string {
	return "marotte could not read ~/.kiro/settings/mcp.json, so it left the file unchanged: " + enc.Error() +
		", then save again. kiro-cli cannot read it either, so chats start without the servers in it."
}

// kasRefusalHint is the person's text for an ErrKASUnreadable refusal of cause.
func kasRefusalHint(cause error) string {
	if enc, ok := errors.AsType[*userjson.EncodingError](cause); ok {
		return kasEncodingHint(enc)
	}
	return kasUnreadableHint
}

// kasRefusal is one refused KAS file state: key tells a repeat of the same state, cause picks the hint.
type kasRefusal struct {
	cause error
	key   string
}

// kasUnreadableNotice is the hint for the last refused read of KAS's file, "" after a clean one.
func (s *Store) kasUnreadableNotice() string {
	if r := s.kasRefused.Load(); r != nil {
		return kasRefusalHint(r.cause)
	}
	return ""
}

// readKASDoc returns the existing document; an absent file is an empty one. fresh is true when
// the file holds no document (only whitespace or JSON null, after an optional UTF-8 BOM), so the
// caller puts marotte's own key back. A file that cannot be stat'd, read or parsed, or is over
// kasFileMaxBytes, returns ErrKASUnreadable, wrapping a *userjson.EncodingError for a wide encoding. MUST be called on the write turn, or before New
// returns: it records the last refusal and takes the holdOrphans snapshot.
func (s *Store) readKASDoc() (doc *kasDoc, fresh bool, err error) {
	info, err := os.Stat(s.kasPath)
	if errors.Is(err, os.ErrNotExist) {
		s.kasRefused.Store(nil)
		if s.orphanCheck != nil {
			s.holdOrphans(nil)
		}
		return &kasDoc{members: map[string]json.RawMessage{}}, false, nil
	}
	if err != nil {
		return nil, false, s.refuseKAS(nil, err)
	}
	if info.Size() > kasFileMaxBytes {
		return nil, false, s.refuseKAS(info, fmt.Errorf("%d bytes is over the %d-byte merge cap", info.Size(), kasFileMaxBytes))
	}
	// The stat above only names the refusal's file state; the bounded read refuses a FIFO without blocking and a
	// file grown or swapped past the cap since.
	data, err := filesafe.ReadBounded(context.Background(), s.kasPath, kasFileMaxBytes)
	if err != nil {
		return nil, false, s.refuseKAS(info, err)
	}
	doc, fresh, err = parseKASDoc(data)
	if err != nil {
		return nil, false, s.refuseKAS(info, err)
	}
	s.kasRefused.Store(nil)
	if s.orphanCheck != nil {
		s.holdOrphans(doc.members[kasServerKey])
	}
	return doc, fresh, nil
}

// refuseKAS returns the refusal, logged at Error the first time for one file state (size,
// modification time and cause) and at Debug while that state repeats. The path is safe to log;
// the file's CONTENT is not, and no caller passes it.
func (s *Store) refuseKAS(info os.FileInfo, cause error) error {
	key := cause.Error()
	if info != nil {
		key = fmt.Sprintf("%d:%d:%s", info.Size(), info.ModTime().UnixNano(), key)
	}
	msg := "mcp: kas config file is not a readable JSON object; leaving it unchanged and refusing the write"
	if prev := s.kasRefused.Load(); prev != nil && prev.key == key {
		slog.Debug(msg, "path", s.kasPath, "error", cause)
	} else {
		s.kasRefused.Store(&kasRefusal{key: key, cause: cause})
		slog.Error(msg, "path", s.kasPath, "error", cause)
	}
	return fmt.Errorf("%w: %w", ErrKASUnreadable, cause)
}

// kasConfigPath is the file KAS reads for user-level MCP servers.
//
// HOME, not the workspace. KAS reads BOTH the home and workspace paths,
// and the workspace one sits inside the user's repo where it is a
// plausible accidental commit of a file holding OAuth client secrets.
func kasConfigPath() string {
	return workspace.KiroSettingsPath("mcp.json")
}
