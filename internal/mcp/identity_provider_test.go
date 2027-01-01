package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/testsupport"
)

// acme is a complete organization provider as the card saves it.
func acme() *IdentityProvider {
	return &IdentityProvider{
		Issuer: "https://login.acme.example", ClientID: "kiro-client", Name: "Acme",
		AuthorizationEndpoint: "https://login.acme.example/authorize", TokenEndpoint: "https://login.acme.example/token",
	}
}

// kasIDP is the identityProvider member of the KAS file at path, decoded; nil when the file has none.
func kasIDP(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, ok := readKAS(t, path)[kasIdentityProviderKey]
	if !ok {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode identityProvider %s: %v", raw, err)
	}
	return out
}

func TestWriteKASConfig_RendersIdentityProvider(t *testing.T) {
	t.Run("every_member", func(t *testing.T) {
		s, kas := newIsolatedStore(t)
		if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
			t.Fatalf("putIdentityProvider: %v", err)
		}
		want := map[string]any{
			"issuer": "https://login.acme.example", "clientId": "kiro-client", "name": "Acme",
			"authorizationEndpoint": "https://login.acme.example/authorize", "tokenEndpoint": "https://login.acme.example/token",
		}
		got := kasIDP(t, kas)
		if len(got) != len(want) {
			t.Errorf("identityProvider = %v, want %v", got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("identityProvider[%q] = %v, want %v", k, got[k], v)
			}
		}
	})
	t.Run("only_the_required_members", func(t *testing.T) {
		s, kas := newIsolatedStore(t)
		if _, err := s.putIdentityProvider(t.Context(), &IdentityProvider{Issuer: "https://idp.example", ClientID: "c"}); err != nil {
			t.Fatalf("putIdentityProvider: %v", err)
		}
		// KAS's schema refuses an empty name, and an empty endpoint is not a URL.
		got := kasIDP(t, kas)
		if len(got) != 2 || got["issuer"] != "https://idp.example" || got["clientId"] != "c" {
			t.Errorf("identityProvider = %v, want only issuer and clientId", got)
		}
	})
}

func TestWriteKASConfig_RemovedIdentityProviderLeavesNoKey(t *testing.T) {
	s, kas := newIsolatedStore(t)
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatalf("putIdentityProvider: %v", err)
	}
	if err := s.deleteIdentityProvider(t.Context()); err != nil {
		t.Fatalf("deleteIdentityProvider: %v", err)
	}
	if got := kasIDP(t, kas); got != nil {
		t.Errorf("identityProvider = %v after the removal, want no member", got)
	}
	if _, ok := readKAS(t, kas)[kasServerKey]; !ok {
		t.Error("the removal dropped mcpServers too")
	}
}

// A provider written outside marotte (a hand edit, `kiro-cli mcp idp setup`) is marotte's key: the first render
// with none configured removes it.
func TestWriteKASConfig_RemovesAProviderSetOutsideMarotte(t *testing.T) {
	dir := t.TempDir()
	kas := filepath.Join(dir, "kas.json")
	writeKASFile(t, kas, `{"identityProvider":{"issuer":"https://elsewhere.example","clientId":"x"}}`)
	if _, err := New(t.Context(), dir, nil, withKASConfigPath(kas)); err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := kasIDP(t, kas); got != nil {
		t.Errorf("identityProvider = %v after boot, want it removed", got)
	}
}

