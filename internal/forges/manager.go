// Manager holds every forge connection in memory, one immutable value per id
// replaced whole by its one writer path, and writes each change the store's
// record must carry before it is shown.

package forges

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/keylock"
	"github.com/cplieger/marotte/internal/logsafe"
)

// Change is what Manager's notify is told: which connection changed, and
// whether its account was replaced.
type Change struct {
	// ID is "" when every row may have changed (a healed Load).
	ID string
	// AccountChanged is a sign-in or a sign-out: state keyed by ID's account
	// is dropped.
	AccountChanged bool
}

// clientOpener is forgeapi.Open, the seam a test replaces to count or refuse clients.
type clientOpener func(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error)

// Manager owns the configured forge connections. Lock order: an id lock, then
// persist, then mu; gitMu is taken with no other lock held, then mu under it.
type Manager struct {
	notify     func(context.Context, Change)
	executable func() (string, error)
	open       clientOpener
	// attempts is the attempt hook each opened connection gets, by id; nil installs none.
	attempts func(conn string) forgeapi.AttemptHook
	conns    map[string]*connection
	lists    *listCaches
	tickets  *mergeTickets
	// store is nil exactly while health names why it could not be opened.
	store creds.Store
	// custody is the file store, the key file and the Connectors store was
	// opened with, which Close releases; nil until one opened.
	custody *credentialStore
	// health is "" while the store is usable, else why not; every row then
	// reads unusable. lastHealth is the last verdict logged.
	health     string
	lastHealth string
	configDir  string
	// locks is the per-connection lock every change takes, held across that
	// change's own I/O. Built in NewManager; a nil set panics on its first lock.
	locks     *keylock.Set[string]
	extraOpts []forgeapi.Option
	deadlines mutationDeadlines
	persist   sync.Mutex
	gitMu     sync.Mutex
	mu        sync.RWMutex
}

// connection is one live connection. It is never modified once installed:
// every change installs a new value.
type connection struct {
	conn   *forgeapi.Client
	src    *creds.StoredSource
	status status
	login  string
	email  string
	// cursor is the client's status-read rotation, carried to the next client
	// built in this process. It is never stored: a settings write moves the
	// connection's version, and a device sign-in in progress is bound to the
	// version it started on.
	cursor forgeapi.RotationCursor
	// durable is the settings the record holds.
	durable storedSettings
	spec    connectionSpec
	// binding is the record's credential lineage, which a new sign-in replaces.
	binding uint64
}

// account names c's sign-in: every cache entry is read through it, so a reply
// read through an older sign-in is told apart.
func (c *connection) account() string {
	if c.binding == 0 {
		return ""
	}
	return strconv.FormatUint(c.binding, 10)
}

type statusKind uint8

const (
	statusOK statusKind = iota
	statusRetrying
	statusRefused
	statusReconnect
)

type status struct {
	checkedAt time.Time
	// fault is nil exactly when kind is statusOK.
	fault *fault
	kind  statusKind
}

type fault struct {
	// retryAt is the check's end plus the answer's Retry-After, zero when it
	// named no wait. Absolute, so a renewed wait changes the view signature.
	retryAt time.Time
	message string
	code    string
	kind    string
	needs   string
}

const (
	reconnectReason  = "the forge refused the stored credential at its last check. Sign in to this forge again"
	refusedReason    = "the forge refused this account at its last check"
	unopenableReason = "the stored credential does not open under the forge key file. Sign in to this forge again"
	storeReadReason  = "the forge credential store could not be read (%s)"
)

// endReasons words why the store reads a record as needing a new sign-in.
var endReasons = map[creds.EndReason]string{
	creds.EndExpired:       "the stored token has expired. Sign in to this forge again",
	creds.EndCannotRefresh: "the stored credential cannot be renewed. Sign in to this forge again",
	creds.EndGrantLapsed:   "the stored sign-in can no longer be renewed: its renewal expired. Sign in to this forge again",
	creds.EndSpent:         "the stored sign-in's renewal was lost while it was being renewed. Sign in to this forge again",
	creds.EndRefused:       "the forge refused to renew the stored sign-in. Sign in to this forge again",
}

