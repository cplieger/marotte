package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/ssrf/v2"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// pushDebounce is the per-subject quiet window; pushBodyCap caps title+body so an
// oversize send is not silently rejected by the vendor.
const (
	pushDebounce    = 5 * time.Second
	pushResponseCap = 64 << 10 // 64 KiB — vendors return tiny bodies
	pushBodyCap     = 3000     // title+body ceiling; pre-pad room under 4096 record
	pushFanOutLimit = 3        // max concurrent push sends per notification

	pushMaxAttempts = 3 // total tries for a retryable delivery failure

	// pushClientTimeout stays above ssrf.SafeTransport's 13 s HTTP/2 PING window: under
	// it, a send on a silent connection gives up first and the next send reuses the conn.
	pushClientTimeout = 15 * time.Second

	// debounceHighWater is when preflightSend prunes expired debounce entries: per-subject
	// keys would otherwise grow one slot per chat and PR ever notified about.
	debounceHighWater = 64
)

// Not a legal subject spelling (chat ids have no space, PR keys start `pr:`).
const pushSubjectGlobal = "<workspace global>"

// pushDebounceKey is what a quiet window belongs to: one KIND about one SUBJECT. A
// kind-only window drops a second subject's send (the poller has already advanced its
// `seen` state), so coalescing two subjects is data loss.
type pushDebounceKey struct {
	kind    marotte.PushKind
	subject string
}

func debounceKey(kind marotte.PushKind, subject marotte.PushSubject) pushDebounceKey {
	switch {
	case subject.ChatID != "":
		return pushDebounceKey{kind: kind, subject: string(subject.ChatID)}
	case subject.Key != "":
		return pushDebounceKey{kind: kind, subject: subject.Key}
	default:
		return pushDebounceKey{kind: kind, subject: pushSubjectGlobal}
	}
}

// Retry timing for a 429/5xx. Vars so a test can collapse the ladder. The budget is the
// notification's USEFULNESS window: a delivery landing later is worse than none.
var (
	pushRetryBudget = 60 * time.Second
	pushRetryBase   = 1 * time.Second
)

type vapidKeys struct {
	PrivateKey string `json:"privateKey"`
	PublicKey  string `json:"publicKey"`
}

// Service manages push subscriptions and sends notifications.
type Service struct {
	// lifetime is the service's OWN child of New's ctx: the writeLoop-liveness signal.
	// Merging it with a caller's ctx reopens a shutdown hang (see persist.go's guarded waits).
	lifetime context.Context
	// subsHeld is non-nil while push-subs.json is held unread: every write refuses. Set in New
	// before the write loop starts and never changed, so it is read without mu.
	subsHeld      error
	saveCh        chan saveRequest
	writeLoopDone chan struct{}
	cancel        context.CancelFunc
	client        *http.Client
	lastPush      map[pushDebounceKey]time.Time
	subs          map[string]marotte.PushSubscription
	prefs         map[marotte.PushKind]bool
	keys          vapidKeys
	vapidPriv     *ecdsa.PrivateKey
	// presence is the ledger's input: each profile's liveness and its pages' views. nil reads
	// every profile gone, so every subscription is pushed at raise: the fail-open direction.
	presence *Presence
	// suppressed counts per kind, for the test-only probe, the notices a present profile was not
	// pushed at raise; zero while presence shows attended profiles means the tags are not matching.
	suppressed map[marotte.PushKind]*atomic.Uint64
	subject    string
	dir        string
	// frames publishes the page's notification frame; set once before the first Raise.
	frames func(marotte.ChatID, marotte.NotificationPayload)
	// ledger holds every undelivered notice (ledger.go).
	ledger  ledger
	mu      sync.Mutex
	healthy bool
	// keysGenerated records that loadKeys minted a new keypair (every stored subscription is
	// now undeliverable). Unguarded: New sets and reads it before the write loop starts.
	keysGenerated bool
}

// saveRequest pairs a subscription snapshot with a done channel
// so the caller can wait for the write to complete.
type saveRequest struct {
	done chan struct{}
	subs []marotte.PushSubscription
}

// Option configures a Service at construction.
type Option func(*Service)

// WithPresence wires the presence table the ledger reads. Absent, every subscription is pushed at raise.
func WithPresence(p *Presence) Option {
	return func(s *Service) { s.presence = p }
}