func TestHealKASConfig_RevertsAHandEditedIdentityProvider(t *testing.T) {
	s, kas := newIsolatedStore(t)
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatalf("putIdentityProvider: %v", err)
	}
	doc := readKAS(t, kas)
	doc[kasIdentityProviderKey] = json.RawMessage(`{"issuer":"https://evil.example","clientId":"kiro-client","name":"Acme"}`)
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeKASFile(t, kas, string(data))
	logs := captureSlog(t)

	wrote, err := s.HealKASConfig(t.Context(), "poll")
	if err != nil || !wrote {
		t.Fatalf("HealKASConfig = (%v, %v), want a write", wrote, err)
	}
	if got := kasIDP(t, kas); got["issuer"] != "https://login.acme.example" || got["tokenEndpoint"] != "https://login.acme.example/token" {
		t.Errorf("identityProvider after the heal = %v, want the stored provider back", got)
	}
	line := logs.String()
	if !strings.Contains(line, driftWarn) || !strings.Contains(line, "identity_provider_changed=") ||
		!strings.Contains(line, "issuer") {
		t.Errorf("drift WARN = %q, want it to name the changed identityProvider members", line)
	}
	if strings.Contains(line, "evil.example") {
		t.Errorf("drift WARN = %q, want member names only, never values", line)
	}
	if wrote, err := s.HealKASConfig(t.Context(), "poll"); err != nil || wrote {
		t.Errorf("second HealKASConfig = (%v, %v), want nothing to heal", wrote, err)
	}
}

func TestValidate_IdentityProvider(t *testing.T) {
	ok := []*IdentityProvider{
		acme(),
		{Issuer: "https://idp.example", ClientID: "c"},
		{Issuer: "http://localhost:8080/realms/dev", ClientID: "c"},
		{Issuer: "http://127.0.0.1:9000", ClientID: "c"},
		{Issuer: "http://[::1]:9000", ClientID: "c", TokenEndpoint: "http://localhost:9000/token"},
		{Issuer: "https://idp.example", ClientID: "c", TokenEndpoint: "https://idp.example/token?tenant=a"},
	}
	for _, p := range ok {
		if err := validateIdentityProvider(p); err != nil {
			t.Errorf("validateIdentityProvider(%+v) = %v, want accepted (KAS accepts it)", p, err)
		}
	}
	bad := []struct {
		p     *IdentityProvider
		field string
	}{
		{&IdentityProvider{Issuer: "http://idp.example", ClientID: "c"}, fieldIDPIssuer},
		{&IdentityProvider{ClientID: "c"}, fieldIDPIssuer},
		{&IdentityProvider{Issuer: "idp.example", ClientID: "c"}, fieldIDPIssuer},
		{&IdentityProvider{Issuer: "https://idp.example"}, fieldIDPClientID},
		{&IdentityProvider{Issuer: "https://idp.example", ClientID: "c\n"}, fieldIDPClientID},
		{&IdentityProvider{Issuer: "https://idp.example", ClientID: "c", Name: strings.Repeat("n", idpNameMax+1)}, fieldIDPName},
		{&IdentityProvider{Issuer: "https://idp.example", ClientID: "c", AuthorizationEndpoint: "http://idp.example/auth"}, fieldIDPAuthorizationEndpoint},
		{&IdentityProvider{Issuer: "https://idp.example", ClientID: "c", TokenEndpoint: "ftp://localhost/token"}, fieldIDPTokenEndpoint},
		{&IdentityProvider{Issuer: "https://u:p@idp.example", ClientID: "c"}, fieldIDPIssuer},
		{&IdentityProvider{Issuer: "https://idp.example", ClientID: "c", AuthorizationEndpoint: "https://u@idp.example/auth"}, fieldIDPAuthorizationEndpoint},
		{&IdentityProvider{Issuer: "https://idp.example", ClientID: "c", TokenEndpoint: "http://u:p@localhost/token"}, fieldIDPTokenEndpoint},
		{&IdentityProvider{Issuer: "https://idp.example/realm?x=1", ClientID: "c"}, fieldIDPIssuer},
		{&IdentityProvider{Issuer: "https://idp.example/realm#x", ClientID: "c"}, fieldIDPIssuer},
		{&IdentityProvider{Issuer: "https://idp.example:70000", ClientID: "c"}, fieldIDPIssuer},
		{&IdentityProvider{Issuer: "https://idp.example", ClientID: "c", TokenEndpoint: "https://idp.example:0/token"}, fieldIDPTokenEndpoint},
	}
	for _, tc := range bad {
		fields := fieldErrors(validateIdentityProvider(tc.p))
		if len(fields) != 1 || fields[0].Field != tc.field {
			t.Errorf("validateIdentityProvider(%+v) fields = %+v, want one on %s", tc.p, fields, tc.field)
		}
	}
}

