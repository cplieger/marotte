// Package secretstore holds the MCP OAuth state KAS asks marotte to keep via the v3
// `_kiro/secret/*` requests. KAS runs MCP OAuth but keeps it only in memory, so without this
// store every engine start re-runs Dynamic Client Registration.
//
// The grants durableKey names (a server's client, refused-document record and tokens, the
// organization session, a confidential client's secret and its issuer) persist; every other key
// (the PKCE verifier, the discovery state, any kind KAS adds later) is held in memory until
// BeginGeneration, the lifetime KAS gives it with no client storage, so a spent verifier or a
// stale authorization server never outlives its engine. Every request names the engine generation
// it came from, and one from a generation that was replaced or exited reads and writes nothing.
// The grants live in marotte.db (Part), one row for each key, the value sealed.
//
// A server's saved sign-in (its tokens key) is reported at Info, naming the key and never a value,
// when the engine finds, misses, saves or clears it, once per change and again each generation.
package secretstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/sqlitestore"
)

// Part is the table of the grants in marotte.db. A step a released version has gone through is never edited. key is the
// one KAS derives and no secret; value is sealed for it, and null after a restore, which the store reads as absent.
var Part = sqlitestore.Part{
	Name: "tool_secrets",
	Steps: []sqlitestore.Step{{SQL: `
create table tool_secrets (
  key   text primary key,
  value text
) strict;
`}},
	Secret: []string{"tool_secrets.value"}, Sealed: []string{"tool_secrets.value"},
}

// file is marotte.db as the store has it.
type file interface {
	Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
}

// keys has the key the values are sealed with.
type keys interface {
	Sealer(ctx context.Context) (*sealed.Sealer, error)
}

// Bounds far above anything KAS produces, so a buggy or hostile flow cannot grow the file
// or the memory half without limit.
const (
	// maxValueBytes caps one credential blob.
	maxValueBytes = 64 << 10
	// maxKeyBytes caps a key. KAS's own keys are at most 182 bytes (an owned first-party-document-refused key).
	maxKeyBytes = 512
	// maxEntries caps the persisted keys: at most three per server configuration and credential owner
	// (plus its bare pre-3.10.0 keys), one per organization provider and two per confidential client.
	maxEntries = 1024
	// maxSignInEntries caps the memory half: two per server configuration and credential owner in one engine.
	maxSignInEntries = 512
)

// The sign-in report lines (reportLocked).
const (
	msgSignInFound   = "mcp sign-in: saved sign-in found"
	msgSignInMissing = "mcp sign-in: no saved sign-in or token for this server configuration"
	msgSignInSaved   = "mcp sign-in: sign-in saved"
	msgSignInCleared = "mcp sign-in: saved sign-in cleared by the engine"
)

// errTooLarge is returned when a key or value exceeds its bound, or when the
// store is full.
var errTooLarge = errors.New("secretstore: value rejected (over limit)")

// ErrEndedGeneration refuses a write from an engine generation that exited or BeginGeneration has since replaced.
var ErrEndedGeneration = errors.New("secretstore: the engine generation that asked has ended")

// durableKey matches the keys that persist: a server's client registration, its record that the server refused
// Kiro's client metadata document (KAS reads it while no client is stored, so losing it costs a sign-in), its token
// set, the organization provider's session, and a confidential client's secret and the issuer it was entered for.
// The client-secret forms are KAS 3.8.0 ClientSecretStore's secretKey and issuerKey: a fixed prefix and one hex sha256.
// From kiro-cli 3.10.0 KAS wraps a server's keys as kiro.mcp.owner.<sha256 of the owner id>.<key> (ownedSecretStorage);
// a home-owned server still reads the bare keys on a miss (moving only tokens), so both forms persist. From kiro-cli
// 3.10.3 a connection on the Kiro-chosen callback path (/kiro-mcp/oauth/callback) keeps its client registration and,
// signed in through the browser, its token set under the kiro-path-client and kiro-path-tokens kinds instead.
var durableKey = regexp.MustCompile(`^(?:kiro\.mcp\.owner\.[0-9a-f]{64}\.)?kiro\.mcp\.[0-9a-f]{64}\.` +
	`(?:client|first-party-document-refused|tokens|kiro-path-client|kiro-path-tokens)$` +
	`|^kiro\.mcp\.(?:idp\.[0-9a-f]{64}\.session|client-secret(?:-issuer)?\.[0-9a-f]{64})$`)

