package forges

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/keylock"
	"github.com/cplieger/go/core/sealed"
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

// Manager holds every connection in memory, one immutable value for each id, and saves what a restart has to know before
// it is shown. Lock order: an id lock, then mu; gitMu is taken with no other lock held, then mu under it. The library's
// custody waits for the store, so neither it nor a source is ever asked under mu.
type Manager struct {
	notify     func(context.Context, Change)
	executable func() (string, error)
	openSite   openSite
	table      *table
	custody    *creds.Custody
	connector  *forgewire.Connector
	keys       *sealed.KeyFile
	conns      map[string]*connection
	lists      *listCaches
	// health is "" while the rows can be used, else why not; every row then reads unusable.
	health    string
	configDir string
	// socket is where git's helper asks.
	socket string
	// locks is the per-connection lock every change takes, held across that change's own I/O.
	locks *keylock.Set[string]
	// shared are the options of every client and source.
	shared    []forgeapi.Option
	deadlines mutationDeadlines
	grants    grants
	gitMu     sync.Mutex
	// loading lets one load run at a time, and holds keys. It is taken before mu.
	loading sync.Mutex
	mu      sync.RWMutex
}

// connection is one live connection. It is never modified once installed: every change installs a new value.
type connection struct {
	// site is nil until a check has opened it: a site can be asked a few questions first, and no start waits for one.
	site site
	src  *creds.StoredSource
	spec
	// saved is the record as the row has it.
	saved   record
	status  status
	binding int64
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
	reconnectReason  = "the stored credential can be neither used nor renewed. Sign in to this forge again"
	refusedReason    = "the forge refused this account at its last check"
	noSecretReason   = "marotte has the settings of this account but no sign-in for it, as after a backup was brought back. Sign in to it again"
	shutReason       = "the saved sign-in of this account does not open with marotte's key file. Put the right key file back and restart marotte, or sign in to it again"
	connectingReason = "marotte is connecting to it"
	stoppedReason    = "marotte is stopping"
)

var (
	// errConnectionUnusable marks every connection while the rows or the key file cannot be used.
	errConnectionUnusable = errors.New("forges: connection unusable")
	// errConnecting is a connection whose client is not open yet.
	errConnecting = errors.New("marotte is still connecting to this forge. Try again in a moment")
)

const codeConnectionUnusable = "connection_unusable"

// keyFile is the file with the key the secrets are sealed with, in a folder of its own that no backup of the store holds.
const keyFile = "keys/marotte.key"

// keyFileWait bounds the wait for another program that holds the key file.
const keyFileWait = 10 * time.Second

// NewManager builds a Manager over the rows in db; Load reads them. socket is where RegisterGit's routes are served.
// notify is required: it is told every change a mutation, a check or a healing Load makes, and must not block.
func NewManager(configDir, socket string, db file, notify func(context.Context, Change)) *Manager {
	logger := slog.Default().With("component", "forges")
	m := &Manager{
		notify:     notify,
		executable: resolvedExecutable,
		openSite:   openClient,
		table:      &table{file: db},
		conns:      map[string]*connection{},
		lists:      newListCaches(),
		configDir:  configDir,
		socket:     socket,
		deadlines:  mutationDeadlines{total: mutationDeadline, reserve: durableReserve},
		locks:      keylock.New(cmp.Compare[string]),
	}
	m.wire(logger, forgeapi.WithLogger(logger))
	return m
}

// wire builds the custody and the connector, with the options of every client and source. A test calls it again.
func (m *Manager) wire(logger *slog.Logger, shared ...forgeapi.Option) {
	m.shared = shared
	m.custody = creds.NewCustody(m.table, creds.WithLogger(logger))
	c, err := forgewire.New(forgewire.Config{Custody: m.custody, ClientOptions: shared, Logger: logger})
	if err != nil {
		panic(err) // a config of constants
	}
	m.connector = c
}

// Shutdown ends the reads and sign-ins under way, saves a token that was just renewed, and closes every client. Call it
// once no request comes any more and before the store closes. It answers ctx's error when that ends first.
func (m *Manager) Shutdown(ctx context.Context) error {
	err := m.lists.fills.close(ctx)
	m.connector.Close()
	err = errors.Join(err, m.custody.Shutdown(ctx))
	m.mu.Lock()
	conns := m.conns
	m.conns, m.health = map[string]*connection{}, stoppedReason
	m.mu.Unlock()
	for _, c := range conns {
		c.close()
	}
	m.loading.Lock()
	defer m.loading.Unlock()
	if m.keys != nil {
		err = errors.Join(err, m.keys.Close())
	}
	return err
}

