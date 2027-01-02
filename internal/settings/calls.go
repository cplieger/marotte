package settings

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"slices"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
)

// The rights of the calls below /api/settings/. Everybody has the first, and a person on marotte's page alone the second.
const (
	rightSettings = "settings"
	rightPerson   = "settings_person"
)

// The two callers a request can come from (apicaller.Is), as schemes: marotte has no sign-in yet.
const (
	schemePage    = "page"
	schemeProgram = "program"
)

var (
	schemes  = []string{schemePage, schemeProgram}
	everyone = httpwire.Access{Class: httpwire.Scoped, Schemes: schemes, Scope: rightSettings}
)

// newSet is what storewire/settingsapi serves of s.
func (s *Store) newSet() *settingsapi.Set {
	set := &settingsapi.Set{
		Settings: all,
		File:     func() (*sqlitestore.DB, error) { return s.file.DB() },
		Read:     everyone,
		Save:     everyone,
		May:      func(ctx context.Context, right string) bool { return right != rightPerson || isPerson(ctx) },
		Who: func(ctx context.Context) string {
			if isPerson(ctx) {
				return ByPage
			}
			return ByProgram
		},
		Landed: s.landed,
	}
	for _, sec := range sections {
		set.Rows = append(set.Rows, sec.row(s))
	}
	return set
}

func isPerson(ctx context.Context) bool {
	return httpwire.PrincipalOf(ctx).Credential() == schemePage
}

// unmounted are the calls with a file of settings. Bringing one in takes a person, and before there is a sign-in nobody can
// show that they are one outside of marotte's page, which has no use for it.
var unmounted = []string{"settings.export", "settings.import", "settings.import.check"}

// Handler serves the calls below /api/settings/. By seal it knows a save that a client sends again; nil is no key.
func (s *Store) Handler(seal *sealed.Sealer) (http.Handler, error) {
	adapter, err := settingsapi.Adapter(*s.set)
	if err != nil {
		return nil, err
	}
	catalog, err := httpwire.NewCatalog()
	if err != nil {
		return nil, err
	}
	rate, err := httpserver.NewKeyedRateLimiter(httpserver.KeyedRate{})
	if err != nil {
		return nil, err
	}
	use := httpwire.AdapterUse{Adapter: adapter, Skip: unmounted}
	for i := range adapter.Endpoints {
		if name := adapter.Endpoints[i].Name; !slices.Contains(unmounted, name) {
			use.Mount = append(use.Mount, name)
		}
	}
	return httpwire.New(&httpwire.Table{
		Prefix: "/api", Catalog: catalog, Adapters: []httpwire.AdapterUse{use},
		// SchemeNone: marotte's own gates stand in front and check each write for another site.
		Schemes: []httpwire.Scheme{{Name: schemePage, Kind: httpwire.SchemeNone}, {Name: schemeProgram, Kind: httpwire.SchemeNone}},
	}, nil,
		httpwire.WithGuard(guard{}), httpwire.WithKeyRate(rate), httpwire.WithSealer(seal), httpwire.WithLogger(slog.Default()),
		httpwire.WithCursorOwner(func(p httpwire.Principal) string { return p.Credential() }),
		httpwire.WithSchema([]byte(`{"openapi":"3.1.0"}`))) // no call serves the document yet
}

// guard tells marotte's page from a program by the request's headers, as every owner-only call does. Both are keys to
// httpwire: a session would need an account.
type guard struct{}

func (guard) Admit(r *http.Request, _ string, a httpwire.Access, _ bool) httpwire.Admission {
	if !apicaller.Is(r) {
		return httpwire.Admitted(r.Context(), httpwire.KeyPrincipal(schemePage, nil), schemePage)
	}
	p := httpwire.KeyPrincipal(schemeProgram, nil)
	if a.Scope == rightPerson {
		return httpwire.Refuse(p, &httpwire.Error{Code: httpwire.CodePersonRequired, Message: "this can be changed only on marotte's page", Reason: apicaller.ReasonOwnerOnly}, "")
	}
	return httpwire.Admitted(r.Context(), p, schemeProgram)
}

func (guard) Codes(httpwire.Access) []errcode.Code {
	return []errcode.Code{httpwire.CodePersonRequired}
}

// landed goes by what a call has saved. The keys that are new wait for TakeLanded.
func (s *Store) landed(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.now.Load()
	err := s.settle(context.WithoutCancel(ctx)) // the call may be over, its save is not
	s.saved = append(s.saved, differ(was, s.now.Load())...)
	s.anySaved = true
	return err
}

// TakeLanded answers once what the calls of Handler have changed since it was asked last. saved is true also when a call
// changed no value, such as a yes to them.
func (s *Store) TakeLanded() (changed []string, saved bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed, saved = s.saved, s.anySaved
	s.saved, s.anySaved = nil, false
	return changed, saved
}

// CountsLosses names who counts what fewer days delete, for the warning before a save.
func (s *Store) CountsLosses(count func(ctx context.Context, days int) (settingsapi.Loss, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.losses = count
}

// uncounted stands in the list of the sections where something goes and nobody could count it: the library has no word
// for that.
const uncounted = math.MaxInt32

func (s *Store) lost(ctx context.Context, _ sqlitestore.Queryer, now marotte.ChatSettings, field string) (settingsapi.Loss, error) {
	s.mu.Lock()
	count := s.losses
	s.mu.Unlock()
	if field != KeyChatRetentionDays || count == nil || now.ChatRetentionDays < 0 {
		return settingsapi.Loss{}, nil
	}
	lost, err := count(ctx, now.ChatRetentionDays)
	return s.orUncounted(lost, err)
}

// orUncounted answers uncounted in place of an error in the list that a person says yes to.
func (s *Store) orUncounted(lost settingsapi.Loss, err error) (settingsapi.Loss, error) {
	if err != nil && !s.Now().May(settingsapi.Deletes) {
		slog.Warn("settings: what goes after the confirmation could not be counted", "error", err)
		return settingsapi.Loss{Count: uncounted}, nil
	}
	return lost, err
}

// shortens names Days kept when more goes by it after a save than before: at -1 nothing does, at 0 finished workflows
// alone, for a chat goes at its close then, and those that were closed before lie there still.
func shortens(was, now marotte.ChatSettings) []string {
	before, after := was.ChatRetentionDays, now.ChatRetentionDays
	if after < 0 || after == before || before > 0 && after > before {
		return nil
	}
	return []string{KeyChatRetentionDays}
}