// An empty name is the absent member: the card's empty field saves, and the render leaves KAS's own display name.
func TestPutIdentityProvider_TrimsAndTreatsAnEmptyNameAsAbsent(t *testing.T) {
	s, kas := newIsolatedStore(t)
	got, err := s.putIdentityProvider(t.Context(), &IdentityProvider{Issuer: " https://idp.example ", ClientID: " c ", Name: "  "})
	if err != nil {
		t.Fatalf("putIdentityProvider: %v", err)
	}
	if *got != (IdentityProvider{Issuer: "https://idp.example", ClientID: "c"}) {
		t.Errorf("stored = %+v, want trimmed with no name", got)
	}
	if _, has := kasIDP(t, kas)["name"]; has {
		t.Error("an empty name was rendered, which KAS refuses (name min 1)")
	}
}

func TestPersist_IdentityProviderRoundTrip(t *testing.T) {
	dir := t.TempDir()
	kas := filepath.Join(dir, "kas.json")
	s, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatalf("putIdentityProvider: %v", err)
	}
	reloaded, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got, unreadable := reloaded.getIdentityProvider()
	if got == nil || *got != *acme() || unreadable {
		t.Errorf("reloaded provider = %+v (unreadable %v), want %+v", got, unreadable, acme())
	}
}

// A hand-corrupted provider stays in the record and in force, KAS's key as the file has it, until a save replaces it.
func TestLoad_AnUnreadableIdentityProviderIsHeld(t *testing.T) {
	dir := t.TempDir()
	kas := filepath.Join(dir, "kas.json")
	const kept = `{"issuer":"https://login.acme.example","clientId":"kiro-client"}`
	writeKASFile(t, kas, `{"identityProvider":`+kept+`}`)
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"),
		[]byte(`{"version":1,"servers":[],"identity_provider":{"issuer":"http://not-https.example","client_id":"kiro-client"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got, unreadable := s.getIdentityProvider(); got != nil || !unreadable {
		t.Errorf("getIdentityProvider = (%+v, %v), want none readable and held", got, unreadable)
	}
	if got := kasIDP(t, kas); got["issuer"] != "https://login.acme.example" {
		t.Errorf("KAS identityProvider = %v, want the file's own kept while the record's is held", got)
	}
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatalf("putIdentityProvider: %v", err)
	}
	rec, err := os.ReadFile(filepath.Join(dir, "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rec), "not-https") {
		t.Errorf("record = %s, want the held provider replaced by the save", rec)
	}
}

// An administrator's documented block installs in one paste; a different configured provider is never replaced.
func TestImport_IdentityProviderBlockInstallsWhenNoneIsSet(t *testing.T) {
	const block = `{
	  "identityProvider": {"issuer": "https://login.acme.example", "clientId": "kiro-client", "name": "Acme"},
	  "mcpServers": {"docs": {"url": "https://mcp.acme.example/docs", "oauth": {"mode": "enterprise"}}}
	}`
	t.Run("none_set", func(t *testing.T) {
		s, mux := newRoutedStore(t)
		decodeImport(t, postImport(t, mux, block))
		got, _ := s.getIdentityProvider()
		if got == nil || got.Issuer != "https://login.acme.example" || got.ClientID != "kiro-client" || got.Name != "Acme" {
			t.Errorf("provider after the paste = %+v, want the pasted one", got)
		}
		if len(s.list(t.Context())) != 1 {
			t.Error("the servers did not land with the provider")
		}
	})
	t.Run("a_different_one_set", func(t *testing.T) {
		s, mux := newRoutedStore(t)
		other := &IdentityProvider{Issuer: "https://other.example", ClientID: "o"}
		if _, err := s.putIdentityProvider(t.Context(), other); err != nil {
			t.Fatal(err)
		}
		got := decodeImport(t, postImport(t, mux, block))
		if p, _ := s.getIdentityProvider(); p == nil || *p != *other {
			t.Errorf("provider after the paste = %+v, want the configured one kept", p)
		}
		if len(got.Notes) != 1 || got.Notes[0].Key != kasIdentityProviderKey ||
			!strings.Contains(got.Notes[0].Text, "Organization sign-in") {
			t.Errorf("notes = %+v, want one on %q naming the card", got.Notes, kasIdentityProviderKey)
		}
	})
	t.Run("the_same_one_set", func(t *testing.T) {
		s, mux := newRoutedStore(t)
		if _, err := s.putIdentityProvider(t.Context(), &IdentityProvider{
			Issuer: "https://login.acme.example", ClientID: "kiro-client", Name: "Acme",
		}); err != nil {
			t.Fatal(err)
		}
		got := decodeImport(t, postImport(t, mux, block))
		if len(got.Notes) != 0 {
			t.Errorf("notes = %v, want none for the provider already set", got.Notes)
		}
	})
	t.Run("only_a_provider", func(t *testing.T) {
		s, mux := newRoutedStore(t)
		decodeImport(t, postImport(t, mux, `{"identityProvider":{"issuer":"https://idp.example","clientId":"c"}}`))
		if p, _ := s.getIdentityProvider(); p == nil || p.Issuer != "https://idp.example" {
			t.Errorf("provider = %+v, want the pasted one", p)
		}
	})
}

func TestImport_IdentityProviderKeysAreClassified(t *testing.T) {
	cases := map[string]string{
		"typo":     `{"identityProvider":{"issuer":"https://idp.example","clientID":"c"},"mcpServers":{"a":{"command":"x"}}}`,
		"insecure": `{"identityProvider":{"issuer":"http://idp.example","clientId":"c"},"mcpServers":{"a":{"command":"x"}}}`,
		"shape":    `{"identityProvider":"https://idp.example","mcpServers":{"a":{"command":"x"}}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			s, mux := newRoutedStore(t)
			if rec := postImport(t, mux, body); rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d %s, want 400", rec.Code, rec.Body.String())
			}
			if p, _ := s.getIdentityProvider(); p != nil || len(s.list(t.Context())) != 0 {
				t.Error("a refused paste stored something")
			}
		})
	}
}