// errConnectionUnusable marks every connection while the credential store
// cannot be used.
var errConnectionUnusable = errors.New("forges: connection unusable")

const codeConnectionUnusable = "connection_unusable"

// NewManager builds a Manager over the credential store in configDir; Load
// reads it. notify is required: it is told every change a
// mutation, a check or a healing Load makes, and must not block.
func NewManager(configDir string, notify func(context.Context, Change)) *Manager {
	m := &Manager{
		notify:     notify,
		executable: resolvedExecutable,
		open:       forgeapi.Open,
		conns:      map[string]*connection{},
		lists:      newListCaches(),
		tickets:    newMergeTickets(),
		configDir:  configDir,
		deadlines:  mutationDeadlines{total: mutationDeadline, reserve: durableReserve},
		locks:      keylock.New(cmp.Compare[string]),
	}
	return m
}

// ObserveAttempts installs observe's hook on every connection opened after it.
// Call it before Load.
func (m *Manager) ObserveAttempts(observe func(conn string) forgeapi.AttemptHook) {
	m.attempts = observe
}

// connOpts is the options a loaded or signed-in connection's client takes beyond openConn's own.
func (m *Manager) connOpts(spec *connectionSpec) []forgeapi.Option {
	if m.attempts == nil {
		return m.extraOpts
	}
	return slices.Concat(m.extraOpts, []forgeapi.Option{forgeapi.WithAttemptHook(m.attempts(spec.ID))})
}

// Shutdown cancels every forge read m started behind a caller (a cache fill or
// revalidation), and blocks until each has returned or ctx ends, answering
// ctx's error then. After it a listing the cache cannot answer fails with no
// forge read; the rest of m stays usable.
func (m *Manager) Shutdown(ctx context.Context) error {
	return m.lists.fills.close(ctx)
}

// Close closes the credential store, waiting for a refresh in flight to
// write its outcome, then the key file its Sealer reads. Call it once every
// user of m has stopped: a credential read after it answers creds.ErrClosed.
func (m *Manager) Close() error {
	m.mu.Lock()
	cs := m.custody
	m.custody = nil
	m.mu.Unlock()
	if cs == nil {
		return nil
	}
	return cs.close()
}

// OldRecordFile is the earlier store's credentials.json while anything is at
// its path, "" otherwise: its tokens stay live at the forge until revoked.
func (m *Manager) OldRecordFile() string {
	m.mu.RLock()
	cs := m.custody
	m.mu.RUnlock()
	if cs == nil || cs.oldRecordFile == "" {
		return ""
	}
	if _, err := os.Lstat(cs.oldRecordFile); errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return cs.oldRecordFile
}

// MakeID returns the canonical ID for a kind+host pair, the kind's default
// host standing in for an empty one.
func MakeID(kind Kind, host string) string {
	if host == "" {
		host = kind.defaultHost()
	}
	return keyenc.Join(string(kind), host)
}

func reconnectStatus(message string) status {
	return status{kind: statusReconnect, fault: &fault{
		message: message, code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindUnauthorized.String(),
	}}
}

func decode(st standing) status {
	switch st {
	case standingReconnect:
		return reconnectStatus(reconnectReason)
	case standingRefused:
		return status{kind: statusRefused, fault: &fault{message: refusedReason, kind: forgeapi.KindForbidden.String()}}
	case standingUsable:
	}
	return status{}
}

func standingOf(s *status) standing {
	switch s.kind {
	case statusRefused:
		return standingRefused
	case statusReconnect:
		return standingReconnect
	case statusOK, statusRetrying:
	}
	return standingUsable
}

func encode(c *connection) storedSettings {
	return storedSettings{connectionSpec: c.spec, Standing: standingOf(&c.status)}
}

