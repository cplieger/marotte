package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/securityprofile"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// fakeEngine records what was broadcast, so a test can assert the client was told. Its profile choice is
// profileChoice when set, else a fresh read of configDir.
type fakeEngine struct {
	sessionSettings            func(context.Context) string
	profileChoice              func(context.Context) (string, string, bool)
	configDir                  string
	seen                       string
	events                     []marotte.ServerEvent
	written                    [][]string
	reopens                    int
	reconciles                 int
	reconciledOnCancellableCtx bool
}

func (*fakeEngine) RegisterRoutes(*http.ServeMux) {}
func (f *fakeEngine) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	f.events = append(f.events, evt)
}
func (*fakeEngine) Shutdown(context.Context) error { return nil }
func (*fakeEngine) Epoch() string                  { return "fake-epoch" }

func (f *fakeEngine) SecurityProfileChoice(ctx context.Context) (chat, run string, saved bool) {
	if f.profileChoice != nil {
		return f.profileChoice(ctx)
	}
	var id string
	if !settings.FieldInto(ctx, f.configDir, settings.KeySecurityProfile, &id) {
		return policyfile.DefaultProfile, policyfile.DefaultRunProfile, false
	}
	if _, ok := policyfile.ProfileFor(id); !ok {
		return policyfile.DefaultProfile, policyfile.DefaultRunProfile, false
	}
	return id, id, true
}

func (f *fakeEngine) fingerprint(ctx context.Context) string {
	if f.sessionSettings == nil {
		return ""
	}
	return f.sessionSettings(ctx)
}

func (f *fakeEngine) settle(ctx context.Context) { f.seen = f.fingerprint(ctx) }

func (f *fakeEngine) ReconcileSessionSettings(ctx context.Context) {
	f.reconciles++
	if ctx.Done() != nil {
		f.reconciledOnCancellableCtx = true
	}
	if now := f.fingerprint(ctx); now != f.seen {
		f.seen = now
		f.reopens++
	}
}

// SettingsWritten records its keys and reconciles, as the runtime does for a key that is not
// security_profile.
func (f *fakeEngine) SettingsWritten(ctx context.Context, keys []string) {
	f.written = append(f.written, slices.Sorted(slices.Values(keys)))
	f.ReconcileSessionSettings(ctx)
}

type fakeReload struct{ profileChanges int }

func (f *fakeReload) SecurityProfileChanged(context.Context) { f.profileChanges++ }

// profileFixture stages a HOME and a workspace and returns the server plus both policy paths, its policy
// reporting the user and workspace stores over them as KAS would with no file referencing a preset.
// t.Setenv because policyfile.PathFor reads os.UserHomeDir, so this file is not parallel.
func profileFixture(t *testing.T, live []marotte.PolicyRule) (*Server, *fakeReload, string, string) {
	t.Helper()
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	work := t.TempDir()
	configDir := t.TempDir()
	eng := &fakeEngine{configDir: configDir}
	reload := &fakeReload{}
	pol := &fakePolicy{rules: live}
	s := &Server{
		policy:       pol,
		policyReload: reload,
		agent:        eng,
		workDir:      work,
		configDir:    configDir,
	}
	userPath, err := policyfile.PathFor(policyfile.ScopeUser, policyfile.Roots{KiroHome: filepath.Join(home, ".kiro"), WorkDir: work})
	if err != nil {
		t.Fatalf("user path: %v", err)
	}
	wsPath, err := policyfile.PathFor(policyfile.ScopeWorkspace, policyfile.Roots{KiroHome: filepath.Join(home, ".kiro"), WorkDir: work})
	if err != nil {
		t.Fatalf("workspace path: %v", err)
	}
	pol.stores = []policyfile.PresetStore{
		{Scope: policyfile.ScopeUser, File: userPath, Read: policyfile.PresetStoreRead{OK: true}},
		{Scope: policyfile.ScopeWorkspace, File: wsPath, Read: policyfile.PresetStoreRead{OK: true}},
	}
	return s, reload, userPath, wsPath
}