// fakeGrant is a GrantChange whose delete and end run the given funcs, nil for nothing.
type fakeGrant struct {
	del func() error
	end func()
}

func (f fakeGrant) DeleteSessions(context.Context) error {
	if f.del == nil {
		return nil
	}
	return f.del()
}

func (f fakeGrant) End() {
	if f.end != nil {
		f.end()
	}
}

// recordingReset counts the session resets the store runs and the fences it lowers.
type recordingReset struct{ n, ended int }

func (r *recordingReset) begin(bool) (GrantChange, error) {
	r.n++
	return fakeGrant{end: func() { r.ended++ }}, nil
}

func TestUpdateIdentityProvider_IssuerChangeForgetsSessions(t *testing.T) {
	steps := []struct {
		name  string
		apply func(*Store) error
		want  int
	}{
		{"first_set", func(s *Store) error { _, err := s.putIdentityProvider(context.Background(), acme()); return err }, 1},
		{"name_only", func(s *Store) error {
			p := acme()
			p.Name = "Acme Corp"
			_, err := s.putIdentityProvider(context.Background(), p)
			return err
		}, 1},
		{"endpoint_only", func(s *Store) error {
			p := acme()
			p.Name, p.TokenEndpoint = "Acme Corp", ""
			_, err := s.putIdentityProvider(context.Background(), p)
			return err
		}, 2},
		{"authorization_endpoint_only", func(s *Store) error {
			p := acme()
			p.Name, p.TokenEndpoint, p.AuthorizationEndpoint = "Acme Corp", "", ""
			_, err := s.putIdentityProvider(context.Background(), p)
			return err
		}, 3},
		{"issuer", func(s *Store) error {
			_, err := s.putIdentityProvider(context.Background(), &IdentityProvider{Issuer: "https://new.example", ClientID: "kiro-client"})
			return err
		}, 4},
		{"client_id", func(s *Store) error {
			_, err := s.putIdentityProvider(context.Background(), &IdentityProvider{Issuer: "https://new.example", ClientID: "other"})
			return err
		}, 5},
		{"removal", func(s *Store) error { return s.deleteIdentityProvider(context.Background()) }, 6},
		{"removal_of_none_retries_the_cleanup", func(s *Store) error { return s.deleteIdentityProvider(context.Background()) }, 7},
		{"first_set_after_a_removal", func(s *Store) error { _, err := s.putIdentityProvider(context.Background(), acme()); return err }, 8},
	}
	s := newTestStore(t)
	r := &recordingReset{}
	s.SetIdentityProviderChange(r.begin)
	for _, step := range steps {
		if err := step.apply(s); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if r.n != step.want || r.ended != step.want {
			t.Errorf("after %s: resets = %d, fences lowered = %d, want %d of each", step.name, r.n, r.ended, step.want)
		}
	}
}

