package push

import (
	"cmp"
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

// Service manages push subscriptions and sends notifications.
type Service struct {
	set      *settings.Store
	lifetime context.Context
	file     file
	sealer   keys
	cancel   context.CancelFunc
	client   *http.Client
	lastPush map[pushDebounceKey]time.Time
	subs     map[string]marotte.PushSubscription
	prefs    map[marotte.PushKind]bool
	// vapid is the pair that signs, nil while push is off.
	vapid atomic.Pointer[vapidPair]
	// presence is the ledger's input: each profile's liveness and its pages' views. nil reads
	// every profile gone, so every subscription is pushed at raise: the fail-open direction.
	presence *Presence
	// suppressed counts per kind, for the test-only probe, the notices a present profile was not
	// pushed at raise; zero while presence shows attended profiles means the tags are not matching.
	suppressed map[marotte.PushKind]*atomic.Uint64
	// frames publishes the page's notification frame; set once before the first Raise.
	frames func(marotte.ChatID, marotte.NotificationPayload)
	// ledger holds every undelivered notice (ledger.go).
	ledger ledger
	// devices is held while a device is saved or deleted, so subs and the file change in one order. mu is taken inside it.
	devices sync.Mutex
	mu      sync.Mutex
}

// Option configures a Service at construction.
type Option func(*Service)

// WithPresence wires the presence table the ledger reads. Absent, every subscription is pushed at raise.
func WithPresence(p *Presence) Option {
	return func(s *Service) { s.presence = p }
}

// noContact is the contact when nobody set one: a push service wants one, and Apple's wants an address.
const noContact = "mailto:marotte@noreply.invalid"

// contact is whom a push service writes to about what marotte sends.
func (s *Service) contact() string { return cmp.Or(s.set.Now().VapidSubject, noContact) }

// New creates a Service with the saved key, devices and preferences. ctx is the service's
// lifetime and is required; f stays open until Close has returned.
func New(ctx context.Context, set *settings.Store, f file, k keys, opts ...Option) *Service {
	ctx, cancel := context.WithCancel(ctx)
	suppressed := make(map[marotte.PushKind]*atomic.Uint64, len(kindRegistry))
	for _, kr := range kindRegistry {
		suppressed[kr.Kind] = new(atomic.Uint64)
	}
	s := &Service{
		set:        set,
		file:       f,
		sealer:     k,
		subs:       make(map[string]marotte.PushSubscription),
		lastPush:   make(map[pushDebounceKey]time.Time),
		suppressed: suppressed,
		lifetime:   ctx,
		cancel:     cancel,
		prefs:      ResolvePreferences(set.Now()),
	}
	for _, o := range opts {
		o(s)
	}
	pushTransport := ssrf.SafeTransport(
		ssrf.WithAllowedPorts(443),
	)
	pushTransport.MaxIdleConnsPerHost = 2
	pushTransport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	s.client = &http.Client{
		Timeout:   pushClientTimeout,
		Transport: pushTransport,
		// A hop's Referer would be the previous URL, whose path is the subscription's
		// capability token; ssrf's policy deletes it (TestPushRedirectCarriesNoEndpoint).
		CheckRedirect: ssrf.SafeRedirectPolicy(checkPushRedirect),
	}
	if err := s.Reload(ctx); err != nil {
		slog.Error("push: the key or the devices cannot be read, so push is off", "error", err)
	}
	return s
}

// Reload reads the key and the devices while push is off, once the key file is another one.
func (s *Service) Reload(ctx context.Context) error {
	s.devices.Lock()
	defer s.devices.Unlock()
	if s.vapid.Load() != nil {
		return nil
	}
	err := s.load(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	slog.Info("push: ready", "subscribers", len(s.subs), "healthy", s.vapid.Load() != nil)
	return err
}

func checkPushRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("push: too many redirects")
	}
	if !isAllowedPushEndpoint(req.URL.String()) {
		return errors.New("push: redirect to non-allowed host")
	}
	return nil
}

// Close cancels in-flight pushes.
func (s *Service) Close() {
	s.cancel()
	s.ledger.stop()
}

// publicKey returns the VAPID public key used for push subscription registration.
func (s *Service) publicKey() string {
	if pair := s.vapid.Load(); pair != nil {
		return pair.public
	}
	return ""
}

// vapidPair is the key pair the push services know marotte by.
type vapidPair struct {
	signs  *ecdsa.PrivateKey
	public string
}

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

// hostOf is the host of an endpoint, for the log: the path carries the browser's token.
func hostOf(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		return u.Host
	}
	return "unknown"
}

// HasSubscribers reports whether any push subscriptions are currently registered.
func (s *Service) HasSubscribers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs) > 0
}

// Wants reports whether a send of kind would pass the service's own gates: the
// service has its key, the kind is registered and enabled, and a subscription exists
// to receive it. The presence filter is not consulted, because a profile that reads
// present is a reader rather than a reason to withhold the event.
func (s *Service) Wants(kind marotte.PushKind) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vapid.Load() != nil && kind.Valid() && s.prefs[kind] && len(s.subs) > 0
}

// kindRegistry is the single source of truth for push kinds.
var kindRegistry = []KindPref{
	{marotte.PushKindAgentFinished, func(n *marotte.NotificationSettings) bool { return n.NotifyAgentFinished }},
	{marotte.PushKindPRStatus, func(n *marotte.NotificationSettings) bool { return n.NotifyPRStatus }},
	{marotte.PushKindRunOutcome, func(n *marotte.NotificationSettings) bool { return n.NotifyRunOutcome }},
	{marotte.PushKindSignIn, func(n *marotte.NotificationSettings) bool { return n.NotifySignIn }},
	{marotte.PushKindBotRule, func(n *marotte.NotificationSettings) bool { return n.NotifyBotRule }},
	{marotte.PushKindBotSetup, func(n *marotte.NotificationSettings) bool { return n.NotifyBotSetup }},
	{marotte.PushKindPermission, nil},
}

// KindPref is one registered kind and its switch, nil for the permission ask: a turn waits for its answer, so only the
// master switch silences it.
type KindPref struct {
	Kind marotte.PushKind
	On   func(*marotte.NotificationSettings) bool
}

// Kinds returns a copy of the registered kinds.
func Kinds() []KindPref { return slices.Clone(kindRegistry) }

// ResolvePreferences says of every kind whether it is on: its own switch, and the master switch over all of them.
func ResolvePreferences(v *settings.Values) map[marotte.PushKind]bool {
	prefs := make(map[marotte.PushKind]bool, len(kindRegistry))
	for _, kr := range kindRegistry {
		prefs[kr.Kind] = v.NotificationsEnabled && (kr.On == nil || kr.On(&v.NotificationSettings))
	}
	return prefs
}
