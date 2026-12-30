package push

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/asidefile"
	"github.com/cplieger/marotte/internal/jsonfault"
	"github.com/cplieger/marotte/internal/marotte"
)

// Seams: a test running as root cannot provoke EACCES or a failed rename.
var (
	readFile  = os.ReadFile
	moveAside = asidefile.Move
)

// errSubsUnread is Subscribe's refusal while push-subs.json is held.
var errSubsUnread = errors.New("the push subscription file could not be read, so this browser was not subscribed; " +
	"fix push-subs.json and restart marotte")

func (s *Service) keysPath() string { return filepath.Join(s.dir, "vapid-keys.json") }
func (s *Service) subsPath() string { return filepath.Join(s.dir, "push-subs.json") }

func (s *Service) loadKeys() {
	if s.adoptStoredKeys() {
		return
	}
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		slog.Error("push: generate VAPID keys", "error", err)
		s.healthy = false
		return
	}
	s.keys.PrivateKey = base64.RawURLEncoding.EncodeToString(priv.Bytes())
	s.keys.PublicKey = base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	//nolint:gosec // VAPID private key is persisted to a 0600-perm file for cross-restart continuity; see keysPath().
	data, marshalErr := json.MarshalIndent(s.keys, "", "  ")
	if marshalErr != nil {
		slog.Error("push: marshal VAPID keys", "error", marshalErr)
		s.healthy = false
		return
	}
	if _, saveErr := filesafe.WriteFile(context.Background(), s.keysPath(), data,
		filesafe.WithMode(0o600), filesafe.WithMkdirMode(0o700)); saveErr != nil {
		slog.Warn("push: persist VAPID keys failed", "error", saveErr)
	}
	ecdsaKey, decErr := s.decodeVAPIDPrivateKey()
	if decErr != nil {
		slog.Error("push: decode generated VAPID key", "error", decErr)
		s.healthy = false
		return
	}
	s.vapidPriv = ecdsaKey
	s.keysGenerated = true
	slog.Info("push: generated VAPID keys")
}

// adoptStoredKeys loads vapid-keys.json and reports whether loadKeys is done: the stored keypair adopted, or
// the file held because it could not be read. false means the caller must generate one.
//
// A held file stays untouched and push stays off for this boot, because a replacement keypair cannot sign for
// any stored subscription. An unusable file is moved aside before the caller writes a new one.
func (s *Service) adoptStoredKeys() bool {
	data, err := readFile(s.keysPath())
	if asidefile.Absent(err) {
		return false
	}
	if err != nil {
		slog.Error("push: read VAPID keys, push is off; fix its permissions and restart marotte",
			"error", err, "path", s.keysPath())
		s.healthy = false
		return true
	}
	unusable := s.adoptKeyPair(data)
	if unusable == nil {
		return true
	}
	s.keys = vapidKeys{}
	aside, mvErr := moveAside(s.keysPath())
	if mvErr != nil {
		slog.Error("push: stored VAPID keys unusable and could not be moved aside, push is off",
			"path", s.keysPath(), "error", unusable, "move_error", mvErr)
		s.healthy = false
		return true
	}
	slog.Error("push: stored VAPID keys unusable, generating a replacement",
		"path", s.keysPath(), "aside", aside, "error", unusable, "hint", pushResubscribeHint)
	return false
}

// adoptKeyPair takes the keypair in data as the service's own, or reports why it
// cannot sign. s.vapidPriv is set only on success.
//
// A file present but unable to sign is reported as unusable, so adoptStoredKeys
// moves it aside and the caller's generate-and-persist path heals it. Adopting a
// half-written {"publicKey":"…"} would leave every send dropped by preflightSend's
// health gate with no later boot able to repair it (invariant 6).
func (s *Service) adoptKeyPair(data []byte) error {
	if err := json.Unmarshal(data, &s.keys); err != nil {
		return errors.New(jsonfault.Reason(err))
	}
	switch {
	case s.keys.PublicKey == "":
		return errors.New("no public key")
	case s.keys.PrivateKey == "":
		return errors.New("no private key")
	}
	priv, err := s.decodeVAPIDPrivateKey()
	if err != nil {
		return fmt.Errorf("decode private key: %w", err)
	}
	s.vapidPriv = priv
	return nil
}

// reportOrphanedSubs states what a freshly generated keypair cost. Those
// subscriptions were signed against the key that just went away, so they answer
// 401/403 forever and nothing here can tell them from working ones — which is
// how push comes to be silently dead with no cause on the box.
//
// stored is the count loadSubs already read, so this costs no second read of push-subs.json.
func (s *Service) reportOrphanedSubs(stored int) {
	if !s.keysGenerated || stored == 0 {
		return
	}
	slog.Error("push: the new VAPID keypair orphaned every stored subscription",
		"count", stored, "hint", pushResubscribeHint)
}