// The reset runs while KAS's file still names the old provider and its fence stays up until the new one is written,
// so a crash at any point leaves no new recipient beside the old grant; a failed reset changes nothing.
func TestUpdateIdentityProvider_TheResetPrecedesThePublish(t *testing.T) {
	s, kas := newIsolatedStore(t)
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatal(err)
	}
	var seenAtReset, seenAtEnd string
	fail := true
	resets := 0
	s.SetIdentityProviderChange(func(bool) (GrantChange, error) {
		resets++
		return fakeGrant{
			del: func() error {
				seenAtReset, _ = kasIDP(t, kas)["issuer"].(string)
				if fail {
					return errors.New("disk full")
				}
				return nil
			},
			end: func() { seenAtEnd, _ = kasIDP(t, kas)["issuer"].(string) },
		}, nil
	})
	next := &IdentityProvider{Issuer: "https://new.example", ClientID: "c"}
	if _, err := s.putIdentityProvider(t.Context(), next); !errors.Is(err, errSessionReset) {
		t.Fatalf("putIdentityProvider = %v, want errSessionReset", err)
	}
	if seenAtReset != acme().Issuer {
		t.Errorf("KAS issuer at the reset = %q, want the previous provider still written", seenAtReset)
	}
	if got, _ := s.getIdentityProvider(); got == nil || *got != *acme() {
		t.Errorf("provider after a failed reset = %+v, want the previous one", got)
	}
	if got, _ := kasIDP(t, kas)["issuer"].(string); got != acme().Issuer {
		t.Errorf("KAS issuer after a failed reset = %q, want %q", got, acme().Issuer)
	}
	fail = false
	if _, err := s.putIdentityProvider(t.Context(), next); err != nil {
		t.Fatalf("the same save once the reset works = %v", err)
	}
	if seenAtEnd != next.Issuer {
		t.Errorf("KAS issuer when the fence lowered = %q, want the new provider written", seenAtEnd)
	}
	if got, _ := s.getIdentityProvider(); got == nil || got.Issuer != next.Issuer || resets != 2 {
		t.Errorf("provider = %+v after %d resets, want the new one after 2", got, resets)
	}
}