func postProfile(t *testing.T, s *Server, body profileBody) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := fromPage(httptest.NewRequest(http.MethodPost, "/api/permissions/profile", bytes.NewReader(b)))
	rec := httptest.NewRecorder()
	s.handlePolicyProfile(rec, req)
	return rec
}

// seedRule is a bare session-scope rule as KAS reports one it resolved from a
// preset. The source prefix is what materialisation keys on.
func seedRule(capability, preset string) marotte.PolicyRule {
	return marotte.PolicyRule{
		Capability: capability, Effect: "allow",
		Scope: "session", Source: "preset:" + preset,
	}
}

func loadRules(t *testing.T, path string) []policyfile.Rule {
	t.Helper()
	f, err := policyfile.Load(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return f.Rules
}

func ruleCapabilities(rules []policyfile.Rule) []string {
	out := make([]string, 0, len(rules))
	for i := range rules {
		out = append(out, rules[i].Capability)
	}
	slices.Sort(out)
	return out
}

func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

// TestPolicyProfile_SelectionWritesNoPolicyFile pins that no selection touches either
// permissions file (bare allows survive byte for byte; a malformed byte is never read).
func TestPolicyProfile_SelectionWritesNoPolicyFile(t *testing.T) {
	staged := []policyfile.Rule{
		{Capability: "all", Effect: policyfile.EffectAllow},
		{Capability: "sandbox_network", Effect: policyfile.EffectAllow},
		{Capability: "shell", Effect: policyfile.EffectAllow},
	}
	for _, id := range []string{
		policyfile.ProfileGuarded, policyfile.ProfileReadOnly, policyfile.ProfileTrusted,
		policyfile.ProfileUnrestricted, policyfile.ProfileCustom,
	} {
		t.Run(id+"/staged files are left byte for byte", func(t *testing.T) {
			s, reload, userPath, wsPath := profileFixture(t, []marotte.PolicyRule{seedRule("fs_read", "read-workspace")})
			for _, path := range []string{userPath, wsPath} {
				if err := savePolicy(t.Context(), path, &policyfile.File{Rules: staged}); err != nil {
					t.Fatalf("Setup: stage %s: %v", path, err)
				}
			}
			before := map[string][]byte{userPath: readBytes(t, userPath), wsPath: readBytes(t, wsPath)}

			if rec := postProfile(t, s, profileBody{Profile: id}); rec.Code != http.StatusOK {
				t.Fatalf("selecting %q: status = %d, body %s", id, rec.Code, rec.Body)
			}
			for path, want := range before {
				if got := readBytes(t, path); !bytes.Equal(got, want) {
					t.Errorf("selecting %q rewrote %s:\n%s\nwant it untouched:\n%s", id, path, got, want)
				}
			}
			var persisted string
			if !settings.FieldInto(t.Context(), s.configDir, settings.KeySecurityProfile, &persisted) || persisted != id {
				t.Errorf("selecting %q persisted %q", id, persisted)
			}
			if reload.profileChanges != 1 {
				t.Errorf("selecting %q: profile changes applied = %d, want 1", id, reload.profileChanges)
			}
		})
		t.Run(id+"/absent files stay absent", func(t *testing.T) {
			s, _, userPath, wsPath := profileFixture(t, nil)
			if rec := postProfile(t, s, profileBody{Profile: id}); rec.Code != http.StatusOK {
				t.Fatalf("selecting %q: status = %d, body %s", id, rec.Code, rec.Body)
			}
			for _, path := range []string{userPath, wsPath} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("selecting %q: os.Stat(%s) = %v, want no file created", id, path, err)
				}
			}
		})
	}
	t.Run("an unparseable user file is not read", func(t *testing.T) {
		s, _, userPath, _ := profileFixture(t, nil)
		malformed := []byte("rules: [ this is not a rule list\n")
		if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.WriteFile(userPath, malformed, 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileTrusted}); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body %s", rec.Code, rec.Body)
		}
		if got := readBytes(t, userPath); !bytes.Equal(got, malformed) {
			t.Errorf("the malformed file became %q, want it untouched", got)
		}
	})
}