// Store is a process-global keyed credential store shared by every engine generation: KAS's
// key namespace is global, so a restarted engine reuses the first one's registration.
type Store struct {
	// Field order is govet fieldalignment's.
	file file
	keys keys
	// secrets is the persisted grant, mirrored in the file.
	secrets map[string]string
	// signIn holds every other key, never written.
	signIn map[string]string
	// reported is each tokens key's last reported state, true for present.
	reported map[string]bool
	// idpFloor is the first generation that may store an organization key: a provider change that deleted its
	// sessions raises it past every generation begun before the change ended (IdentityProviderChange.End).
	idpFloor uint64
	// gen is the engine generation BeginGeneration last admitted, 0 before it; ended is set once EndGeneration ended it.
	gen uint64
	mu  sync.Mutex
	// idpFenced is true while a provider change is under way: organization keys read as absent and refuse a store.
	idpFenced bool
	ended     bool
}

// New reads what f holds. The error is a store or a key that cannot be read, and then nothing is saved either.
func New(ctx context.Context, f file, k keys) (*Store, error) {
	s := &Store{
		file: f, keys: k,
		secrets:  map[string]string{},
		signIn:   map[string]string{},
		reported: map[string]bool{},
	}
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load(ctx context.Context) error {
	// Asked for with nothing saved too: without the key no sign-in could be kept, and the engine has to know.
	seal, err := s.keys.Sealer(ctx)
	if err != nil {
		return err
	}
	sealedValues := map[string]string{}
	err = s.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, allErr := sqlitestore.All(ctx, tx, func(rs *sql.Rows) (struct{}, error) {
			var key, value string
			scanErr := rs.Scan(&key, &value)
			sealedValues[key] = value
			return struct{}{}, scanErr
		}, `select key, value from tool_secrets where value is not null`)
		return allErr
	})
	if err != nil {
		return err
	}
	for key, value := range sealedValues {
		opened, _, openErr := seal.OpenAtRest(purpose(key), value)
		if openErr != nil {
			// The row stays until the engine saves this key again.
			slog.Warn("secretstore: a saved value does not open; its server has to sign in again", "key", key, "error", openErr)
			continue
		}
		s.secrets[key] = string(opened)
	}
	return nil
}

func purpose(key string) sealed.Purpose {
	return sealed.Purpose(keyenc.Join("tool_secrets", "value", key))
}

// Get returns the value for key and whether it was present, a miss for an ended generation. A miss
// is not an error: KAS treats it as "not registered yet".
func (s *Store) Get(gen uint64, key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.admitsLocked(gen) {
		return "", false
	}
	if s.idpFenced && strings.HasPrefix(key, identityProviderKeyPrefix) {
		return "", false
	}
	if durableKey.MatchString(key) {
		v, ok := s.secrets[key]
		if ok {
			s.reportLocked(key, true, msgSignInFound)
		} else {
			s.reportLocked(key, false, msgSignInMissing)
		}
		return v, ok
	}
	v, ok := s.signIn[key]
	return v, ok
}