func (c *connection) persisted() bool { return reflect.DeepEqual(encode(c), c.durable) }

func (k statusKind) usable() bool { return k == statusOK || k == statusRetrying }

// usable is the one test of whether a reader may send a request through c.
// The caller holds mu.
func (m *Manager) usable(c *connection) bool {
	return m.health == "" && c.conn != nil && c.status.kind.usable()
}

func viewOf(c *connection) ConfiguredForge {
	v := ConfiguredForge{
		ID: c.spec.ID, Kind: c.spec.Kind, Host: c.spec.Host, Username: c.login, Email: c.email,
		Account: c.account(), OwnerScopes: c.spec.OwnerScopes, Status: forgeConnected,
	}
	if !c.status.checkedAt.IsZero() {
		v.CheckedAt = c.status.checkedAt.UnixMilli()
	}
	switch c.status.kind {
	case statusOK:
		return v
	case statusRetrying:
		v.Status = forgeRetrying
	case statusRefused:
		v.Status = forgeRefused
	case statusReconnect:
		v.Status = forgeReconnect
	}
	f := c.status.fault
	v.Error = &ForgeError{Message: logsafe.Field(f.message), Code: f.code, Kind: f.kind, Needs: logsafe.Field(f.needs)}
	if !f.retryAt.IsZero() {
		v.Error.RetryAt = f.retryAt.UnixMilli()
	}
	return v
}

// signature is what a change notifies on: the view less CheckedAt, so a check
// whose only news is its timestamp notifies nothing.
func signature(v *ConfiguredForge) ConfiguredForge {
	s := *v
	s.CheckedAt = 0
	return s
}

// List answers every connection's view, ordered by kind then host, a total
// order since kind and host make the unique id. It reads memory only.
func (m *Manager) List() []ConfiguredForge {
	m.mu.RLock()
	out := make([]ConfiguredForge, 0, len(m.conns))
	for _, c := range m.conns {
		out = append(out, viewOf(c))
	}
	m.mu.RUnlock()
	slices.SortFunc(out, func(a, b ConfiguredForge) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Host, b.Host))
	})
	return out
}

// view answers connection id's view, and false when it has no row.
func (m *Manager) view(id string) (ConfiguredForge, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.conns[id]
	if !ok {
		return ConfiguredForge{}, false
	}
	return viewOf(c), true
}

// storeError is why the credential store cannot be used, "" while it can: with
// no store there is no row to carry it.
func (m *Manager) storeError() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.health
}

// healthy reports whether persistence is usable, which every mutation needs.
func (m *Manager) healthy() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.health == ""
}

// current answers id's live connection, nil when it has none, with the shared
// health and store it is read under.
func (m *Manager) current(id string) (cur *connection, health string, store creds.Store) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.conns[id], m.health, m.store
}

// readHandle is what one reader sends its requests through: a usable
// connection's client and the identity the reply is tagged with.
type readHandle struct {
	core    *forgeapi.Client
	cred    forgeapi.CredentialSource
	id      string
	account string
	login   string
	host    string
	apiBase string
	webBase string
	kind    Kind
	owners  []string
	family  forgeapi.Family
}

func handleOf(c *connection) readHandle {
	return readHandle{
		core: c.conn, cred: c.src.Committed(), id: c.spec.ID, account: c.account(), login: c.login, host: c.spec.Host,
		apiBase: c.spec.APIBaseURL, webBase: c.spec.webBase(), kind: c.spec.Kind, owners: c.spec.OwnerScopes,
		family: c.spec.Kind.family(),
	}
}

// reader answers connection id's handle: errConnectionUnusable while
// persistence is unusable, errNotLoggedIn when it has no row or its row serves
// no request.
func (m *Manager) reader(id string) (readHandle, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.health != "" {
		return readHandle{}, fmt.Errorf("%w: %s", errConnectionUnusable, m.health)
	}
	c, ok := m.conns[id]
	if !ok || !m.usable(c) {
		return readHandle{}, fmt.Errorf("%w: %s", errNotLoggedIn, id)
	}
	return handleOf(c), nil
}