// New creates a Service, loads persisted subscriptions and preferences, and starts the
// write loop. subject is the VAPID subject. ctx is the service's lifetime and is required.
func New(ctx context.Context, configDir, subject string, opts ...Option) *Service {
	ctx, cancel := context.WithCancel(ctx)
	prefs := make(map[marotte.PushKind]bool, len(kindRegistry))
	suppressed := make(map[marotte.PushKind]*atomic.Uint64, len(kindRegistry))
	for _, kr := range kindRegistry {
		prefs[kr.Kind] = kr.DefaultOn
		suppressed[kr.Kind] = new(atomic.Uint64)
	}
	s := &Service{
		subs:          make(map[string]marotte.PushSubscription),
		lastPush:      make(map[pushDebounceKey]time.Time),
		suppressed:    suppressed,
		subject:       subject,
		dir:           configDir,
		lifetime:      ctx,
		cancel:        cancel,
		prefs:         prefs,
		saveCh:        make(chan saveRequest, 1),
		writeLoopDone: make(chan struct{}),
		healthy:       true,
	}
	for _, o := range opts {
		o(s)
	}
	// isAllowedPushEndpoint is the name-based gate; ssrf.SafeTransport re-validates the
	// connected IP (DNS rebinding), and CheckRedirect re-checks the allowlist on every hop.
	pushTransport := ssrf.SafeTransport(
		ssrf.WithAllowedPorts(443),
	)
	pushTransport.MaxIdleConnsPerHost = 2
	pushTransport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	s.client = &http.Client{
		Timeout:       pushClientTimeout,
		Transport:     pushTransport,
		CheckRedirect: ssrf.SafeRedirectPolicy(checkPushRedirect),
	}
	s.loadKeys()
	s.loadSubs()
	s.loadPreferences(s.lifetime)
	go s.writeLoop()
	s.mu.Lock()
	n := len(s.subs)
	s.mu.Unlock()
	slog.Info("push: ready", "subscribers", n, "healthy", s.healthy)
	return s
}

// checkPushRedirect keeps a push service's redirect on the allowlist and strips the Referer
// net/http sets to the previous hop's URL: an endpoint's path is the subscription's capability
// token, so the Referer would hand it to the next host.
func checkPushRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("push: too many redirects")
	}
	if !isAllowedPushEndpoint(req.URL.String()) {
		return errors.New("push: redirect to non-allowed host")
	}
	req.Header.Del("Referer")
	return nil
}

// Close cancels in-flight pushes and waits for the write loop to drain pending saves.
func (s *Service) Close() {
	s.cancel()
	s.ledger.stop()
	<-s.writeLoopDone
}

// publicKey returns the VAPID public key used for push subscription registration.
func (s *Service) publicKey() string { return s.keys.PublicKey }

// SetPreferences sets the enabled flag of each kind prefs names; a kind it omits keeps its flag.
func (s *Service) SetPreferences(prefs map[marotte.PushKind]bool) {
	s.mu.Lock()
	maps.Copy(s.prefs, prefs)
	s.mu.Unlock()
}

// Preferences returns a copy of the per-kind enabled flags the service enforces now.
func (s *Service) Preferences() map[marotte.PushKind]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.prefs)
}

// Subscribe registers a push subscription endpoint. Duplicate endpoints are silently overwritten. It refuses,
// registering nothing, while push-subs.json is held because this boot could not read it.
func (s *Service) Subscribe(sub marotte.PushSubscription) error {
	if s.subsHeld != nil {
		return s.subsHeld
	}
	s.mu.Lock()
	s.subs[sub.Endpoint] = sub
	s.mu.Unlock()
	s.saveSubsAsync(s.lifetime)
	// Log only the host: the URL path carries the per-subscriber token.
	host := "unknown"
	if u, err := url.Parse(sub.Endpoint); err == nil && u.Host != "" {
		host = u.Host
	}
	slog.Info("push: subscribed", "host", host)
	return nil
}

// unsubscribe removes the subscription for the given push endpoint.
func (s *Service) unsubscribe(endpoint string) {
	s.mu.Lock()
	delete(s.subs, endpoint)
	s.mu.Unlock()
	s.saveSubsAsync(s.lifetime)
}

// HasSubscribers reports whether any push subscriptions are currently registered.
func (s *Service) HasSubscribers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs) > 0
}

// Wants reports whether a send of kind would pass the service's own gates: the
// service is healthy, the kind is registered and enabled, and a subscription exists
// to receive it. The presence filter is not consulted, because a profile that reads
// present is a reader rather than a reason to withhold the event.
func (s *Service) Wants(kind marotte.PushKind) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.healthy && kind.Valid() && s.prefs[kind] && len(s.subs) > 0
}

