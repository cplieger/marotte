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
//
// The grant lives in one file, <configDir>/mcp-secrets.json, mode 0600, written atomically:
// `{"secrets": {"<key>": "<base64 value>"}}`. Base64 round-trips values byte-exactly; it is an
// encoding, the 0600 is the protection. One keyed map rather than a file per key, so a key
// can never traverse a path. Values are never logged; log lines carry the key.
package secretstore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/marotte/internal/filemode"
)

// Bounds far above anything KAS produces, so a buggy or hostile flow cannot grow the file
// or the memory half without limit.
const (
	// maxValueBytes caps one credential blob.
	maxValueBytes = 64 << 10
	// maxKeyBytes caps a key. KAS's own keys are ~80 bytes.
	maxKeyBytes = 512
	// maxEntries caps the persisted keys: at most three per server configuration, one per
	// organization provider and two per confidential client.
	maxEntries = 1024
	// maxSignInEntries caps the memory half: two per server configuration in one engine.
	maxSignInEntries = 512
	// maxFileBytes bounds the whole file on both read and write.
	maxFileBytes = 8 << 20

	fileMode = 0o600
	dirMode  = 0o700
	fileName = "mcp-secrets.json"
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
var durableKey = regexp.MustCompile(`^kiro\.mcp\.(?:[0-9a-f]{64}\.(?:client|first-party-document-refused|tokens)|idp\.[0-9a-f]{64}\.session|client-secret(?:-issuer)?\.[0-9a-f]{64})$`)

// file is the on-disk shape: key → base64(value). A named field so an addition needs no
// format migration.
type file struct {
	Secrets map[string]string `json:"secrets"`
}

// Store is a process-global keyed credential store shared by every engine generation: KAS's
// key namespace is global, so a restarted engine reuses the first one's registration.
type Store struct {
	// Field order is govet fieldalignment's.
	// secrets is the persisted grant, mirrored in the file.
	secrets map[string]string
	// signIn holds every other key, never written.
	signIn map[string]string
	path   string
	// gen is the engine generation BeginGeneration last admitted, 0 before it; ended is set once EndGeneration ended it.
	gen   uint64
	mu    sync.RWMutex
	ended bool
}

// New opens (or creates) the store under configDir. A missing file is the first-run state;
// an unparseable one is moved aside and treated as empty (the credentials are re-derivable).
func New(configDir string) (*Store, error) {
	s := &Store{
		path:    filepath.Join(configDir, fileName),
		secrets: map[string]string{},
		signIn:  map[string]string{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	// The verdict on the NAME comes before any read: reading first would parse a planted
	// symlink's target and block forever in open(2) on a FIFO, on the boot path.
	if _, chErr := filemode.EnforceFile(s.path, fileMode); chErr != nil {
		if errors.Is(chErr, os.ErrNotExist) {
			return nil // first run
		}
		// An unverifiable mode FAILS the load: the 0600 is these tokens' whole protection. The
		// caller degrades to a nil store (per-spawn DCR), so boot is not aborted. The file is not
		// deleted: on a mode-widening filesystem that would destroy credentials every boot.
		return fmt.Errorf("refusing to use %s: its mode could not be verified as %#o, so the credentials in it may be readable by other users on this host: %w",
			fileName, fileMode, chErr)
	}
	// EnforceFile reads a FIFO's bits as compliant; OpenRegularNoFollow refuses non-regular files and
	// returns the descriptor the bytes are read from, so the object judged is the object read.
	fh, _, err := filesafe.OpenRegularNoFollow(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", fileName, err)
	}
	defer func() { _ = fh.Close() }()
	// ReadBoundedFile checks the size BEFORE allocating, so the bound holds against a file the
	// agent's shell can grow.
	data, err := filesafe.ReadBoundedFile(context.Background(), fh, maxFileBytes)
	if err != nil {
		return fmt.Errorf("read %s: %w", fileName, err)
	}
	var stored file
	if uErr := json.Unmarshal(data, &stored); uErr != nil {
		s.moveCorruptAside(uErr)
		return nil
	}
	for k, encoded := range stored.Secrets {
		if !durableKey.MatchString(k) {
			// The file holds only what Set persists; the next persist rewrites it without k.
			slog.Debug("secretstore: non-durable entry dropped", "key", k)
			continue
		}
		raw, dErr := base64.StdEncoding.DecodeString(encoded)
		if dErr != nil {
			// Drop the one unreadable entry, not the whole store: KAS re-derives what is missing.
			slog.Warn("secretstore: undecodable entry dropped; it will be re-derived",
				"key", k, "error", dErr)
			continue
		}
		s.secrets[k] = string(raw)
	}
	return nil
}

// moveCorruptAside renames an unparseable store aside; best-effort. The name carries a UTC
// timestamp and the PID so a second corruption cannot destroy the first forensic copy.
func (s *Store) moveCorruptAside(cause error) {
	corrupt := fmt.Sprintf("%s.corrupt.%s.%d",
		s.path,
		time.Now().UTC().Format("20060102-150405"),
		os.Getpid())
	if rErr := os.Rename(s.path, corrupt); rErr != nil {
		slog.Error("secretstore: preserve corrupt store failed",
			"path", s.path, "error", rErr, "parse_error", cause)
		return
	}
	slog.Warn("secretstore: store unparseable, moved aside; MCP credentials will be re-derived",
		"from", s.path, "to", corrupt, "parse_error", cause)
}

// Get returns the value for key and whether it was present, a miss for an ended generation. A miss
// is not an error: KAS treats it as "not registered yet".
func (s *Store) Get(gen uint64, key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.admitsLocked(gen) {
		return "", false
	}
	if durableKey.MatchString(key) {
		v, ok := s.secrets[key]
		return v, ok
	}
	v, ok := s.signIn[key]
	return v, ok
}

// Set stores value under key. A grant key persists the whole store, and a persist error is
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
	prev, had := s.secrets[key]
	s.secrets[key] = value
	if err := s.persistLocked(ctx); err != nil {
		// Roll the in-memory map back so it never claims a durability the disk lacks.
		if had {
			s.secrets[key] = prev
		} else {
			delete(s.secrets, key)
		}
		return err
	}
	return nil
}

// Delete removes key. Deleting an absent key is a no-op and not an error (the
// post-state the caller asked for already holds), and it does not write. An ended generation's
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
	prev, had := s.secrets[key]
	if !had {
		return nil
	}
	delete(s.secrets, key)
	if err := s.persistLocked(ctx); err != nil {
		s.secrets[key] = prev
		return err
	}
	return nil
}

// BeginGeneration admits engine generation gen, ending every earlier one, and drops every key held
// in memory, keeping the persisted grant. The caller runs it once per generation, before that
// engine can ask. Safe on a nil Store.
func (s *Store) BeginGeneration(gen uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen, s.ended = gen, false
	clear(s.signIn)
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

// ForgetIdentityProviderSessions deletes every organization provider key, persisted or in memory, for a provider
// whose issuer or client id changed or that was removed: KAS can never read one again. A persist failure keeps the
// persisted keys and is returned; the in-memory ones are dropped either way.
func (s *Store) ForgetIdentityProviderSessions(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.signIn, func(k, _ string) bool { return strings.HasPrefix(k, identityProviderKeyPrefix) })
	removed := map[string]string{}
	for k, v := range s.secrets {
		if strings.HasPrefix(k, identityProviderKeyPrefix) {
			removed[k] = v
			delete(s.secrets, k)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	if err := s.persistLocked(ctx); err != nil {
		maps.Copy(s.secrets, removed)
		return err
	}
	return nil
}

// Caller holds s.mu.
func (s *Store) persistLocked(ctx context.Context) error {
	encoded := make(map[string]string, len(s.secrets))
	for k, v := range s.secrets {
		encoded[k] = base64.StdEncoding.EncodeToString([]byte(v))
	}
	data, err := json.MarshalIndent(&file{Secrets: encoded}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", fileName, err)
	}
	if _, err := filesafe.WriteFile(ctx, s.path, data,
		filesafe.WithMode(fileMode), filesafe.WithMkdirMode(dirMode),
		filesafe.WithMaxBytes(maxFileBytes)); err != nil {
		return fmt.Errorf("write %s: %w", fileName, err)
	}
	return nil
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