// TestPolicyProfile_SeedMaterialisesTheProfileInForce pins Customize: preset rules from the
// live view, the user's rules beside them, nothing in the workspace file.
func TestPolicyProfile_SeedMaterialisesTheProfileInForce(t *testing.T) {
	live := []marotte.PolicyRule{
		seedRule("fs_read", "read-workspace"),
		seedRule("shell", "dev-shell"),
		// None is the profile's: a session consent, a baseline scope, another profile's preset.
		{Capability: "mcp", Effect: "allow", Scope: "session", Source: "consent"},
		{Capability: "fs_write", Effect: "ask", Scope: "kiro", Source: "kiro-scope"},
		seedRule("all", policyfile.PresetAllowAll),
	}
	s, reload, userPath, wsPath := profileFixture(t, live)
	if err := s.profiles().Select(t.Context(), policyfile.ProfileTrusted); err != nil {
		t.Fatalf("Setup: select trusted: %v", err)
	}
	if err := savePolicy(t.Context(), userPath, &policyfile.File{Rules: []policyfile.Rule{
		{Capability: "power", Effect: policyfile.EffectAsk},
	}}); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	if rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileCustom, Seed: true}); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}

	if got := ruleCapabilities(loadRules(t, userPath)); !slices.Equal(got, []string{"fs_read", "power", "shell"}) {
		t.Errorf("Customize left %v in the user file, want the preset rules beside the user's own (fs_read, power, shell)", got)
	}
	if _, err := os.Stat(wsPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("os.Stat(%s) = %v, want no workspace file", wsPath, err)
	}
	var persisted string
	if !settings.FieldInto(t.Context(), s.configDir, settings.KeySecurityProfile, &persisted) ||
		persisted != policyfile.ProfileCustom {
		t.Errorf("persisted %q, want %q", persisted, policyfile.ProfileCustom)
	}
	if reload.profileChanges != 1 {
		t.Errorf("profile changes applied = %d, want 1", reload.profileChanges)
	}
}

// blockConfigDir points the config dir inside a regular file so persistProfile's mkdir fails
// (uid-independent, unlike a 0500 dir).
func blockConfigDir(t *testing.T, s *Server) {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("Setup: stage the blocker: %v", err)
	}
	s.configDir = filepath.Join(blocker, "config")
}

// TestPolicyProfile_SeedPersistFailureRestoresTheUserFile pins that a failed persist takes
// the copied preset rules back out.
func TestPolicyProfile_SeedPersistFailureRestoresTheUserFile(t *testing.T) {
	s, reload, userPath, _ := profileFixture(t, []marotte.PolicyRule{seedRule("fs_read", policyfile.PresetReadWorkspace)})
	if err := savePolicy(t.Context(), userPath, &policyfile.File{Rules: []policyfile.Rule{
		{Capability: "shell", Effect: policyfile.EffectAllow},
	}}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	blockConfigDir(t, s)

	rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileCustom, Seed: true})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body %s", rec.Code, rec.Body)
	}
	if got := ruleCapabilities(loadRules(t, userPath)); !slices.Equal(got, []string{"shell"}) {
		t.Errorf("the user file holds %v after a failed Customize, want only the staged shell rule", got)
	}
	if reload.profileChanges != 0 {
		t.Errorf("profile changes applied = %d; a selection that failed must not recycle a session", reload.profileChanges)
	}
}

// A file Customize created and could not persist over is left holding no copied rule; for KAS
// a file of no rules reads as no file.
func TestCustomize_AFailedPersistOverANewFileLeavesNoCopiedRule(t *testing.T) {
	s, _, userPath, _ := profileFixture(t, []marotte.PolicyRule{seedRule("fs_read", policyfile.PresetReadWorkspace)})
	blockConfigDir(t, s)

	rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileCustom, Seed: true})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body %s", rec.Code, rec.Body)
	}
	if got := loadRules(t, userPath); len(got) != 0 {
		t.Errorf("the user file holds %v after a failed Customize, want no copied rule", ruleCapabilities(got))
	}
}

func TestWriteCustomizeError_BusyIs409(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).writeCustomizeError(t.Context(), rec, fmt.Errorf("customize: %w", policyfile.ErrBusy))

	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "the permissions file kept changing while it was saved. Try again") {
		t.Errorf("body = %s, want the busy text", rec.Body)
	}
}