// loadSubs reads push-subs.json. A missing file is the first-boot state. A file it cannot read is held (subsHeld),
// so no write replaces it; one it cannot parse is moved aside, and a failed move holds it.
func (s *Service) loadSubs() {
	data, err := readFile(s.subsPath())
	if asidefile.Absent(err) {
		return
	}
	if err != nil {
		slog.Error("push: read subs, holding the file; fix its permissions and restart marotte",
			"error", err, "path", s.subsPath())
		s.subsHeld = errSubsUnread
		return
	}
	var subs []marotte.PushSubscription
	if err := json.Unmarshal(data, &subs); err != nil {
		reason := fmt.Sprintf("parse %d bytes: %s", len(data), jsonfault.Reason(err))
		aside, mvErr := moveAside(s.subsPath())
		if mvErr != nil {
			slog.Error("push: subs unparseable and could not be moved aside, holding the file",
				"path", s.subsPath(), "error", reason, "move_error", mvErr)
			s.subsHeld = errSubsUnread
			return
		}
		slog.Error("push: subs unparseable, moved aside", "aside", aside, "error", reason)
		return
	}
	// Re-run the allowlist at load time so a prior looser ruleset
	// (or a manual edit of push-subs.json while the container was
	// stopped) can't resurrect an endpoint today's code would
	// reject at ingress.
	s.mu.Lock()
	for i, sub := range subs {
		if !isAllowedPushEndpoint(sub.Endpoint) {
			slog.Warn("push: dropping subscription with disallowed endpoint", "entry", i+1)
			continue
		}
		s.subs[sub.Endpoint] = sub
	}
	s.mu.Unlock()
	// Last, so the count comes off the read above rather than a second one. The
	// count is what was STORED, not what survived the allowlist: a replaced
	// keypair orphaned every one of them either way.
	s.reportOrphanedSubs(len(subs))
}

func (s *Service) saveSubsAsync(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	// Snapshot current subs under mu, then send to the writer goroutine.
	s.mu.Lock()
	subs := make([]marotte.PushSubscription, 0, len(s.subs))
	for _, sub := range s.subs {
		subs = append(subs, sub)
	}
	s.mu.Unlock()
	// Fire-and-forget: send to the writer goroutine without waiting.
	done := make(chan struct{})
	select {
	case s.saveCh <- saveRequest{subs: subs, done: done}:
	case <-s.lifetime.Done():
	}
}

// saveSubs sends the current subscription snapshot to the write loop
// and blocks until the write completes. Used by pruneStale where
// durability confirmation is needed before the next push cycle.
func (s *Service) saveSubs(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	subs := make([]marotte.PushSubscription, 0, len(s.subs))
	for _, sub := range s.subs {
		subs = append(subs, sub)
	}
	s.mu.Unlock()
	done := make(chan struct{})
	select {
	case s.saveCh <- saveRequest{subs: subs, done: done}:
		// The wait needs the service LIFETIME too: if Close() raced the send and writeLoop exited,
		// nothing closes `done` and this inflight.Go member hangs inflight.Wait(). A caller's ctx
		// cannot say whether the write loop is alive, which is why the lifetime is a field.
		select {
		case <-done:
		case <-s.lifetime.Done():
		}
	case <-s.lifetime.Done():
	}
}

func (s *Service) writeSubsSnapshot(subs []marotte.PushSubscription) {
	if s.subsHeld != nil {
		slog.Warn("push: subscriptions not persisted", "error", s.subsHeld)
		return
	}
	data, err := json.MarshalIndent(subs, "", "  ")
	if err != nil {
		slog.Error("push: marshal subscriptions", "error", err)
		return
	}
	if _, saveErr := filesafe.WriteFile(context.Background(), s.subsPath(), data,
		filesafe.WithMode(0o600), filesafe.WithMkdirMode(0o700)); saveErr != nil {
		slog.Warn("push: persist subscriptions failed", "error", saveErr)
	}
}

func (s *Service) decodeVAPIDPrivateKey() (*ecdsa.PrivateKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s.keys.PrivateKey)
	if err != nil {
		return nil, err
	}
	ecdhKey, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, err
	}
	// Convert ecdh.PrivateKey to ecdsa.PrivateKey for JWT signing.
	ecdsaKey, err := ecdhToECDSA(ecdhKey)
	if err != nil {
		return nil, err
	}
	return ecdsaKey, nil
}