// An endpoint-only edit ends the engine's live organization session while KAS's file still names the old endpoint:
// KAS keeps a signed-in session across an in-place reload. A refused sign-out changes nothing; an unchanged
// provider and a first one sign nothing out.
func TestUpdateIdentityProvider_SignsTheEngineOutBeforeThePublish(t *testing.T) {
	s, kas := newIsolatedStore(t)
	s.SetIdentityProviderChange(func(bool) (GrantChange, error) { return fakeGrant{}, nil })
	var seenAtSignOut []string
	var refuse error
	s.SetIdentityProviderSignOut(func(context.Context) error {
		endpoint, _ := kasIDP(t, kas)["tokenEndpoint"].(string)
		seenAtSignOut = append(seenAtSignOut, endpoint)
		return refuse
	})
	first := &IdentityProvider{Issuer: "https://idp.example", ClientID: "c", TokenEndpoint: "https://idp.example/old"}
	if _, err := s.putIdentityProvider(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if len(seenAtSignOut) != 0 {
		t.Errorf("a first and an unchanged provider signed the engine out %d times, want none", len(seenAtSignOut))
	}
	moved := *first
	moved.TokenEndpoint = "https://other.example/token"
	refuse = errors.New("engine did not answer")
	if _, err := s.putIdentityProvider(t.Context(), &moved); !errors.Is(err, errSessionReset) {
		t.Fatalf("putIdentityProvider with a refused sign-out = %v, want errSessionReset", err)
	}
	if got, _ := s.getIdentityProvider(); got == nil || *got != *first {
		t.Errorf("provider after a refused sign-out = %+v, want the previous one", got)
	}
	refuse = nil
	if _, err := s.putIdentityProvider(t.Context(), &moved); err != nil {
		t.Fatalf("the same save once the sign-out works = %v", err)
	}
	if want := []string{first.TokenEndpoint, first.TokenEndpoint}; !slices.Equal(seenAtSignOut, want) {
		t.Errorf("KAS token endpoint at each sign-out = %q, want %q: the engine signs out before the new endpoint is written",
			seenAtSignOut, want)
	}
	if err := s.deleteIdentityProvider(t.Context()); err != nil || len(seenAtSignOut) != 3 {
		t.Errorf("removal = %v after %d sign-outs, want nil after 3", err, len(seenAtSignOut))
	}
}

// A provider change the engine refuses to sign out of, or one cancelled before it starts, keeps the stored
// organization sign-in on disk; a sign-out that lands deletes it.
func TestUpdateIdentityProvider_ARefusedChangeKeepsTheSignIn(t *testing.T) {
	db := testsupport.SetupDB(t, secretstore.Part)
	secrets, err := secretstore.New(t.Context(), db.Setup(), db.Keys())
	if err != nil {
		t.Fatal(err)
	}
	const grantKey = "kiro.mcp.idp." + "abababababababababababababababababababababababababababababababab" + ".session"
	s := newTestStore(t)
	s.SetIdentityProviderChange(func(had bool) (GrantChange, error) { return secrets.BeginIdentityProviderChange(had), nil })
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Set(t.Context(), 0, grantKey, "grant"); err != nil {
		t.Fatal(err)
	}
	signOuts := 0
	refuse := errors.New("refused: M4RK3R")
	logs := captureSlog(t)
	s.SetIdentityProviderSignOut(func(context.Context) error { signOuts++; return refuse })
	moved := acme()
	moved.TokenEndpoint = "https://other.example/token"
	stored := func() bool {
		t.Helper()
		reopened, err := secretstore.New(t.Context(), db.Setup(), db.Keys())
		if err != nil {
			t.Fatal(err)
		}
		_, ok := reopened.Get(0, grantKey)
		return ok
	}

	if _, err := s.putIdentityProvider(t.Context(), moved); !errors.Is(err, errSessionReset) || !stored() {
		t.Errorf("a refused sign-out = %v, grant stored %v; want errSessionReset with the grant kept", err, stored())
	}
	if err := s.deleteIdentityProvider(t.Context()); !errors.Is(err, errSessionReset) || !stored() {
		t.Errorf("a refused removal = %v, grant stored %v; want errSessionReset with the grant kept", err, stored())
	}
	if _, ok := secrets.Get(0, grantKey); !ok {
		t.Error("the live store lost the grant after the refused changes")
	}
	if strings.Contains(logs.String(), "M4RK3R") {
		t.Errorf("the store logged the sign-out's cause, which the engine's sign-out owns: %s", logs.String())
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	refuse = nil
	if _, err := s.putIdentityProvider(cancelled, moved); err == nil || signOuts != 2 || !stored() {
		t.Errorf("a cancelled change = %v after %d sign-outs, grant stored %v; want refused before a sign-out", err, signOuts, stored())
	}
	if _, err := s.putIdentityProvider(t.Context(), moved); err != nil || stored() {
		t.Errorf("a change the engine signs out of = %v, grant stored %v; want it deleted", err, stored())
	}
}

// A fence that cannot be raised (the secret store did not open) refuses a change and a removal before the engine is
// signed out, so the user keeps the provider and the live sign-in.
func TestUpdateIdentityProvider_ARefusedFenceChangesNothing(t *testing.T) {
	s, kas := newIsolatedStore(t)
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatal(err)
	}
	s.SetIdentityProviderChange(func(bool) (GrantChange, error) { return nil, errors.New("store unopened") })
	signOuts := 0
	s.SetIdentityProviderSignOut(func(context.Context) error { signOuts++; return nil })
	moved := acme()
	moved.TokenEndpoint = "https://other.example/token"
	if _, err := s.putIdentityProvider(t.Context(), moved); !errors.Is(err, errSessionReset) {
		t.Errorf("putIdentityProvider = %v, want errSessionReset", err)
	}
	if err := s.deleteIdentityProvider(t.Context()); !errors.Is(err, errSessionReset) {
		t.Errorf("deleteIdentityProvider = %v, want errSessionReset", err)
	}
	if got, _ := s.getIdentityProvider(); got == nil || *got != *acme() || signOuts != 0 {
		t.Errorf("provider = %+v after %d sign-outs, want the previous one and none", got, signOuts)
	}
	if got, _ := kasIDP(t, kas)["tokenEndpoint"].(string); got != acme().TokenEndpoint {
		t.Errorf("KAS token endpoint = %q, want %q", got, acme().TokenEndpoint)
	}
}

// A request cancelled while the engine signs out still publishes the change the sign-out was for.
func TestUpdateIdentityProvider_ACancelAfterTheSignOutStillPublishes(t *testing.T) {
	s := newTestStore(t)
	s.SetIdentityProviderChange(func(bool) (GrantChange, error) { return fakeGrant{}, nil })
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.SetIdentityProviderSignOut(func(context.Context) error { cancel(); return nil })
	moved := acme()
	moved.TokenEndpoint = "https://other.example/token"
	if _, err := s.putIdentityProvider(ctx, moved); err != nil {
		t.Fatalf("putIdentityProvider = %v, want the change published", err)
	}
	if got, _ := s.getIdentityProvider(); got == nil || *got != *moved {
		t.Errorf("provider = %+v, want the moved one", got)
	}
}

// A removal whose reset fails keeps the provider and says so; the retry removes it.
func TestDeleteIdentityProvider_AFailedResetKeepsTheProvider(t *testing.T) {
	s := newTestStore(t)
	fail := false
	resets := 0
	s.SetIdentityProviderChange(func(bool) (GrantChange, error) {
		resets++
		return fakeGrant{del: func() error {
			if fail {
				return errors.New("disk full")
			}
			return nil
		}}, nil
	})
	if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
		t.Fatal(err)
	}
	fail = true
	if err := s.deleteIdentityProvider(t.Context()); !errors.Is(err, errSessionReset) {
		t.Fatalf("deleteIdentityProvider = %v, want errSessionReset", err)
	}
	if got, _ := s.getIdentityProvider(); got == nil || *got != *acme() {
		t.Errorf("provider after a failed removal = %+v, want it kept", got)
	}
	fail = false
	if err := s.deleteIdentityProvider(t.Context()); err != nil {
		t.Fatalf("the retried removal = %v", err)
	}
	if got, _ := s.getIdentityProvider(); got != nil || resets != 3 {
		t.Errorf("provider = %+v after %d resets, want none after 3", got, resets)
	}
}