// readers answers the handle of every usable connection, ordered by id.
func (m *Manager) readers() []readHandle {
	m.mu.RLock()
	out := make([]readHandle, 0, len(m.conns))
	for _, c := range m.conns {
		if m.usable(c) {
			out = append(out, handleOf(c))
		}
	}
	m.mu.RUnlock()
	slices.SortFunc(out, func(a, b readHandle) int { return cmp.Compare(a.id, b.id) })
	return out
}

// install swaps next in for id in memory only, for a change the record
// already holds.
func (m *Manager) install(id string, next *connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.conns[id] = next
}

// settingsAttempts bounds commit's writes: a write that loses only to a token
// refresh is built again over the refreshed record.
const settingsAttempts = 3

var errConnectionChanged = errors.New("this connection was signed in again or removed meanwhile. Reload it and try again")

const codeConnectionChanged = "connection_changed"

// commit is the settings writer of a connection already signed in: next's
// settings replace those of the record under id, which must still hold next's
// binding, then next is installed. A failed write installs nothing.
func (m *Manager) commit(ctx context.Context, id string, next *connection) error {
	data, err := settingsOf(&next.spec, standingOf(&next.status))
	if err != nil {
		return err
	}
	set, err := creds.NewSettings(data)
	if err != nil {
		return err
	}
	for range settingsAttempts {
		done, err := m.replaceSettings(id, next, set)
		if !errors.Is(err, creds.ErrRefreshInFlight) {
			if err == nil && !done {
				continue
			}
			return err
		}
		m.mu.RLock()
		store := m.store
		m.mu.RUnlock()
		if err := store.AwaitRefresh(ctx, id); err != nil {
			return err
		}
	}
	return errConnectionChanged
}

// replaceSettings is one of commit's writes, under persist so no Load
// rebuilds the map between the write and the install. It answers false where
// the record moved between its read and its write.
func (m *Manager) replaceSettings(id string, next *connection, set creds.Settings) (bool, error) {
	m.persist.Lock()
	defer m.persist.Unlock()
	m.mu.RLock()
	store, health := m.store, m.health
	m.mu.RUnlock()
	if health != "" {
		return false, fmt.Errorf("%w: %s", errConnectionUnusable, health)
	}
	e, err := store.LoadSettled(id)
	if err != nil {
		return false, err
	}
	if !e.Present || e.Record.Binding != next.binding {
		return false, errConnectionChanged
	}
	rec := e.Record
	rec.Settings = set
	if _, ok, err := store.Replace(id, e.Record, rec); err != nil || !ok {
		return false, err
	}
	next.durable = encode(next)
	m.install(id, next)
	return true, nil
}

// Load reads the credential store and replaces every connection with what it
// holds. It never notifies; the keeper's reload does.
func (m *Manager) Load(ctx context.Context) { m.load(ctx) }

// reload is the keeper's Load while persistence is unusable: it notifies once
// when health or any row's view changed.
func (m *Manager) reload(ctx context.Context) {
	if m.load(ctx) {
		m.notify(ctx, Change{})
	}
}

func (m *Manager) load(ctx context.Context) (changed bool) {
	m.persist.Lock()
	m.mu.RLock()
	store, before, wasHealth := m.store, m.signaturesLocked(), m.health
	m.mu.RUnlock()
	built := m.build(ctx, store)
	m.mu.Lock()
	old := m.conns
	m.store, m.health, m.conns = built.store, built.health, built.conns
	if built.custody != nil {
		m.custody = built.custody
	}
	changed = wasHealth != m.health || !reflect.DeepEqual(before, m.signaturesLocked())
	logHealth := m.health != "" && m.health != m.lastHealth
	m.lastHealth = m.health
	m.mu.Unlock()
	m.persist.Unlock()
	if logHealth {
		slog.Error("forges: forge persistence unusable; every connection waits until it is repaired",
			"reason", built.health)
	}
	for _, c := range old {
		if c.conn != nil {
			c.conn.Close()
		}
	}
	m.reconcileGit(ctx)
	return changed
}