// cancelOnceCopied reads as cancelled from the moment the user file holds a copied
// `fs_read` rule: a client that walks away right after Customize's first write lands.
type cancelOnceCopied struct {
	context.Context
	done chan struct{}
	path string
	once sync.Once
}

func (c *cancelOnceCopied) cancelled() bool {
	f, err := policyfile.Load(c.path)
	if err != nil {
		return false
	}
	for i := range f.Rules {
		if f.Rules[i].Capability == "fs_read" {
			c.once.Do(func() { close(c.done) })
			return true
		}
	}
	return false
}

func (c *cancelOnceCopied) Done() <-chan struct{} {
	c.cancelled()
	return c.done
}

func (c *cancelOnceCopied) Err() error {
	if c.cancelled() {
		return context.Canceled
	}
	return nil
}

// TestPolicyProfile_SeedSurvivesADisconnectAfterTheFirstWrite: Customize's two files
// must agree whenever the client leaves. Both written, or the user file as it was.
func TestPolicyProfile_SeedSurvivesADisconnectAfterTheFirstWrite(t *testing.T) {
	s, _, userPath, _ := profileFixture(t, []marotte.PolicyRule{seedRule("fs_read", policyfile.PresetReadWorkspace)})
	if err := savePolicy(t.Context(), userPath, &policyfile.File{Rules: []policyfile.Rule{
		{Capability: "shell", Effect: policyfile.EffectAllow},
	}}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	b, _ := json.Marshal(profileBody{Profile: policyfile.ProfileCustom, Seed: true})
	ctx := &cancelOnceCopied{Context: t.Context(), done: make(chan struct{}), path: userPath}
	req := fromPage(httptest.NewRequest(http.MethodPost, "/api/permissions/profile", bytes.NewReader(b)).WithContext(ctx))
	rec := httptest.NewRecorder()
	s.handlePolicyProfile(rec, req)

	profile := s.profiles().Active(t.Context())
	rules := ruleCapabilities(loadRules(t, userPath))
	both := profile == policyfile.ProfileCustom && slices.Equal(rules, []string{"fs_read", "shell"})
	neither := profile != policyfile.ProfileCustom && slices.Equal(rules, []string{"shell"})
	if !both && !neither {
		t.Errorf("after a disconnect the profile is %q and the user file holds %v (status %d), "+
			"want custom with [fs_read shell] or the old profile with [shell]", profile, rules, rec.Code)
	}
}

// TestPolicyProfile_NamedPersistFailureAnswers500: a named selection has nothing on
// disk to compensate, so a failed persist is a 500 that recycles nothing.
func TestPolicyProfile_NamedPersistFailureAnswers500(t *testing.T) {
	s, reload, _, _ := profileFixture(t, nil)
	blockConfigDir(t, s)
	if rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileTrusted}); rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body %s", rec.Code, rec.Body)
	}
	if reload.profileChanges != 0 {
		t.Errorf("profile changes applied = %d; a selection that failed must not recycle a session", reload.profileChanges)
	}
}

// TestPolicyProfile_SeedIntoAFullUserFileIsTheCallersProblem pins 400 and no write for a user
// file at the rule cap (the staged comment makes a rewrite visible).
func TestPolicyProfile_SeedIntoAFullUserFileIsTheCallersProblem(t *testing.T) {
	s, reload, userPath, _ := profileFixture(t, []marotte.PolicyRule{seedRule("fs_read", "read-workspace")})
	full := make([]policyfile.Rule, 0, 512)
	for i := range 512 {
		full = append(full, policyfile.Rule{Capability: "cap-" + strconv.Itoa(i), Effect: policyfile.EffectAsk})
	}
	if err := savePolicy(t.Context(), userPath, &policyfile.File{Rules: full}); err != nil {
		t.Fatalf("Setup: stage a full user file: %v", err)
	}
	staged := append([]byte("# hand-edited; a comment Save cannot reproduce\n"), readBytes(t, userPath)...)
	if err := os.WriteFile(userPath, staged, 0o600); err != nil {
		t.Fatalf("Setup: stage the commented file: %v", err)
	}

	rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileCustom, Seed: true})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a file at the rule cap, body %s", rec.Code, rec.Body)
	}
	if got := readBytes(t, userPath); !bytes.Equal(got, staged) {
		t.Errorf("the user file was rewritten after a refusal (%d bytes, comment kept: %t), want it untouched",
			len(got), bytes.Contains(got, []byte("# hand-edited")))
	}
	if reload.profileChanges != 0 {
		t.Errorf("profile changes applied = %d; a refused selection must not recycle a session", reload.profileChanges)
	}
}