// Set stores value under key. A grant key is saved, and a save's error is
// RETURNED: KAS rethrows it, where a swallowed one would read back empty on the next spawn.
// Any other key is held in memory only. An ended generation's write is ErrEndedGeneration.
func (s *Store) Set(ctx context.Context, gen uint64, key, value string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	if len(value) > maxValueBytes {
		return fmt.Errorf("%w: value is %d bytes, limit %d", errTooLarge, len(value), maxValueBytes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.admitsLocked(gen) {
		return ErrEndedGeneration
	}
	if err := s.identityProviderStoreErrLocked(gen, key); err != nil {
		return err
	}
	if !durableKey.MatchString(key) {
		if _, exists := s.signIn[key]; !exists && len(s.signIn) >= maxSignInEntries {
			return fmt.Errorf("%w: sign-in state holds %d entries, limit %d", errTooLarge, len(s.signIn), maxSignInEntries)
		}
		s.signIn[key] = value
		return nil
	}
	if _, exists := s.secrets[key]; !exists && len(s.secrets) >= maxEntries {
		return fmt.Errorf("%w: store holds %d entries, limit %d", errTooLarge, len(s.secrets), maxEntries)
	}
	if err := s.put(ctx, key, value); err != nil {
		return err
	}
	s.secrets[key] = value
	if !s.reportLocked(key, true, msgSignInSaved) {
		slog.Debug("secretstore: persisted", "key", key)
	}
	return nil
}

// Delete removes key. Deleting an absent key is not an error (the post-state the caller asked for already holds). An ended generation's
// delete is ErrEndedGeneration.
func (s *Store) Delete(ctx context.Context, gen uint64, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.admitsLocked(gen) {
		return ErrEndedGeneration
	}
	if !durableKey.MatchString(key) {
		delete(s.signIn, key)
		return nil
	}
	// The row too when nothing is known of it here: it can hold a value that did not open.
	if err := s.remove(ctx, key); err != nil {
		return err
	}
	if _, had := s.secrets[key]; had {
		delete(s.secrets, key)
		s.reportLocked(key, false, msgSignInCleared)
	}
	return nil
}

// clientSecretKeyPrefix starts a confidential client's secret key, whose value is the secret itself.
const clientSecretKeyPrefix = "kiro.mcp.client-secret." //nolint:gosec // G101: a key prefix, not a credential

// credentialMembers are the JSON members of a grant value that hold a credential.
var credentialMembers = []string{"access_token", "refresh_token", "id_token", "client_secret"}

// Credentials returns each credential the persisted grant holds, for a caller keeping them out of text a person
// reads: a client secret whole, and every credentialMembers string a JSON value names at any depth. Nil on a nil
// Store.
func (s *Store) Credentials() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for key, value := range s.secrets {
		if strings.HasPrefix(key, clientSecretKeyPrefix) {
			out = append(out, value)
			continue
		}
		var doc any
		if json.Unmarshal([]byte(value), &doc) == nil {
			out = appendCredentialMembers(out, doc)
		}
	}
	return out
}

func appendCredentialMembers(out []string, v any) []string {
	switch v := v.(type) {
	case map[string]any:
		for name, member := range v {
			if str, ok := member.(string); ok && str != "" && slices.Contains(credentialMembers, name) {
				out = append(out, str)
				continue
			}
			out = appendCredentialMembers(out, member)
		}
	case []any:
		for _, member := range v {
			out = appendCredentialMembers(out, member)
		}
	}
	return out
}

// BeginGeneration admits engine generation gen, ending every earlier one, and drops every key held
// in memory, keeping the persisted grant; the next engine's first read of each saved sign-in is
// reported again. The caller runs it once per generation, before that engine can ask. Safe on a
// nil Store.
func (s *Store) BeginGeneration(gen uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen, s.ended = gen, false
	clear(s.signIn)
	clear(s.reported)
}

// reportLocked logs msg for a tokens key whose present state changed or is first seen this
// generation, and says whether it did. Past maxEntries keys nothing new is tracked or logged.
// Caller holds s.mu.
func (s *Store) reportLocked(key string, present bool, msg string) bool {
	if !isTokensKey(key) {
		return false
	}
	last, seen := s.reported[key]
	if seen && last == present || !seen && len(s.reported) >= maxEntries {
		return false
	}
	s.reported[key] = present
	slog.Info(msg, "key", key)
	return true
}

// isTokensKey reports whether key is a server's token set, its saved sign-in.
func isTokensKey(key string) bool {
	return (strings.HasSuffix(key, ".tokens") || strings.HasSuffix(key, ".kiro-path-tokens")) && durableKey.MatchString(key)
}

// EndGeneration ends engine generation gen once its engine exited or failed to start: its later requests read and
// write nothing, and the keys held in memory go. A generation BeginGeneration already replaced is left alone. Safe
// on a nil Store.
func (s *Store) EndGeneration(gen uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.gen {
		return
	}
	s.ended = true
	clear(s.signIn)
}

// admitsLocked reports whether generation gen may read and write. Caller holds s.mu.
func (s *Store) admitsLocked(gen uint64) bool { return gen == s.gen && !s.ended }

// identityProviderKeyPrefix opens every key KAS derives for the organization provider.
const identityProviderKeyPrefix = "kiro.mcp.idp."

// errIdentityProviderChanged refuses an organization key's store made during or across a provider change.
var errIdentityProviderChanged = errors.New("secretstore: the organization provider changed; sign in again")

// identityProviderStoreErrLocked refuses an organization key's store while a change is under way, or from generation
// gen when it began before a change ended: its sign-in ran against the previous provider. Caller holds s.mu.
func (s *Store) identityProviderStoreErrLocked(gen uint64, key string) error {
	if strings.HasPrefix(key, identityProviderKeyPrefix) && (s.idpFenced || gen < s.idpFloor) {
		return errIdentityProviderChanged
	}
	return nil
}

// IdentityProviderFenced reports whether generation gen began before a provider change ended, so it can no longer
// store an organization sign-in; the engine that runs it is restarted for the new provider. False on a nil Store.
func (s *Store) IdentityProviderFenced(gen uint64) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return gen < s.idpFloor
}

