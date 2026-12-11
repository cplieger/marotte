package mcp

// CRUD operations on the MCP server store.
//
// These methods change when the API surface evolves (new fields, new
// operations). Extracted from store.go to keep that file focused on
// construction, persistence, and internal helpers.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/mcp/prewarm"
)

// list returns a deep copy of every server with secrets masked. Safe to
// serve directly over the wire.
func (s *Store) list(ctx context.Context) []*ServerView {
	if ctx.Err() != nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*ServerView, 0, len(s.servers))
	for _, sv := range s.servers {
		out = append(out, s.publicView(sv))
	}
	return out
}

// enabledRaw returns a deep copy of every enabled server with secrets
// intact, the input EnabledServers projects for prewarm. Not exposed
// over HTTP.
func (s *Store) enabledRaw(ctx context.Context) []*Server {
	if ctx.Err() != nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Server, 0, len(s.servers))
	for _, sv := range s.servers {
		if !sv.Enabled {
			continue
		}
		out = append(out, rawCopy(sv))
	}
	return out
}

// get returns a masked copy of one server, or nil.
func (s *Store) get(_ context.Context, id serverID) *ServerView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sv := range s.servers {
		if sv.ID == id {
			return s.publicView(sv)
		}
	}
	return nil
}

// Create inserts a new server, assigning a fresh ID and timestamps.
// Validates shape before persisting. Returns a masked copy of the
// stored record.
func (s *Store) Create(ctx context.Context, in *Server) (*ServerView, error) {
	now := time.Now().UnixMilli()
	rec := &Server{
		ID:                     newID(),
		Transport:              in.Transport,
		Name:                   strings.TrimSpace(in.Name),
		Command:                in.Command,
		Args:                   append([]string(nil), in.Args...),
		Env:                    copyPairs(in.Env),
		URL:                    in.URL,
		Headers:                copyPairs(in.Headers),
		DisabledTools:          append([]string(nil), in.DisabledTools...),
		OAuthClientID:          strings.TrimSpace(in.OAuthClientID),
		OAuthClientMetadataURL: strings.TrimSpace(in.OAuthClientMetadataURL),
		OAuthRedirectURI:       strings.TrimSpace(in.OAuthRedirectURI),
		OAuthIssuer:            strings.TrimSpace(in.OAuthIssuer),
		OAuthMode:              in.OAuthMode,
		OAuthScopes:            trimmedScopes(in.OAuthScopes),
		Prewarm:                in.Prewarm,
		Enabled:                in.Enabled,
		WaitForReady:           in.WaitForReady,
		TimeoutMS:              in.TimeoutMS,
		VersionNegotiation:     in.VersionNegotiation,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := validate(rec); err != nil {
		return nil, err
	}

	if err := s.acquireWrite(ctx); err != nil {
		return nil, err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	// A reinstall of an identical spec is a no-op, not a conflict: a 409 leaves
	// delete-then-re-add as the only way through, which throws away every API
	// key the user typed in.
	if existing := s.findByNameLocked(rec.Name); existing != nil {
		if !sameSpec(existing, rec) {
			s.mu.Unlock()
			return nil, errNameConflict
		}
		out := s.publicView(existing)
		s.mu.Unlock()
		slog.Info("mcp: server already configured with this spec; keeping the stored one",
			"id", existing.ID, "name", existing.Name)
		// A reinstall is how a user repairs a server missing from KAS's file.
		if _, err := s.healKASLocked(ctx, "reinstall"); err != nil {
			return nil, err
		}
		return out, nil
	}
	if err := s.heldNameErr(rec.Name); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.servers = append(s.servers, rec)
	if err := s.persist(ctx); err != nil {
		// Roll back the in-memory append so memory matches disk.
		s.servers = s.servers[:len(s.servers)-1]
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	slog.Info("mcp: server created", "id", rec.ID, "name", rec.Name,
		"transport", rec.Transport, "enabled", rec.Enabled)
	s.notifyChange()
	return s.publicView(rec), nil
}

// trimmedScopes copies scopes with each entry trimmed; an empty list is absent.
func trimmedScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return nil
	}
	out := make([]string, len(scopes))
	for i, sc := range scopes {
		out[i] = strings.TrimSpace(sc)
	}
	return out
}

// importOutcome names what one entry of a pasted block did.
type importOutcome string

// importCreated and ImportUnchanged are the two outcomes of one import entry.
// There is no "updated": an entry naming a configured server either matches its
// spec (unchanged) or conflicts with it (the whole paste fails), because
// silently rewriting a server the user has since edited is not what pasting a
// README asked for.
const (
	importCreated   importOutcome = "created"
	importUnchanged importOutcome = "unchanged"
)

// importResult is one entry's outcome, in the order the block declared it.
type importResult struct {
	Name    string        `json:"name"`
	Outcome importOutcome `json:"outcome"`
}

// importServers creates every server of one pasted block, or none: the block is one README's worth.
// A name configured with the SAME spec is `unchanged`; with a DIFFERENT spec the paste fails rather
// than silently overwriting. The block's organization provider is installed in the same write when
// none is configured; a different configured one is kept, with a note in req.notes, because
// replacing it would sign the user out.
func (s *Store) importServers(ctx context.Context, req *importRequest) ([]importResult, error) {
	// Before taking the lock: the check is pure, and a block that cannot land
	// should not have made every other caller wait.
	if err := validateImport(req); err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	if err := s.acquireWrite(ctx); err != nil {
		return nil, err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	before, beforeIDP, beforeHeld := s.servers, s.identityProvider, s.heldIdentityProvider
	results := make([]importResult, 0, len(req.servers))
	created := 0
	for i, sv := range req.servers {
		res, err := s.importOneLocked(sv, req.positions[i], now)
		if err != nil {
			s.servers = before
			s.mu.Unlock()
			return nil, err
		}
		if res.Outcome == importCreated {
			created++
		}
		results = append(results, res)
	}
	installed := s.importIdentityProviderLocked(req)
	if installed {
		end, err := s.resetGrantLocked(ctx, false)
		if err != nil {
			s.servers, s.identityProvider, s.heldIdentityProvider = before, beforeIDP, beforeHeld
			s.mu.Unlock()
			return nil, err
		}
		defer end()
	}
	if created == 0 && !installed {
		s.mu.Unlock()
		slog.Info("mcp: import matched the stored set; record unchanged", "servers", len(req.servers))
		if _, err := s.healKASLocked(ctx, "import"); err != nil {
			return nil, err
		}
		return results, nil
	}
	if err := s.persist(ctx); err != nil {
		s.servers, s.identityProvider, s.heldIdentityProvider = before, beforeIDP, beforeHeld
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	slog.Info("mcp: servers imported", "created", created, "entries", len(req.servers),
		"identity_provider", installed)
	s.notifyChange()
	return results, nil
}

// importIdentityProviderLocked installs the block's provider when none is configured or held and reports whether it
// did; an equal one is left as it is, and a different one is kept with a note. Caller holds the write lock.
func (s *Store) importIdentityProviderLocked(req *importRequest) bool {
	p := req.identityProvider
	switch {
	case p == nil:
		return false
	case s.identityProvider == nil && s.heldIdentityProvider == nil:
		cp := *p
		s.identityProvider = &cp
		return true
	case s.identityProvider != nil && *s.identityProvider == *p:
		return false
	}
	req.notes = append(req.notes, importNote{
		Key:  kasIdentityProviderKey,
		Text: "Not stored: it names a different provider than the organization sign-in already set up. Change that under Settings > MCP > Organization sign-in.",
	})
	return false
}

// validateImport validates and de-duplicates one pasted block.
func validateImport(req *importRequest) error {
	in := req.servers
	if len(in) == 0 && req.identityProvider == nil {
		return errors.New("no servers to connect")
	}
	if len(in) > maxImportServers {
		return fmt.Errorf("too many servers in one paste (%d, max %d)", len(in), maxImportServers)
	}
	if req.identityProvider != nil {
		if err := validateIdentityProvider(req.identityProvider); err != nil {
			return fmt.Errorf("%s: %w", kasIdentityProviderKey, err)
		}
	}
	seen := make(map[string]int, len(in))
	for i, sv := range in {
		at := req.positions[i]
		if err := validate(sv); err != nil {
			return fmt.Errorf("%s%w", serverAt(at), err)
		}
		key := nameKey(sv.Name)
		if other, dup := seen[key]; dup {
			return fmt.Errorf("servers %d and %d: the paste %w", min(other, at), max(other, at), errImportDuplicate)
		}
		seen[key] = at
	}
	return nil
}

// importOneLocked appends one entry, or reports that the stored record already
// says the same thing. position is sv's place in the paste, which a refusal
// names instead of the name (serverAt). Caller must hold the write lock.
func (s *Store) importOneLocked(sv *Server, position int, now int64) (importResult, error) {
	if existing := s.findByNameLocked(sv.Name); existing != nil {
		if !sameSpec(existing, sv) {
			return importResult{}, fmt.Errorf(
				"%s%w. The integration stored under that name has a different command or url. "+
					"Rename the entry or edit the existing integration",
				serverAt(position), errNameConflict,
			)
		}
		return importResult{Name: existing.Name, Outcome: importUnchanged}, nil
	}
	if err := s.heldNameErr(sv.Name); err != nil {
		return importResult{}, fmt.Errorf("%s%w", serverAt(position), err)
	}
	rec := *sv
	rec.ID = newID()
	rec.Name = strings.TrimSpace(sv.Name)
	rec.Args = append([]string(nil), sv.Args...)
	rec.Env = copyPairs(sv.Env)
	rec.Headers = copyPairs(sv.Headers)
	rec.DisabledTools = append([]string(nil), sv.DisabledTools...)
	rec.OAuthScopes = slices.Clone(sv.OAuthScopes)
	rec.CreatedAt = now
	rec.UpdatedAt = now
	s.servers = append(s.servers, &rec)
	return importResult{Name: rec.Name, Outcome: importCreated}, nil
}

// update replaces one server by id. Fields whose secret value equals
// secretMask are preserved from the existing record, so a client can
// edit non-secret fields without re-submitting the secret. Returns a
// masked copy of the stored record.
func (s *Store) update(ctx context.Context, id serverID, in *Server) (*ServerView, error) {
	if err := s.acquireWrite(ctx); err != nil {
		return nil, err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	idx := s.indexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return nil, errNotFound
	}
	existing := s.servers[idx]
	// Before mergeSecrets, not after: it substitutes a stored value for every
	// masked row it can match, and once that has happened the record is
	// indistinguishable from one the user retyped. See guardOriginChange.
	if err := guardOriginChange(in, existing); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	rec := &Server{
		ID:        existing.ID,
		Transport: in.Transport,
		Name:      strings.TrimSpace(in.Name),
		Command:   in.Command,
		Args:      append([]string(nil), in.Args...),
		Env:       mergeSecrets(in.Env, existing.Env),
		URL:       storedURL(in.URL, existing.URL),
		Headers:   mergeSecrets(in.Headers, existing.Headers),
		// An omitted list means "unchanged", not "empty": the edit modal's PUT
		// leaves disabled_tools out.
		DisabledTools:          preserveNilSlice(in.DisabledTools, existing.DisabledTools),
		OAuthClientID:          strings.TrimSpace(in.OAuthClientID),
		OAuthClientMetadataURL: storedURL(strings.TrimSpace(in.OAuthClientMetadataURL), existing.OAuthClientMetadataURL),
		OAuthRedirectURI:       storedURL(strings.TrimSpace(in.OAuthRedirectURI), existing.OAuthRedirectURI),
		OAuthIssuer:            strings.TrimSpace(in.OAuthIssuer),
		OAuthMode:              in.OAuthMode,
		OAuthScopes:            trimmedScopes(in.OAuthScopes),
		Prewarm:                in.Prewarm,
		Enabled:                in.Enabled,
		WaitForReady:           in.WaitForReady,
		TimeoutMS:              in.TimeoutMS,
		VersionNegotiation:     in.VersionNegotiation,
		CreatedAt:              existing.CreatedAt,
		UpdatedAt:              time.Now().UnixMilli(),
	}
	// validate runs under s.mu because rec.Env and rec.Headers were just
	// resolved against `existing` via mergeSecrets, which only makes
	// sense with the current stored set. Cheap regex + length checks; no I/O.
	if err := validate(rec); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if s.hasNameLocked(rec.Name, id) {
		s.mu.Unlock()
		return nil, errNameConflict
	}
	if err := s.heldNameErr(rec.Name); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.servers[idx] = rec
	if err := s.persist(ctx); err != nil {
		s.servers[idx] = existing
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	slog.Info("mcp: server updated", "id", rec.ID, "name", rec.Name,
		"transport", rec.Transport, "enabled", rec.Enabled)
	s.notifyChange()
	return s.publicView(rec), nil
}

// setEnabled flips the enabled flag for one server. Returns the updated
// masked copy. An unchanged flag writes no record but heals KAS's file.
func (s *Store) setEnabled(ctx context.Context, id serverID, enabled bool) (*ServerView, error) {
	if err := s.acquireWrite(ctx); err != nil {
		return nil, err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	idx := s.indexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return nil, errNotFound
	}
	if s.servers[idx].Enabled == enabled {
		out := s.publicView(s.servers[idx])
		s.mu.Unlock()
		// The record is unchanged, but the toggle doubles as the UI's repair of a drifted KAS file.
		if _, err := s.healKASLocked(ctx, "toggle"); err != nil {
			return nil, err
		}
		return out, nil
	}
	// Snapshot the struct by value so rollback restores the pre-mutation
	// scalar fields. The Args/Env/Headers slices aren't mutated here, so
	// sharing the backing arrays is safe; a future mutation rewriting
	// those slices must deep-copy first.
	before := *s.servers[idx]
	s.servers[idx].Enabled = enabled
	s.servers[idx].UpdatedAt = time.Now().UnixMilli()
	if err := s.persist(ctx); err != nil {
		s.servers[idx] = &before
		s.mu.Unlock()
		return nil, err
	}
	out := s.publicView(s.servers[idx])
	s.mu.Unlock()
	slog.Info("mcp: server enabled toggled", "id", logsafe.Field(string(id)), "enabled", enabled)
	s.notifyChange()
	return out, nil
}

// delete removes a server by id. No-op if not found.
func (s *Store) delete(ctx context.Context, id serverID) error {
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	idx := s.indexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return nil
	}
	removed := s.servers[idx]
	s.servers = slices.Delete(s.servers, idx, idx+1)
	if err := s.persist(ctx); err != nil {
		// Roll back.
		s.servers = slices.Insert(s.servers, idx, removed)
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	// Log the STORED record's id, not the request parameter: identical
	// bytes, but the stored value is marotte-generated, which breaks the
	// user-input taint chain a raw path segment would carry into the log.
	slog.Info("mcp: server deleted", "id", removed.ID)
	s.notifyChange()
	return nil
}

// EnabledServers returns the prewarm-relevant view of enabled servers.
// Satisfies prewarm.ServerLister so the Store can be passed directly
// to prewarm.NewRunner without an adapter.
func (s *Store) EnabledServers(ctx context.Context) []prewarm.ServerInfo {
	servers := s.enabledRaw(ctx)
	out := make([]prewarm.ServerInfo, len(servers))
	for i, srv := range servers {
		out[i] = prewarm.ServerInfo{
			ID:        string(srv.ID),
			Prewarm:   srv.Prewarm,
			Enabled:   srv.Enabled,
			Transport: string(srv.Transport),
			Command:   srv.Command,
			Args:      srv.Args,
		}
	}
	return out
}

// getIdentityProvider returns a copy of the configured provider, nil when none, and whether the record holds one it
// could not read.
func (s *Store) getIdentityProvider() (p *IdentityProvider, unreadable bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.identityProvider != nil {
		cp := *s.identityProvider
		p = &cp
	}
	return p, s.heldIdentityProvider != nil
}

// servedIdentityProvider is p as the API serves it, each URL through MaskedURL; nil for nil.
func servedIdentityProvider(p *IdentityProvider) *IdentityProvider {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Issuer, cp.AuthorizationEndpoint, cp.TokenEndpoint =
		MaskedURL(p.Issuer), MaskedURL(p.AuthorizationEndpoint), MaskedURL(p.TokenEndpoint)
	return &cp
}

// trimmedIdentityProvider copies in with every member trimmed, as KAS compares them untrimmed.
func trimmedIdentityProvider(in *IdentityProvider) *IdentityProvider {
	return &IdentityProvider{
		Issuer:                strings.TrimSpace(in.Issuer),
		ClientID:              strings.TrimSpace(in.ClientID),
		Name:                  strings.TrimSpace(in.Name),
		AuthorizationEndpoint: strings.TrimSpace(in.AuthorizationEndpoint),
		TokenEndpoint:         strings.TrimSpace(in.TokenEndpoint),
	}
}

// putIdentityProvider stores the organization provider, replacing any configured or held one, and returns it. An
// unchanged provider writes no record but heals KAS's file. A save that moves the grant recipient ends the stored
// organization sign-in first (resetGrantLocked); when that fails nothing changes. A URL in its served form
// (MaskedURL) keeps the stored one.
func (s *Store) putIdentityProvider(ctx context.Context, in *IdentityProvider) (*IdentityProvider, error) {
	rec := trimmedIdentityProvider(in)
	if err := validateIdentityProvider(rec); err != nil {
		return nil, err
	}
	if err := s.acquireWrite(ctx); err != nil {
		return nil, err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	prev, prevHeld := s.identityProvider, s.heldIdentityProvider
	if prev != nil {
		rec.Issuer = storedURL(rec.Issuer, prev.Issuer)
		rec.AuthorizationEndpoint = storedURL(rec.AuthorizationEndpoint, prev.AuthorizationEndpoint)
		rec.TokenEndpoint = storedURL(rec.TokenEndpoint, prev.TokenEndpoint)
	}
	if prev != nil && *prev == *rec {
		s.mu.Unlock()
		if _, err := s.healKASLocked(ctx, "identity_provider"); err != nil {
			return nil, err
		}
		cp := *rec
		return &cp, nil
	}
	ctx, cancel := providerChangeContext(ctx)
	defer cancel()
	if prev == nil || prevHeld != nil || !sameGrantRecipient(prev, rec) {
		end, err := s.resetGrantLocked(ctx, prev != nil || prevHeld != nil)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		defer end()
	}
	s.identityProvider, s.heldIdentityProvider = rec, nil
	if err := s.persist(ctx); err != nil {
		s.identityProvider, s.heldIdentityProvider = prev, prevHeld
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	slog.Info("mcp: organization identity provider saved", "issuer", logsafe.Field(MaskedURL(rec.Issuer)))
	s.notifyChange()
	cp := *rec
	return &cp, nil
}

// sameGrantRecipient reports whether a grant issued under prev may still be presented under next: the same
// client at the same issuer, sending it to the same endpoints.
func sameGrantRecipient(prev, next *IdentityProvider) bool {
	return prev.Issuer == next.Issuer && prev.ClientID == next.ClientID &&
		prev.AuthorizationEndpoint == next.AuthorizationEndpoint && prev.TokenEndpoint == next.TokenEndpoint
}

// deleteIdentityProvider removes the organization provider, configured or held, after ending the stored
// organization sign-in (resetGrantLocked); when that fails the provider stays. With none set it still deletes any
// stored organization sign-in.
func (s *Store) deleteIdentityProvider(ctx context.Context) error {
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	prev, prevHeld := s.identityProvider, s.heldIdentityProvider
	ctx, cancel := providerChangeContext(ctx)
	defer cancel()
	end, err := s.resetGrantLocked(ctx, prev != nil || prevHeld != nil)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	defer end()
	if prev == nil && prevHeld == nil {
		s.mu.Unlock()
		return nil
	}
	s.identityProvider, s.heldIdentityProvider = nil, nil
	if err := s.persist(ctx); err != nil {
		s.identityProvider, s.heldIdentityProvider = prev, prevHeld
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	slog.Info("mcp: organization identity provider removed")
	s.notifyChange()
	return nil
}

// providerChangeTimeout bounds a provider change past its request's end: the engine's sign-out (90 seconds at most)
// and the writes after it.
const providerChangeTimeout = 2 * time.Minute

// providerChangeContext is the one context a provider change runs on: a request cancelled once the sign-in is reset
// must still publish the change it reset the sign-in for. A request cancelled before is refused (resetGrantLocked).
func providerChangeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() != nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), providerChangeTimeout)
}

// resetGrantLocked ends the stored organization sign-in before a provider change is written, and returns what lifts
// its fence once the change is on disk: it fences the grant, signs the engine out when a provider was configured or
// held, then deletes the grant. A refused fence, a refused sign-out or a failed delete answers errSessionReset with the
// grant kept, so a refused change leaves the user signed in. A held oversized record and a cancelled ctx refuse before
// anything changes. Caller holds the write turn and s.mu.
func (s *Store) resetGrantLocked(ctx context.Context, hadProvider bool) (end func(), err error) {
	if s.recordOversized {
		return nil, errRecordOversized
	}
	if cErr := ctx.Err(); cErr != nil {
		return nil, cErr
	}
	if s.beginIdentityProviderChange == nil {
		return func() {}, nil
	}
	change, err := s.beginIdentityProviderChange(hadProvider)
	if err != nil {
		slog.Warn("mcp: the stored organization sign-in cannot be reached; the provider is unchanged", "error", err)
		return nil, fmt.Errorf("%w: %w", errSessionReset, err)
	}
	if hadProvider {
		if err := s.signOutEngineLocked(ctx); err != nil {
			change.End()
			return nil, err
		}
	}
	if err := change.DeleteSessions(ctx); err != nil {
		change.End()
		slog.Warn("mcp: deleting the stored organization sign-in failed; the provider is unchanged", "error", err)
		return nil, fmt.Errorf("%w: %w", errSessionReset, err)
	}
	return change.End, nil
}

// signOutEngineLocked ends the running engine's organization session before a provider change is written, with s.mu
// released for the call: the engine's answers on the way can read the store. The write turn keeps the provider still
// meanwhile. A refused or unanswered sign-out answers errSessionReset; the engine's sign-out logged it. Caller holds
// the write turn and s.mu, and holds s.mu again on return.
func (s *Store) signOutEngineLocked(ctx context.Context) error {
	signOut := s.signOutIdentityProvider
	if signOut == nil {
		return nil
	}
	s.mu.Unlock()
	err := signOut(ctx)
	s.mu.Lock()
	if err != nil {
		return fmt.Errorf("%w: %w", errSessionReset, err)
	}
	return nil
}

// errSessionReset is a save refused because the previous provider's organization sign-in could not be ended.
var errSessionReset = errors.New("the previous organization sign-in could not be deleted")

// ErrGrantStoreUnopened is the refusal a provider-change hook returns while the file holding the organization sign-in
// did not open: no change can delete what it may hold, a first set-up included.
var ErrGrantStoreUnopened = errors.New("the MCP sign-in store did not open at start")