// TestPolicyProfile_SeedRefusesAnUnparseableUserFile: Customize must read the user
// file to add to it, so a hand-edit marotte cannot parse is refused with 409 and left
// on disk for the user to fix.
func TestPolicyProfile_SeedRefusesAnUnparseableUserFile(t *testing.T) {
	s, reload, userPath, _ := profileFixture(t, []marotte.PolicyRule{seedRule("fs_read", "read-workspace")})
	malformed := []byte("rules: [ this is not a rule list\n")
	if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
		t.Fatalf("Setup: stage the directory: %v", err)
	}
	if err := os.WriteFile(userPath, malformed, 0o600); err != nil {
		t.Fatalf("Setup: stage the malformed file: %v", err)
	}

	rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileCustom, Seed: true})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409, body %s", rec.Code, rec.Body)
	}
	if got := readBytes(t, userPath); !bytes.Equal(got, malformed) {
		t.Errorf("the unparseable file was rewritten as %q, want it left byte-for-byte alone", got)
	}
	var persisted string
	if settings.FieldInto(t.Context(), s.configDir, settings.KeySecurityProfile, &persisted) && persisted != "" {
		t.Errorf("persisted %q on a refused selection", persisted)
	}
	if reload.profileChanges != 0 {
		t.Errorf("profile changes applied = %d; a refused selection recycled a session", reload.profileChanges)
	}
}

// TestPolicyProfile_SeedFailsClosed pins that a Customize unable to read the profile leaves
// everything alone.
func TestPolicyProfile_SeedFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		live []marotte.PolicyRule
	}{
		// Nothing preset-sourced is indistinguishable from a session not yet started.
		{"no preset rules in force", []marotte.PolicyRule{
			{Capability: "fs_write", Effect: "ask", Scope: "kiro", Source: "kiro-scope"},
		}},
		{"no live policy at all", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, reload, userPath, _ := profileFixture(t, tc.live)
			staged := []policyfile.Rule{{Capability: "shell", Effect: "allow"}}
			if err := savePolicy(t.Context(), userPath, &policyfile.File{Rules: staged}); err != nil {
				t.Fatalf("stage: %v", err)
			}

			rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileCustom, Seed: true})
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503", rec.Code)
			}
			if got := loadRules(t, userPath); len(got) != 1 || got[0].Capability != "shell" {
				t.Errorf("the staged policy was disturbed: %v", got)
			}
			var persisted string
			if settings.FieldInto(t.Context(), s.configDir, settings.KeySecurityProfile, &persisted) && persisted != "" {
				t.Errorf("persisted %q on a refused switch", persisted)
			}
			if reload.profileChanges != 0 {
				t.Errorf("recycled a session for a switch that did not happen")
			}
		})
	}
}

// TestPolicyProfile_Refusals pins 400 for an unknown id and for seed on a named profile.
func TestPolicyProfile_Refusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		body profileBody
	}{
		{"unknown profile", profileBody{Profile: "yolo"}},
		{"empty profile", profileBody{}},
		{"seed on a named profile", profileBody{Profile: policyfile.ProfileTrusted, Seed: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, reload, userPath, _ := profileFixture(t, []marotte.PolicyRule{seedRule("fs_read", "read-workspace")})
			if rec := postProfile(t, s, tc.body); rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
			if _, err := os.Stat(userPath); err == nil {
				t.Error("a refused request wrote a policy file")
			}
			if reload.profileChanges != 0 {
				t.Error("a refused request recycled a session")
			}
		})
	}
}