// signaturesLocked is every row's signature. The caller holds mu.
func (m *Manager) signaturesLocked() map[string]ConfiguredForge {
	out := make(map[string]ConfiguredForge, len(m.conns))
	for id, c := range m.conns {
		v := viewOf(c)
		out[id] = signature(&v)
	}
	return out
}

type built struct {
	store   creds.Store
	custody *credentialStore
	conns   map[string]*connection
	health  string
}

// build is one Load's read, run under persist with no client of the current
// map touched. A store that cannot be opened or read answers no row and the
// reason, which the forges list carries.
func (m *Manager) build(ctx context.Context, store creds.Store) built {
	var custody *credentialStore
	if store == nil {
		cs, degraded := openCredentialStore(ctx, m.configDir)
		if cs == nil {
			return built{health: degraded, conns: map[string]*connection{}}
		}
		conns, err := newConnectors(cs.store, &m.persist, m.extraOpts)
		if err != nil {
			_ = cs.close()
			return built{health: fmt.Sprintf(storeReadReason, err), conns: map[string]*connection{}}
		}
		cs.connectors = conns
		store, custody = cs.store, cs
	}
	conns, err := m.openAll(ctx, store)
	if err != nil {
		for _, c := range conns {
			if c.conn != nil {
				c.conn.Close()
			}
		}
		return built{store: store, custody: custody, health: fmt.Sprintf(storeReadReason, err), conns: map[string]*connection{}}
	}
	return built{store: store, custody: custody, conns: conns}
}

// openAll builds the connection of every key the store holds, and removes a
// record under a key that names no connection. A store read failure is the
// store's, shared by every record, so it fails the whole map; a record that
// cannot be opened is that row's.
func (m *Manager) openAll(ctx context.Context, store creds.Store) (map[string]*connection, error) {
	keys, err := store.Keys()
	if err != nil {
		return nil, err
	}
	out := make(map[string]*connection, len(keys))
	for _, key := range keys {
		entry, err := store.Load(key)
		if err != nil {
			return out, err
		}
		if !entry.Present {
			continue
		}
		if _, _, ok := parseID(key); !ok {
			removeStray(store, key, &entry.Record)
			continue
		}
		c, err := m.connectionOf(ctx, store, key, &entry, "")
		if err != nil {
			return out, err
		}
		out[key] = c
	}
	return out, nil
}