func (c *connection) close() {
	if c.site != nil {
		c.site.Close()
	}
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

func (k statusKind) usable() bool { return k == statusOK || k == statusRetrying }

// problem is why no row can be used, "" when they can. The caller holds mu.
func (m *Manager) problem() string {
	if err := m.table.file.Err(); err != nil {
		return err.Error()
	}
	return m.health
}

func viewOf(c *connection, problem string) ConfiguredForge {
	v := ConfiguredForge{
		ID: c.ID, Kind: c.Kind, Host: c.Host, Username: c.Login, Email: c.Email,
		Account: c.SignIn, OwnerScopes: c.OwnerScopes, Status: forgeConnected,
	}
	if !c.status.checkedAt.IsZero() {
		v.CheckedAt = c.status.checkedAt.UnixMilli()
	}
	if problem != "" {
		v.Status, v.Error = forgeUnusable, &ForgeError{Message: logsafe.Field(problem), Code: codeConnectionUnusable}
		return v
	}
	f := c.status.fault
	switch c.status.kind {
	case statusOK:
		if c.site != nil {
			return v
		}
		v.Status, f = forgeRetrying, &fault{message: connectingReason, kind: forgeapi.KindTransient.String()}
	case statusRetrying:
		v.Status = forgeRetrying
	case statusRefused:
		v.Status = forgeRefused
	case statusReconnect:
		v.Status = forgeReconnect
	}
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
	all, _ := m.Accounts()
	return all
}

// Accounts is List, and false while the rows cannot be used, as after Shutdown: then an account that is missing from it
// is not one that is gone.
func (m *Manager) Accounts() (all []ConfiguredForge, usable bool) {
	m.mu.RLock()
	problem := m.problem()
	out := make([]ConfiguredForge, 0, len(m.conns))
	for _, c := range m.conns {
		out = append(out, viewOf(c, problem))
	}
	m.mu.RUnlock()
	slices.SortFunc(out, func(a, b ConfiguredForge) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Host, b.Host))
	})
	return out, problem == ""
}

// view answers connection id's view, and false when it has no row.
func (m *Manager) view(id string) (ConfiguredForge, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.conns[id]
	if !ok {
		return ConfiguredForge{}, false
	}
	return viewOf(c, m.problem()), true
}

// current answers id's live connection, nil when it has none, and an error while no row can be used.
func (m *Manager) current(id string) (*connection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if problem := m.problem(); problem != "" {
		return nil, fmt.Errorf("%w: %s", errConnectionUnusable, problem)
	}
	return m.conns[id], nil
}

// readHandle is what one reader sends its requests through: a usable
// connection's client and the identity the reply is tagged with.
type readHandle struct {
	core site
	// credential says how the token stands, without asking for it.
	credential forgeapi.CredentialSource
	id         string
	account    string
	login      string
	host       string
	apiBase    string
	webBase    string
	kind       Kind
	owners     []string
	family     forgeapi.Family
}

func handleOf(c *connection) readHandle {
	return readHandle{
		core: c.site, credential: c.src, id: c.ID, account: c.SignIn, login: c.Login, host: c.Host,
		apiBase: c.APIBaseURL, webBase: c.webBase(), kind: c.Kind, owners: c.OwnerScopes, family: c.Kind.family(),
	}
}

// reader answers connection id's handle: errConnectionUnusable while no row can be used, errConnecting before its first
// check, errNotLoggedIn when it has no row or its row serves no request.
func (m *Manager) reader(id string) (readHandle, error) {
	c, err := m.current(id)
	switch {
	case err != nil:
		return readHandle{}, err
	case c == nil || !c.status.kind.usable():
		return readHandle{}, fmt.Errorf("%w: %s", errNotLoggedIn, id)
	case c.site == nil:
		return readHandle{}, errConnecting
	}
	return handleOf(c), nil
}

// readers answers the handle of every connection that can serve a request, ordered by id.
func (m *Manager) readers() []readHandle {
	m.mu.RLock()
	out := make([]readHandle, 0, len(m.conns))
	if m.problem() == "" {
		for _, c := range m.conns {
			if c.site != nil && c.status.kind.usable() {
				out = append(out, handleOf(c))
			}
		}
	}
	m.mu.RUnlock()
	slices.SortFunc(out, func(a, b readHandle) int { return cmp.Compare(a.id, b.id) })
	return out
}