// TestPolicyProfile_PersistKeepsSiblingSettings pins that the profile write merges.
func TestPolicyProfile_PersistKeepsSiblingSettings(t *testing.T) {
	s, _, _, _ := profileFixture(t, nil)
	path := filepath.Join(s.configDir, settings.Filename)
	if err := os.WriteFile(path, []byte(`{"last_merge_method":"squash","supervised_default":true}`), 0o600); err != nil {
		t.Fatalf("stage settings: %v", err)
	}

	if rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileReadOnly}); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var method string
	if !settings.FieldInto(t.Context(), s.configDir, settings.KeyLastMergeMethod, &method) || method != "squash" {
		t.Errorf("last_merge_method = %q, want it carried over", method)
	}
	var profile string
	settings.FieldInto(t.Context(), s.configDir, settings.KeySecurityProfile, &profile)
	if profile != policyfile.ProfileReadOnly {
		t.Errorf("profile = %q, want %q", profile, policyfile.ProfileReadOnly)
	}
}

// TestPolicyView_CarriesTheLadderAndTheActiveProfile: the picker renders from this,
// so a stale or reordered ladder here is a picker that offers the wrong postures.
func TestPolicyView_CarriesTheLadderAndTheActiveProfile(t *testing.T) {
	s, _, _, _ := profileFixture(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/permissions", nil)
	rec := httptest.NewRecorder()
	s.handlePolicyView(rec, req)

	var view marotte.PolicyView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := policyfile.Profiles()
	if len(view.Profiles) != len(want) {
		t.Fatalf("profiles = %d, want %d", len(view.Profiles), len(want))
	}
	for i := range want {
		if view.Profiles[i].ID != want[i].ID {
			t.Errorf("profile %d = %q, want %q; the ladder's order is part of the payload", i, view.Profiles[i].ID, want[i].ID)
		}
		if !slices.Equal(view.Profiles[i].Presets, want[i].Presets) {
			t.Errorf("profile %q presets = %v, want %v", want[i].ID, view.Profiles[i].Presets, want[i].Presets)
		}
	}
	// Unset resolves to the default, or the picker would open on no selection.
	if view.Profile != policyfile.DefaultProfile {
		t.Errorf("active profile = %q, want the default %q", view.Profile, policyfile.DefaultProfile)
	}
}

func getProfileView(t *testing.T, s *Server) marotte.SecurityProfileView {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handlePolicyProfile(rec, httptest.NewRequest(http.MethodGet, "/api/permissions/profile", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body %s", rec.Code, rec.Body)
	}
	var view marotte.SecurityProfileView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return view
}

// TestProfileView_CarriesTheLadderAndTheNewChatDefault: the chat pill renders the ladder and marks the
// profile a new chat starts on, so a stale default here is a pill that names the wrong starting point.
func TestProfileView_CarriesTheLadderAndTheNewChatDefault(t *testing.T) {
	s, _, _, _ := profileFixture(t, nil)
	view := getProfileView(t, s)
	want := policyfile.Profiles()
	if len(view.Profiles) != len(want) {
		t.Fatalf("profiles = %d, want %d", len(view.Profiles), len(want))
	}
	for i := range want {
		if view.Profiles[i].ID != want[i].ID {
			t.Errorf("profile %d = %q, want %q", i, view.Profiles[i].ID, want[i].ID)
		}
	}
	if view.Default != policyfile.ProfileDelegated {
		t.Errorf("unset default = %q, want delegated", view.Default)
	}
	if rec := postProfile(t, s, profileBody{Profile: policyfile.ProfileReadOnly}); rec.Code != http.StatusOK {
		t.Fatalf("select: status = %d, body %s", rec.Code, rec.Body)
	}
	if got := getProfileView(t, s).Default; got != policyfile.ProfileReadOnly {
		t.Errorf("default after selecting read-only = %q", got)
	}
}

// Both views report the engine's choice, the one a new chat's door is pinned to, not a fresh read of config.json:
// while it cannot be read, the door keeps the last readable profile.
func TestProfileViews_ReportTheEnginesChoiceOverAnUnreadableConfig(t *testing.T) {
	s, _, _, _ := profileFixture(t, nil)
	s.agent.(*fakeEngine).profileChoice = func(context.Context) (string, string, bool) {
		return policyfile.ProfileTrusted, policyfile.ProfileTrusted, true
	}
	if err := os.WriteFile(filepath.Join(s.configDir, settings.Filename), []byte(`{"security_profile":`), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if view, _ := getPolicyView(t, s); view.Profile != policyfile.ProfileTrusted || view.RunProfile != policyfile.ProfileTrusted ||
		!view.ProfileSaved {
		t.Errorf("policy view: profile %q run %q saved %v, want the engine's saved trusted", view.Profile, view.RunProfile,
			view.ProfileSaved)
	}
	if got := getProfileView(t, s).Default; got != policyfile.ProfileTrusted {
		t.Errorf("profile view default = %q, want the engine's trusted", got)
	}
}

// TestProfileView_SavedGrants: a chat's profile adds presets on top of the files and cannot subtract, so the
// pill must know when any file a chat session reads grants on its own.
func TestProfileView_SavedGrants(t *testing.T) {
	t.Run("no files", func(t *testing.T) {
		s, _, _, _ := profileFixture(t, nil)
		if getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = true with no permissions file")
		}
	})
	t.Run("only a deny rule", func(t *testing.T) {
		s, _, userPath, _ := profileFixture(t, nil)
		if err := savePolicy(t.Context(), userPath, &policyfile.File{Rules: []policyfile.Rule{
			{Capability: "shell", Effect: policyfile.EffectDeny, Match: []string{"rm *"}},
		}}); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = true for a file that only denies")
		}
	})
	t.Run("an allow rule in the user file", func(t *testing.T) {
		s, _, userPath, _ := profileFixture(t, nil)
		saveAllowRule(t, userPath)
		if !getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = false with an allow rule in the user file")
		}
	})
	t.Run("an additional directory file grants", func(t *testing.T) {
		s, _, _, _ := profileFixture(t, nil)
		extra := t.TempDir()
		path := filepath.Join(extra, ".kiro", "settings", "permissions.yaml")
		saveAllowRule(t, path)
		pol := s.policy.(*fakePolicy)
		pol.stores = append(pol.stores, policyfile.PresetStore{
			Scope: policyfile.ScopeWorkspace, File: path, Read: policyfile.PresetStoreRead{OK: true},
		})
		if !getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = false with an allow rule in an additional directory's file")
		}
	})
	t.Run("an unknown preset grants nothing", func(t *testing.T) {
		s, _, _, wsPath := profileFixture(t, nil)
		writePolicyBytes(t, wsPath, "policies:\n  - dev-shel\n")
		s.policy.(*fakePolicy).stores[1].Read.Presets = []policyfile.PresetReference{{Status: "unknown"}}
		if getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = true for a preset id KAS does not know and applies nothing from")
		}
	})
	t.Run("a preset kas applies", func(t *testing.T) {
		s, _, _, _ := profileFixture(t, nil)
		s.policy.(*fakePolicy).stores[1].Read.Presets = []policyfile.PresetReference{{Status: "applies"}}
		if !getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = false with a preset KAS applies from the workspace file")
		}
	})
	t.Run("a file kas refused", func(t *testing.T) {
		s, _, _, wsPath := profileFixture(t, nil)
		saveAllowRule(t, wsPath)
		s.policy.(*fakePolicy).stores[1].Read = policyfile.PresetStoreRead{}
		if getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = true for a file KAS skipped and loads nothing from")
		}
	})
	t.Run("engine error", func(t *testing.T) {
		s, _, userPath, _ := profileFixture(t, nil)
		saveAllowRule(t, userPath)
		s.policy.(*fakePolicy).storesErr = context.DeadlineExceeded
		view := getProfileView(t, s)
		if view.SavedGrants {
			t.Error("saved_grants = true while the engine could not say which files a session reads")
		}
		if len(view.Profiles) != len(policyfile.Profiles()) || view.Default != policyfile.DefaultProfile {
			t.Errorf("view = %+v, want the ladder and the default despite the engine error", view)
		}
	})
	t.Run("no engine wired", func(t *testing.T) {
		s, _, userPath, _ := profileFixture(t, nil)
		saveAllowRule(t, userPath)
		s.policy = nil
		if getProfileView(t, s).SavedGrants {
			t.Error("saved_grants = true with no engine to name the files a session reads")
		}
	})
}