// IdentityProviderChange is an organization provider change under way (BeginIdentityProviderChange).
type IdentityProviderChange struct {
	s            *Store
	fenceRunning bool
	deleted      bool
}

// BeginIdentityProviderChange fences every organization provider key until End: they read as absent and refuse a
// store. Nothing is deleted before DeleteSessions, so a change abandoned before it keeps the stored sign-in.
// fenceRunning says an engine running now may hold a sign-in to the previous provider, so End fences its generation.
func (s *Store) BeginIdentityProviderChange(fenceRunning bool) *IdentityProviderChange {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idpFenced = true
	return &IdentityProviderChange{s: s, fenceRunning: fenceRunning}
}

// DeleteSessions deletes every organization provider key, persisted or in memory. On error nothing changed.
func (c *IdentityProviderChange) DeleteSessions(ctx context.Context) error {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	organization := func(k, _ string) bool { return strings.HasPrefix(k, identityProviderKeyPrefix) }
	if err := s.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `delete from tool_secrets where substr(key, 1, ?) = ?`,
			len(identityProviderKeyPrefix), identityProviderKeyPrefix)
		return err
	}); err != nil {
		return err
	}
	maps.DeleteFunc(s.secrets, organization)
	maps.DeleteFunc(s.signIn, organization)
	c.deleted = true
	return nil
}

// End lifts the fence. After DeleteSessions with fenceRunning, every generation begun by now stays fenced from storing
// an organization key (IdentityProviderFenced), a generation begun during the change included, since its engine may
// have read the previous provider; without DeleteSessions the change did not happen.
func (c *IdentityProviderChange) End() {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idpFenced = false
	if c.deleted && c.fenceRunning {
		s.idpFloor = s.gen + 1
	}
}

// put saves value under key.
func (s *Store) put(ctx context.Context, key, value string) error {
	seal, err := s.keys.Sealer(ctx)
	if err != nil {
		return err
	}
	text, err := seal.SealAtRest(purpose(key), []byte(value))
	if err != nil {
		return err
	}
	return s.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into tool_secrets(key, value) values(?, ?) on conflict(key) do update set value = excluded.value`, key, text)
		return err
	})
}

func (s *Store) remove(ctx context.Context, key string) error {
	return s.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `delete from tool_secrets where key = ?`, key)
		return err
	})
}

// validateKey rejects an empty, over-long, or non-UTF-8 key. A non-UTF-8 key would be
// stored under a different name (encoding/json writes U+FFFD) and never found again.
func validateKey(key string) error {
	if key == "" {
		return errors.New("secretstore: empty key")
	}
	if len(key) > maxKeyBytes {
		return fmt.Errorf("%w: key is %d bytes, limit %d", errTooLarge, len(key), maxKeyBytes)
	}
	if !utf8.ValidString(key) {
		return errors.New("secretstore: key is not valid UTF-8")
	}
	return nil
}