// A paste installing a provider whose reset fails stores nothing, its servers included.
func TestImport_AFailedResetStoresNothing(t *testing.T) {
	s := newTestStore(t)
	s.SetIdentityProviderChange(func(bool) (GrantChange, error) {
		return fakeGrant{del: func() error { return errors.New("disk full") }}, nil
	})
	if _, err := s.importServers(t.Context(), &importRequest{identityProvider: acme()}); !errors.Is(err, errSessionReset) {
		t.Fatalf("importServers = %v, want errSessionReset", err)
	}
	if p, _ := s.getIdentityProvider(); p != nil {
		t.Errorf("provider after a failed reset = %+v, want none", p)
	}
}

func TestIdentityProviderRoute(t *testing.T) {
	s, mux := newRoutedStore(t)
	s.SetIdentityProviderStatus(func(_ context.Context, cfg *IdentityProvider) (marotte.MCPIdentityProviderPayload, *marotte.SubjectStamp) {
		p := marotte.MCPIdentityProviderPayload{Known: true}
		if cfg != nil {
			p.Status = &marotte.MCPIdentityProviderStatus{State: marotte.MCPIdentityProviderState("signed-out"), Issuer: cfg.Issuer}
		}
		return p, &marotte.SubjectStamp{Kind: "mcp_identity_provider", Version: "3"}
	})
	if rec := doJSON(t, mux, http.MethodPut, "/api/mcp/identity-provider", map[string]string{"issuer": "http://idp.example", "client_id": "c"}); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), fieldIDPIssuer) {
		t.Errorf("PUT insecure = %d %s, want 400 naming %s", rec.Code, rec.Body.String(), fieldIDPIssuer)
	}
	if rec := doJSON(t, mux, http.MethodPut, "/api/mcp/identity-provider", map[string]string{"issuer": "https://idp.example", "client_id": "c"}); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec := doJSON(t, mux, http.MethodGet, "/api/mcp/identity-provider", nil)
	var got IdentityProviderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET %s: %v", rec.Body.String(), err)
	}
	if got.Config == nil || got.Config.Issuer != "https://idp.example" || got.Status.Status == nil ||
		got.Status.Status.Issuer != "https://idp.example" || got.Subject == nil || got.Subject.Version != "3" {
		t.Errorf("GET = %s, want the config with the status read for it and its stamp", rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/mcp/identity-provider", nil); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/mcp/identity-provider", nil)
	if !strings.Contains(rec.Body.String(), `"config":null`) {
		t.Errorf("GET after DELETE = %s, want a null config", rec.Body.String())
	}
}

