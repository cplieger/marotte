package mcp

// CRUD operations on the MCP server store.
//
// These methods change when the API surface evolves (new fields, new
// operations). Extracted from store.go to keep that file focused on
// construction, persistence, and internal helpers.

import (
	"context"
	"encoding/json"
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
func (s *Store) list(ctx context.Context) []*serverView {
	if ctx.Err() != nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*serverView, 0, len(s.servers))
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
func (s *Store) get(_ context.Context, id serverID) *serverView {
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
func (s *Store) Create(ctx context.Context, in *Server) (*serverView, error) {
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
	// A reinstall of an identical spec is a no-op, not a conflict. The 409
	// it replaces had exactly one workaround — delete, then re-add —
	// which threw away every API key the user had typed in. Returning
	// the existing record instead preserves them.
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
	s.payOwedForget(ctx)
	s.mu.Lock()
	before, beforeIDP, beforeHeld := s.servers, s.identityProvider, s.heldIdentityProvider
	results := make([]importResult, 0, len(req.servers))
	created := 0
	for _, sv := range req.servers {
		res, err := s.importOneLocked(sv, now)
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
	if installed {
		if err := s.resetOrUndo(ctx, func() {
			s.servers, s.identityProvider, s.heldIdentityProvider = before, beforeIDP, beforeHeld
		}); err != nil {
			return nil, err
		}
	}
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
	seen := make(map[string]struct{}, len(in))
	for _, sv := range in {
		if err := validate(sv); err != nil {
			return fmt.Errorf("server %q: %w", sv.Name, err)
		}
		key := nameKey(sv.Name)
		if _, dup := seen[key]; dup {
			return fmt.Errorf("%q %w", sv.Name, errImportDuplicate)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// importOneLocked appends one entry, or reports that the stored record already
// says the same thing. Caller must hold the write lock.
func (s *Store) importOneLocked(sv *Server, now int64) (importResult, error) {
	if existing := s.findByNameLocked(sv.Name); existing != nil {
		if !sameSpec(existing, sv) {
			return importResult{}, fmt.Errorf(
				"%w. %q is configured with a different command or url. Rename the entry or edit the existing integration",
				errNameConflict, existing.Name,
			)
		}
		return importResult{Name: existing.Name, Outcome: importUnchanged}, nil
	}
	if err := s.heldNameErr(sv.Name); err != nil {
		return importResult{}, err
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
func (s *Store) update(ctx context.Context, id serverID, in *Server) (*serverView, error) {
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
		URL:       in.URL,
		Headers:   mergeSecrets(in.Headers, existing.Headers),
		// An omitted list means "unchanged", not "empty": the edit modal's PUT
		// leaves disabled_tools out.
		DisabledTools:          preserveNilSlice(in.DisabledTools, existing.DisabledTools),
		OAuthClientID:          strings.TrimSpace(in.OAuthClientID),
		OAuthClientMetadataURL: strings.TrimSpace(in.OAuthClientMetadataURL),
		OAuthRedirectURI:       strings.TrimSpace(in.OAuthRedirectURI),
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
func (s *Store) setEnabled(ctx context.Context, id serverID, enabled bool) (*serverView, error) {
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

// There is no SetKnownTools. A connected server's tool names arrive on the
// same _kiro/mcp/status notification as its prompts and resources, and
// they are RUNTIME state, not what the user configured. They live in
// the runtime's registry now and reach the UI through /api/mcp/status.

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
// unchanged provider writes no record but heals KAS's file. A save that moves the grant recipient whose session reset
// fails is undone and answers errSessionReset.
func (s *Store) putIdentityProvider(ctx context.Context, in *IdentityProvider) (*IdentityProvider, error) {
	rec := trimmedIdentityProvider(in)
	if err := validateIdentityProvider(rec); err != nil {
		return nil, err
	}
	if err := s.acquireWrite(ctx); err != nil {
		return nil, err
	}
	defer s.releaseWrite()
	s.payOwedForget(ctx)
	s.mu.Lock()
	prev, prevHeld := s.identityProvider, s.heldIdentityProvider
	if prev != nil && *prev == *rec {
		s.mu.Unlock()
		if _, err := s.healKASLocked(ctx, "identity_provider"); err != nil {
			return nil, err
		}
		cp := *rec
		return &cp, nil
	}
	s.identityProvider, s.heldIdentityProvider = rec, nil
	if err := s.persist(ctx); err != nil {
		s.identityProvider, s.heldIdentityProvider = prev, prevHeld
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	if prev == nil || prevHeld != nil || !sameGrantRecipient(prev, rec) {
		if err := s.resetOrUndo(ctx, func() { s.identityProvider, s.heldIdentityProvider = prev, prevHeld }); err != nil {
			return nil, err
		}
	}
	slog.Info("mcp: organization identity provider saved", "issuer", logsafe.Field(rec.Issuer))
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

// deleteIdentityProvider removes the organization provider, configured or held. With none it still deletes the
// stored organization sign-ins, retrying a cleanup an earlier removal failed.
func (s *Store) deleteIdentityProvider(ctx context.Context) error {
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	s.mu.Lock()
	prev, prevHeld := s.identityProvider, s.heldIdentityProvider
	if prev == nil && prevHeld == nil {
		s.mu.Unlock()
		_ = s.forgetSessions(ctx)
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
	_ = s.forgetSessions(ctx)
	s.notifyChange()
	return nil
}

// errSessionReset is a save refused because the previous provider's stored organization sign-in could not be deleted.
var errSessionReset = errors.New("the previous organization sign-in could not be deleted")

// forgetSessions runs the installed session reset once KAS's file no longer names the old provider, so a renewal
// under the old config has the shortest window to store one again. A failure leaves the reset owed (payOwedForget).
func (s *Store) forgetSessions(ctx context.Context) error {
	s.mu.RLock()
	fn := s.forgetIdentityProviderSessions
	s.mu.RUnlock()
	if fn == nil {
		return nil
	}
	err := fn(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.forgetOwed = err != nil
	s.mu.Unlock()
	if err != nil {
		slog.Warn("mcp: deleting the previous provider's stored organization sign-in failed; it stays in mcp-secrets.json unused",
			"error", err)
		return fmt.Errorf("%w: %w", errSessionReset, err)
	}
	return nil
}

// payOwedForget retries a session reset an earlier write failed. Caller holds the write turn.
func (s *Store) payOwedForget(ctx context.Context) {
	s.mu.RLock()
	owed := s.forgetOwed
	s.mu.RUnlock()
	if owed {
		_ = s.forgetSessions(ctx)
	}
}

// resetOrUndo runs the reset a save that moved the grant recipient owes. On failure undo puts the previous record
// back in memory and it is written, so the new recipient is never configured beside a grant issued for the old one,
// and the grant is again the restored provider's, so the reset is owed only as before. A failed write keeps the save,
// which is then on disk, with the reset owed. Caller holds the write turn without s.mu.
func (s *Store) resetOrUndo(ctx context.Context, undo func()) error {
	s.mu.RLock()
	owedBefore := s.forgetOwed
	s.mu.RUnlock()
	resetErr := s.forgetSessions(ctx)
	if resetErr == nil {
		return nil
	}
	s.mu.Lock()
	saved := s.snapshotLocked()
	undo()
	err := s.persist(context.WithoutCancel(ctx))
	if err != nil {
		s.restoreLocked(saved)
	} else {
		s.forgetOwed = owedBefore
	}
	s.mu.Unlock()
	if err != nil {
		s.notifyChange()
		return fmt.Errorf("%w (undoing the save after %v)", err, resetErr)
	}
	return resetErr
}

// storeSnapshot is the record state a write turn may roll back to.
type storeSnapshot struct {
	servers  []*Server
	provider *IdentityProvider
	held     json.RawMessage
}

func (s *Store) snapshotLocked() storeSnapshot {
	return storeSnapshot{servers: s.servers, provider: s.identityProvider, held: s.heldIdentityProvider}
}

func (s *Store) restoreLocked(v storeSnapshot) {
	s.servers, s.identityProvider, s.heldIdentityProvider = v.servers, v.provider, v.held
}