// toCheck answers the ids of the connections the keeper asks for: a refused one waits for a Check, a dead one for a sign-in.
func (m *Manager) toCheck() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := []string{}
	if m.problem() == "" {
		for id, c := range m.conns {
			if c.status.kind.usable() {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

func (m *Manager) install(next *connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.conns[next.ID] = next
}

// save writes what the row of next says when it is news, then installs next.
func (m *Manager) save(ctx context.Context, next *connection) error {
	if !reflect.DeepEqual(next.record, next.saved) {
		if err := m.table.put(ctx, &next.record, next.binding); err != nil {
			return err
		}
		next.saved = next.record
	}
	m.install(next)
	return nil
}

// Load reads the rows. It sends nothing: the keeper's first pass connects them. It never notifies; reload does.
func (m *Manager) Load(ctx context.Context) {
	m.loading.Lock()
	m.load(ctx)
	m.loading.Unlock()
	m.reconcileGit(ctx)
}

// reload is the keeper's Load while no row can be used: it notifies once when any row's view changed. Once another load
// has repaired that, it does nothing, since its rows would lack who has signed in since.
func (m *Manager) reload(ctx context.Context) {
	m.loading.Lock()
	m.mu.RLock()
	healthy := m.health == ""
	m.mu.RUnlock()
	changed := !healthy && m.load(ctx)
	m.loading.Unlock()
	if healthy {
		return
	}
	m.reconcileGit(ctx)
	if changed {
		m.notify(ctx, Change{})
	}
}

// load reads the rows and puts them in place of those in memory. The caller holds loading.
func (m *Manager) load(ctx context.Context) (changed bool) {
	health := ""
	if err := m.openKeys(ctx); err != nil {
		health = err.Error()
	}
	rows, err := m.table.rows(ctx)
	if err != nil {
		health = cmp.Or(health, fmt.Sprintf("the saved accounts could not be read (%v)", err))
	}
	conns := make(map[string]*connection, len(rows))
	for i := range rows {
		r := &rows[i]
		c := &connection{
			record: r.record, clientKey: r.clientKey, saved: r.record, binding: r.binding, status: decode(r.record.Standing),
		}
		switch {
		case r.shut:
			c.status = reconnectStatus(shutReason)
		case !r.connected:
			c.status = reconnectStatus(noSecretReason)
		}
		conns[c.ID] = c
	}
	m.mu.Lock()
	before, old := m.signatures(), m.conns
	news := health != "" && health != m.health
	m.conns, m.health = conns, health
	changed = !reflect.DeepEqual(before, m.signatures())
	m.mu.Unlock()
	if news {
		slog.Error("forges: the accounts at git sites cannot be used until this is repaired", "reason", health)
	}
	for _, c := range old {
		c.close()
	}
	return changed
}

// signatures is every row's signature. The caller holds mu.
func (m *Manager) signatures() map[string]ConfiguredForge {
	problem := m.problem()
	out := make(map[string]ConfiguredForge, len(m.conns))
	for id, c := range m.conns {
		v := viewOf(c, problem)
		out[id] = signature(&v)
	}
	return out
}

// openKeys opens the key file, once. It makes one only while nothing is sealed yet, so a file that is lost shows as that
// and never as a new key. The caller holds loading.
func (m *Manager) openKeys(ctx context.Context) error {
	if m.keys != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, keyFileWait)
	defer cancel()
	path := filepath.Join(m.configDir, keyFile)
	keys, err := sealed.OpenKeyFile(ctx, path, sealed.WithLogger(slog.Default()))
	if err != nil {
		return fmt.Errorf("the key file %s cannot be used (%w)", path, err)
	}
	if keys.Sealer().KeyIDs() == (sealed.KeyIDs{}) {
		holds, err := m.table.holdsSecrets(ctx)
		switch {
		case err != nil:
		case holds:
			err = fmt.Errorf("the key file %s is missing, and the saved sign-ins open with no other. Put it back, or remove these accounts and sign in again", path)
		default:
			err = keys.Create(ctx)
		}
		if err != nil {
			return errors.Join(err, keys.Close())
		}
	}
	m.keys = keys
	m.table.seal.Store(keys.Sealer())
	return nil
}

// KeyID names the key the secrets are sealed with, "" while there is none.
func (m *Manager) KeyID() string {
	if s := m.table.seal.Load(); s != nil {
		return s.KeyIDs().Current
	}
	return ""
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
		caps := capabilitiesOf(h.core.Caps(), grant)
		caps.Account = h.account
		return caps, nil
	})
}