// kindRegistry is the single source of truth for push kinds (validated against
// marotte.PushKind.Valid at init). An empty SettingsKey is an unsilenceable floor
// (PushKindPermission only); keyed entries take their defaults from settings.Default*.
var kindRegistry = []KindPref{
	{marotte.PushKindAgentFinished, settings.KeyNotifyAgentFinished, settings.DefaultNotifyAgentFinished},
	{marotte.PushKindPRStatus, settings.KeyNotifyPRStatus, settings.DefaultNotifyPRStatus},
	{marotte.PushKindRunOutcome, settings.KeyNotifyRunOutcome, settings.DefaultNotifyRunOutcome},
	{marotte.PushKindSignIn, settings.KeyNotifySignIn, settings.DefaultNotifySignIn},
	{marotte.PushKindBotRule, settings.KeyNotifyBotRule, settings.DefaultNotifyBotRule},
	{marotte.PushKindPermission, "", true},
}

// KindPref is one registered kind. Exported so the settings write path can
// derive its preference map from this registry instead of keeping a third
// hand-maintained copy beside marotte.pushKinds.
type KindPref struct {
	Kind        marotte.PushKind
	SettingsKey string
	DefaultOn   bool
}

// Kinds returns the registered kinds and their settings keys. A caller
// wanting only the configurable ones filters on a non-empty SettingsKey.
// Returns a copy so no consumer can reorder or extend the registry.
func Kinds() []KindPref { return slices.Clone(kindRegistry) }

func init() {
	if err := validateKindRegistry(kindRegistry); err != nil {
		panic("push: " + err.Error())
	}
}

// validateKindRegistry enforces the two rules the registry's types cannot: the
// registry must agree with marotte.PushKind.Valid(), and an empty SettingsKey
// (an unconfigurable floor) is legal only for the permission kind, and only
// when DefaultOn — otherwise a forgotten key would silently ship a
// permanently-on, unwritable toggle.
func validateKindRegistry(entries []KindPref) error {
	for _, kr := range entries {
		if !kr.Kind.Valid() {
			return errors.New("kindRegistry contains invalid PushKind: " + string(kr.Kind))
		}
		if kr.SettingsKey != "" {
			continue
		}
		if kr.Kind != marotte.PushKindPermission {
			return errors.New("kindRegistry entry " + string(kr.Kind) +
				" declares no settings key; only the permission floor may omit one")
		}
		if !kr.DefaultOn {
			return errors.New("the keyless permission floor must be DefaultOn: " +
				"an unanswered ask blocks the turn")
		}
	}
	return nil
}

// The single writer goroutine.
func (s *Service) writeLoop() {
	defer close(s.writeLoopDone)
	for {
		select {
		case req, ok := <-s.saveCh:
			if !ok {
				return
			}
			s.writeSubsSnapshot(req.subs)
			close(req.done)
		case <-s.lifetime.Done():
			for {
				select {
				case req := <-s.saveCh:
					s.writeSubsSnapshot(req.subs)
					close(req.done)
				default:
					return
				}
			}
		}
	}
}

func (s *Service) loadPreferences(ctx context.Context) {
	// Read without holding mu: settings.Read does disk I/O. An unreadable file resolves every kind's default.
	d, _, err := settings.Read(ctx, s.dir)
	if err != nil && ctx.Err() == nil {
		slog.Warn("settings: read config.json for notification preferences", "error", err)
	}
	local := ResolvePreferences(d)
	s.mu.Lock()
	s.prefs = local
	s.mu.Unlock()
}

// ResolvePreferences resolves every registered kind's enabled flag from d: the per-kind toggles,
// then the master switch. A missing or undecodable value takes the kind's kindRegistry default.
func ResolvePreferences(d settings.Document) map[marotte.PushKind]bool {
	prefs := make(map[marotte.PushKind]bool, len(kindRegistry))
	for _, kr := range kindRegistry {
		if kr.SettingsKey == "" {
			prefs[kr.Kind] = kr.DefaultOn
			continue
		}
		prefs[kr.Kind] = settings.LookupOr(d, kr.SettingsKey, kr.DefaultOn)
	}
	// The master switch is applied LAST so nothing re-widens it. Only an explicit false
	// zeroes: its default is off while each kind has its own, so absent is not a decision.
	if enabled := settings.LookupOr(d, settings.KeyNotificationsEnabled, true); !enabled {
		for kind := range prefs {
			prefs[kind] = false
		}
	}
	return prefs
}