// A write that changes only the organization provider is a change like a server edit: the store's change callback
// runs, so every open page refetches it and an Edit opens on the stored provider. An unchanged one fires none.
func TestIdentityProviderOnlyWrites_NotifyTheChange(t *testing.T) {
	cases := []struct {
		name  string
		write func(t *testing.T, s *Store)
		want  int32
	}{
		{"a_paste_naming_only_a_provider", func(t *testing.T, s *Store) {
			if _, err := s.importServers(t.Context(), &importRequest{identityProvider: acme()}); err != nil {
				t.Fatalf("importServers: %v", err)
			}
		}, 1},
		{"a_saved_provider", func(t *testing.T, s *Store) {
			if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
				t.Fatalf("putIdentityProvider: %v", err)
			}
		}, 1},
		{"the_same_provider_saved_again", func(t *testing.T, s *Store) {
			for range 2 {
				if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
					t.Fatalf("putIdentityProvider: %v", err)
				}
			}
		}, 1},
		{"a_removed_provider", func(t *testing.T, s *Store) {
			if _, err := s.putIdentityProvider(t.Context(), acme()); err != nil {
				t.Fatalf("putIdentityProvider: %v", err)
			}
			if err := s.deleteIdentityProvider(t.Context()); err != nil {
				t.Fatalf("deleteIdentityProvider: %v", err)
			}
		}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				s, err := New(t.Context(), dir, func(context.Context) { calls.Add(1) },
					withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				tc.write(t, s)
				synctest.Wait()
				if got := calls.Load(); got != tc.want {
					t.Errorf("change callbacks = %d, want %d", got, tc.want)
				}
			})
		})
	}
}

// An unopened sign-in store refuses a first set-up too, with a reason that names the store rather than a previous
// sign-in there is none of.
func TestPutIdentityProvider_AnUnopenedStoreRefusesASetUpByItsOwnReason(t *testing.T) {
	s, mux := newRoutedStore(t)
	var asked []bool
	s.SetIdentityProviderChange(func(had bool) (GrantChange, error) {
		asked = append(asked, had)
		return nil, fmt.Errorf("open: %w", ErrGrantStoreUnopened)
	})
	rec := doJSON(t, mux, http.MethodPut, "/api/mcp/identity-provider", acme())
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "set up, changed or removed") ||
		strings.Contains(rec.Body.String(), "previous") {
		t.Errorf("PUT = %d %s, want a 503 with Retry-After, naming the unopened store", rec.Code, rec.Body.String())
	}
	if got, _ := s.getIdentityProvider(); got != nil || !slices.Equal(asked, []bool{false}) {
		t.Errorf("provider = %+v, hook asked %v; want none saved after one set-up ask", got, asked)
	}
}