func saveAllowRule(t *testing.T, path string) {
	t.Helper()
	if err := savePolicy(t.Context(), path, &policyfile.File{Rules: []policyfile.Rule{
		{Capability: "shell", Effect: policyfile.EffectAllow, Match: []string{"make *"}},
	}}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

func writePolicyBytes(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

func TestPolicyProfile_RefusesOtherMethods(t *testing.T) {
	s, _, _, _ := profileFixture(t, nil)
	rec := httptest.NewRecorder()
	s.handlePolicyProfile(rec, httptest.NewRequest(http.MethodDelete, "/api/permissions/profile", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE status = %d, want 405", rec.Code)
	}
}

// assertOwnerOnly fails unless rec is the 403 owner_only refusal.
func assertOwnerOnly(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403: %s", rec.Code, rec.Body)
	}
	var body ownerOnlyBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	if body.Reason != apicaller.ReasonOwnerOnly || body.Error == "" {
		t.Errorf("body = %+v, want reason %q with an error sentence", body, apicaller.ReasonOwnerOnly)
	}
}

func TestPolicyProfileAndRules_ProgramRefused(t *testing.T) {
	t.Run("profile select", func(t *testing.T) {
		s, reload, userPath, wsPath := profileFixture(t, nil)
		b, _ := json.Marshal(profileBody{Profile: policyfile.ProfileUnrestricted})
		rec := httptest.NewRecorder()
		s.handlePolicyProfile(rec, httptest.NewRequest(http.MethodPost, "/api/permissions/profile", bytes.NewReader(b)))
		assertOwnerOnly(t, rec)
		if _, err := os.Stat(filepath.Join(s.configDir, settings.Filename)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("os.Stat(config.json) = %v, want no file written", err)
		}
		if reload.profileChanges != 0 {
			t.Errorf("profile changes applied = %d, want 0", reload.profileChanges)
		}
		for _, path := range []string{userPath, wsPath} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("os.Stat(%s) = %v, want no file created", path, err)
			}
		}
	})
	t.Run("rule add", func(t *testing.T) {
		s, _, userPath, _ := profileFixture(t, nil)
		b, _ := json.Marshal(policyRuleBody{Op: "add", Scope: "user", Capability: "shell", Effect: "allow"})
		rec := httptest.NewRecorder()
		s.handlePolicyRules(rec, httptest.NewRequest(http.MethodPost, "/api/permissions/rules", bytes.NewReader(b)))
		assertOwnerOnly(t, rec)
		if _, err := os.Stat(userPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("os.Stat(%s) = %v, want no file created", userPath, err)
		}
	})
	t.Run("profile view stays open", func(t *testing.T) {
		s, _, _, _ := profileFixture(t, nil)
		rec := httptest.NewRecorder()
		s.handlePolicyProfile(rec, httptest.NewRequest(http.MethodGet, "/api/permissions/profile", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET status = %d, want 200: %s", rec.Code, rec.Body)
		}
	})
}

func TestPolicyProfile_AnUnknownProfileIsRefusedWithoutItsName(t *testing.T) {
	s, _, _, _ := profileFixture(t, nil)
	rec := postProfile(t, s, profileBody{Profile: "ghp_s3cr3t"})
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "s3cr3t") ||
		!strings.Contains(rec.Body.String(), "unknown security profile") {
		t.Errorf("POST unknown profile = %d %s, want 400 without the submitted name", rec.Code, rec.Body.String())
	}
}

// Customize's refusal before it copies anything carries its code, so the client reads it as a write that ran nothing.
func TestWriteCustomizeError_AnUnreadPolicyCarriesItsCode(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	(&Server{}).writeCustomizeError(t.Context(), rec, fmt.Errorf("copy: %w", securityprofile.ErrNoLivePolicy))
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusServiceUnavailable ||
		body.Code != codeLivePolicyUnread {
		t.Errorf("answer = %d %s, want 503 with code %s", rec.Code, rec.Body, codeLivePolicyUnread)
	}
}