// connectionOf builds connection id from its store entry, carrying cursor to
// its client. An entry whose settings or credential cannot be used answers a
// row that waits for a new sign-in; only a credential state this build cannot
// read fails.
func (m *Manager) connectionOf(ctx context.Context, store creds.Store, id string, entry *creds.Entry,
	cursor forgeapi.RotationCursor,
) (*connection, error) {
	rec := &entry.Record
	kind, host, _ := parseID(id)
	c := &connection{spec: connectionSpec{ID: id, Kind: kind, Host: host}, binding: rec.Binding, login: rec.Account, cursor: cursor}
	if entry.Unopenable {
		c.status = reconnectStatus(unopenableReason)
		return c, nil
	}
	doc, err := specOfRecord(id, rec)
	if err != nil {
		slog.Warn("forges: a connection's saved settings are refused", "connection", id, "error", err)
		c.status = reconnectStatus("marotte cannot read this connection's saved settings (" + err.Error() + "). Sign in to it again")
		return c, nil
	}
	c.durable, c.spec = doc, doc.connectionSpec
	c.spec.OwnerScopes = loadedOwners(&doc, rec.Account)
	c.status = decode(doc.Standing)
	if state, end := rec.Standing(time.Now()); state == forgeapi.CredReconnectRequired {
		c.status = reconnectStatus(cmp.Or(endReasons[end], reconnectReason))
	}
	core, src, err := openConn(ctx, store, &c.spec, rec.Binding, cursor, m.open, m.connOpts(&c.spec))
	if err != nil && unanswered(err) {
		slog.Warn("forges: a connection's forge did not answer its open; its next check opens it again",
			"connection", id, "error", err)
		if c.status.kind == statusOK {
			c.status = statusOf(err, time.Now())
		}
		return c, nil
	}
	if err != nil {
		slog.Warn("forges: a connection cannot be opened with its saved settings", "connection", id, "error", err)
		c.status = reconnectStatus(fmt.Sprintf("marotte cannot open this connection with its saved settings (%s). "+
			"Sign in to it again", logsafe.Field(err.Error())))
		return c, nil
	}
	c.conn, c.src = core, src
	switch state := src.State(); state {
	case forgeapi.CredValid, forgeapi.CredRefreshDue, forgeapi.CredRefreshing:
	case forgeapi.CredReconnectRequired:
		if c.status.kind != statusReconnect {
			c.status = reconnectStatus(reconnectReason)
		}
	case forgeapi.CredUnknown:
		core.Close()
		return nil, errors.New("its re-read for " + id + " failed")
	default:
		core.Close()
		slog.Warn("forges: a credential state this build does not know", "connection", id, "state", state.String())
		return nil, errors.New("the state of " + id + "'s credential is unknown to this build")
	}
	return c, nil
}

// unanswered reports whether err is the forge not answering a client's open
// (unreachable, rate-limited, deferred or failing), which a later open can
// get past, rather than a refusal of the saved settings or credential.
func unanswered(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		return false
	}
	switch fe.Kind {
	case forgeapi.KindTransient, forgeapi.KindRateLimited, forgeapi.KindDeferred:
		return true
	case forgeapi.KindUpstream:
		return fe.Status >= 500
	}
	return false
}

// loadedOwners is doc's owner list as ownerScopes normalises it for the stored
// account; a list that fails its rule keeps its admissible entries, which the
// next settings write stores.
func loadedOwners(doc *storedSettings, account string) []string {
	got, err := ownerScopes(doc.Kind, account, doc.OwnerScopes)
	if err == nil && slices.Equal(got, doc.OwnerScopes) {
		return doc.OwnerScopes
	}
	kept, refused := ownersKept(doc.Kind, account, doc.OwnerScopes)
	slog.Warn("forges: a connection's stored owners were normalised", "connection", doc.ID,
		"refused_positions", positionList(refused), "kept_count", len(kept))
	return kept
}

// removeStray removes a record under a key that names no connection, which
// nothing can sign out; a failed removal is retried by the next Load.
func removeStray(store creds.Store, key string, rec *creds.Record) {
	if _, err := store.Remove(key, *rec); err != nil {
		slog.Warn("forges: a credential no connection owns could not be removed", "key", logsafe.Field(key), "error", err)
	}
}

// capabilities answers what h's instance and credential can do, through the
// account-keyed cache.
func (m *Manager) capabilities(ctx context.Context, h *readHandle, force bool) (Capabilities, error) {
	key := cacheKey{conn: h.id, account: h.account, scope: h.id, page: "capabilities"}
	return m.lists.caps.get(ctx, key, force, func(ctx context.Context) (Capabilities, error) {
		grant, err := h.core.GrantCaps(ctx)
		if err != nil {
			return Capabilities{}, err
		}
		connCaps := h.core.Caps()
		caps := capabilitiesOf(&connCaps, &grant)
		caps.Account = h.account
		return caps, nil
	})
}

// positionList spells one-based positions as "2,5", the form a log line carries them in.
func positionList(positions []int) string {
	words := make([]string, len(positions))
	for i, p := range positions {
		words[i] = strconv.Itoa(p)
	}
	return strings.Join(words, ",")
}
