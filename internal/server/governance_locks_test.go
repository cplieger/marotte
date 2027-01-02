package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

type fakeLocks map[string]marotte.GovernanceLock

func (f fakeLocks) GovernanceLocks() map[string]marotte.GovernanceLock { return f }

// liveLocks is a lock map that moves while the server holds it, as the runtime's does.
type liveLocks struct {
	m  map[string]marotte.GovernanceLock
	mu sync.Mutex
}

func (l *liveLocks) set(m map[string]marotte.GovernanceLock) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.m = m
}

func (l *liveLocks) GovernanceLocks() map[string]marotte.GovernanceLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m
}

// argsRunner is a kiro-cli settings store answering as the pinned 3.5.0 does: the list prints
// only the keys that hold a value, a write sets one and --delete unsets one.
type argsRunner struct {
	store      map[string]string
	onWrite    func(key, value string)
	runs       [][]string
	mu         sync.Mutex
	failWrites bool
}

func (a *argsRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	if len(args) == 3 && args[1] != "--delete" && a.onWrite != nil {
		a.onWrite(args[1], args[2])
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.runs = append(a.runs, args)
	if len(args) != 3 {
		return nil, fmt.Errorf("argsRunner: unexpected Run args %v", args)
	}
	if a.failWrites {
		return nil, errors.New("refused")
	}
	if args[1] == "--delete" {
		delete(a.store, args[2])
		return nil, nil
	}
	if a.store == nil {
		a.store = map[string]string{}
	}
	a.store[args[1]] = args[2]
	return nil, nil
}

func (a *argsRunner) RunStdoutCapped(_ context.Context, _ int, args ...string) ([]byte, bool, error) {
	if !slices.Equal(args, settingsListArgs) {
		return nil, false, fmt.Errorf("argsRunner: unexpected RunStdoutCapped args %v", args)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	doc := make(map[string]json.RawMessage, len(a.store))
	for k, v := range a.store {
		doc[k] = json.RawMessage(v)
	}
	out, err := json.Marshal(doc)
	return out, false, err
}

func (a *argsRunner) value(key string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.store[key]
}

func putKiroSetting(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.writeKiroSetting(rec, httptest.NewRequest(http.MethodPut, "/api/kiro-settings", bytes.NewReader([]byte(body))))
	return rec
}

func TestWriteKiroSetting_RefusesAValueTheOrganizationLocked(t *testing.T) {
	runner := &argsRunner{}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: fakeLocks{
		marotte.LockTelemetry: {Value: true, Source: marotte.LockSourceOrganization, Reason: "Set by your organization"},
	}}

	if rec := putKiroSetting(t, s, `{"key":"telemetry.enabled","value":"false"}`); rec.Code != http.StatusConflict {
		t.Fatalf("PUT telemetry false under an on lock = %d, want 409: %s", rec.Code, rec.Body)
	}
	if len(runner.runs) != 0 {
		t.Errorf("a refused write still ran kiro-cli: %v", runner.runs)
	}
	if rec := putKiroSetting(t, s, `{"key":"telemetry.enabled","value":"true"}`); rec.Code != http.StatusOK {
		t.Errorf("PUT telemetry true under an on lock = %d, want 200: %s", rec.Code, rec.Body)
	}
	if rec := putKiroSetting(t, s, `{"key":"hooks.showStatus","value":"false"}`); rec.Code != http.StatusOK {
		t.Errorf("PUT an unlocked key = %d, want 200: %s", rec.Code, rec.Body)
	}
}

func environmentTelemetryLock() fakeLocks {
	return fakeLocks{marotte.LockTelemetry: {
		Value: false, Source: marotte.LockSourceEnvironment, Reason: "Turned off by Q_DISABLE_TELEMETRY in Marotte's environment",
	}}
}

// kiro-cli's own processes inherit the opt-out variable, so the lock writes nothing into kiro-cli's store, where it
// would outlive the variable.
func TestApplyGovernanceLocks_LeavesKiroCLIUntouchedForAnEnvironmentLock(t *testing.T) {
	runner := &argsRunner{store: map[string]string{"telemetry.enabled": "true"}}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: environmentTelemetryLock()}
	s.ApplyGovernanceLocks(t.Context())
	for _, run := range runner.runs {
		if len(run) == 3 {
			t.Errorf("an environment lock ran the kiro-cli write %v", run)
		}
	}
	if got := runner.value("telemetry.enabled"); got != "true" {
		t.Errorf("kiro-cli holds telemetry.enabled = %q under an environment lock, want the user's \"true\"", got)
	}
	if len(s.heldKiroPrefs.held) != 0 {
		t.Errorf("an environment lock holds %v, want nothing held", s.heldKiroPrefs.held)
	}
}

func TestWriteKiroSetting_RefusesAValueTheEnvironmentLocked(t *testing.T) {
	runner := &argsRunner{}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: environmentTelemetryLock()}
	rec := putKiroSetting(t, s, `{"key":"telemetry.enabled","value":"true"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("PUT telemetry true under the environment lock = %d, want 409: %s", rec.Code, rec.Body)
	}
	if want := "Turned off by Q_DISABLE_TELEMETRY in Marotte's environment"; !bytes.Contains(rec.Body.Bytes(), []byte(want)) {
		t.Errorf("409 body = %s, want the lock's reason %q", rec.Body, want)
	}
	if len(runner.runs) != 0 {
		t.Errorf("a refused write still ran kiro-cli: %v", runner.runs)
	}
}

// The user's own value under a lock is remembered, so a restart while the lock stands still restores it.
func TestApplyGovernanceLocks_ARestartUnderTheLockKeepsTheUserValue(t *testing.T) {
	const key = "telemetry.enabled"
	locked := map[string]marotte.GovernanceLock{marotte.LockTelemetry: {Value: true, Source: marotte.LockSourceOrganization}}
	boot := func(st *settings.Store, runner *argsRunner, gov *liveLocks) *Server {
		s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: st, governance: gov}
		s.ApplyGovernanceLocks(t.Context())
		return s
	}
	t.Run("value_held_from_before_the_restart", func(t *testing.T) {
		st := testsupport.Settings(t, `{}`)
		runner := &argsRunner{store: map[string]string{key: "false"}}
		gov := &liveLocks{m: locked}
		boot(st, runner, gov)
		restarted := boot(st, runner, gov)
		gov.set(nil)
		restarted.ApplyGovernanceLocks(t.Context())
		if got := runner.value(key); got != "false" {
			t.Errorf("after a restart under the lock and its lift kiro-cli holds %s = %q, want the user's \"false\"", key, got)
		}
		var held map[string]*string
		if st.Recall(settings.KeyHeldKiroSettings, &held); len(held) != 0 {
			t.Errorf("after the lift %v is still remembered", held)
		}
	})
	t.Run("value_the_user_chose_under_the_lock", func(t *testing.T) {
		st := testsupport.Settings(t, `{}`)
		runner := &argsRunner{store: map[string]string{key: "false"}}
		gov := &liveLocks{m: locked}
		s := boot(st, runner, gov)
		if rec := putKiroSetting(t, s, `{"key":"`+key+`","value":"true"}`); rec.Code != http.StatusOK {
			t.Fatalf("PUT %s true under an on lock = %d, want 200: %s", key, rec.Code, rec.Body)
		}
		restarted := boot(st, runner, gov)
		gov.set(nil)
		restarted.ApplyGovernanceLocks(t.Context())
		if got := runner.value(key); got != "true" {
			t.Errorf("after a restart and the lift kiro-cli holds %s = %q, want the \"true\" chosen under the lock", key, got)
		}
	})
	t.Run("value_kiro_cli_cannot_take_is_ignored", func(t *testing.T) {
		st := testsupport.Settings(t, `{}`)
		if err := st.Remember(t.Context(), settings.KeyHeldKiroSettings, map[string]string{key: "--help"}); err != nil {
			t.Fatalf("Setup: write %s: %v", settings.KeyHeldKiroSettings, err)
		}
		runner := &argsRunner{store: map[string]string{key: "false"}}
		gov := &liveLocks{m: locked}
		s := boot(st, runner, gov)
		gov.set(nil)
		s.ApplyGovernanceLocks(t.Context())
		if got := runner.value(key); got != "false" {
			t.Errorf("over an invalid stored value the lift leaves %s = %q, want the user's \"false\" read from kiro-cli", key, got)
		}
	})
}

// A lock pins kiro-cli's one store to the organization's value; lifting it writes the
// user's own choice back, including one recorded while the lock held.
func TestApplyGovernanceLocks_RestoresTheUserValueWhenTheLockLifts(t *testing.T) {
	const key = "telemetry.enabled"
	locked := map[string]marotte.GovernanceLock{marotte.LockTelemetry: {Value: true}}
	t.Run("lock_then_unlock", func(t *testing.T) {
		runner := &argsRunner{store: map[string]string{key: "false"}}
		gov := &liveLocks{m: locked}
		s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: gov}
		s.ApplyGovernanceLocks(t.Context())
		if got := runner.value(key); got != "true" {
			t.Fatalf("under the lock kiro-cli holds %s = %q, want the organization's \"true\"", key, got)
		}
		s.ApplyGovernanceLocks(t.Context())
		gov.set(nil)
		s.ApplyGovernanceLocks(t.Context())
		if got := runner.value(key); got != "false" {
			t.Errorf("after the lock lifted kiro-cli holds %s = %q, want the user's \"false\" back", key, got)
		}
	})
	t.Run("restore_retries_after_a_failure", func(t *testing.T) {
		runner := &argsRunner{store: map[string]string{key: "false"}}
		gov := &liveLocks{m: locked}
		s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: gov}
		s.ApplyGovernanceLocks(t.Context())
		gov.set(nil)
		runner.failWrites = true
		s.ApplyGovernanceLocks(t.Context())
		runner.failWrites = false
		s.ApplyGovernanceLocks(t.Context())
		if got := runner.value(key); got != "false" {
			t.Errorf("after a failed then a retried restore kiro-cli holds %s = %q, want \"false\"", key, got)
		}
	})
}

// A user write that checked the lock before it moved must not land over the
// organization's value: the lock application waits for it, then pins the store.
func TestWriteKiroSetting_ACrossingLockWinsOverTheUserWrite(t *testing.T) {
	const key = "telemetry.enabled"
	runner := &argsRunner{store: map[string]string{key: "true"}}
	gov := &liveLocks{}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: gov}
	applied := make(chan struct{})
	runner.onWrite = func(_, value string) {
		if value != "false" {
			return
		}
		runner.onWrite = nil
		gov.set(map[string]marotte.GovernanceLock{marotte.LockTelemetry: {Value: true}})
		go func() {
			s.ApplyGovernanceLocks(t.Context())
			close(applied)
		}()
		// Bounded: a lock application that is not held off finishes well inside it.
		select {
		case <-applied:
		case <-time.After(200 * time.Millisecond):
		}
	}
	if rec := putKiroSetting(t, s, `{"key":"`+key+`","value":"false"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT %s false before the lock = %d, want 200: %s", key, rec.Code, rec.Body)
	}
	<-applied
	if got := runner.value(key); got != "true" {
		t.Errorf("after a lock crossed the user's write kiro-cli holds %s = %q, want the organization's \"true\"", key, got)
	}
	gov.set(nil)
	s.ApplyGovernanceLocks(t.Context())
	if got := runner.value(key); got != "false" {
		t.Errorf("after the crossing lock lifted kiro-cli holds %s = %q, want the user's \"false\"", key, got)
	}
}

// The browser can see an unlock before the server's lock hook has run, so a user
// write made in that window must survive the restore of the older preference.
func TestWriteKiroSetting_AWriteAfterTheUnlockOutlivesThePendingRestore(t *testing.T) {
	const key = "telemetry.enabled"
	runner := &argsRunner{store: map[string]string{key: "false"}}
	gov := &liveLocks{m: map[string]marotte.GovernanceLock{marotte.LockTelemetry: {Value: false}}}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: gov}
	s.ApplyGovernanceLocks(t.Context())
	gov.set(nil)
	if rec := putKiroSetting(t, s, `{"key":"`+key+`","value":"true"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT %s true after the unlock = %d, want 200: %s", key, rec.Code, rec.Body)
	}
	s.ApplyGovernanceLocks(t.Context())
	if got := runner.value(key); got != "true" {
		t.Errorf("after the delayed restore kiro-cli holds %s = %q, want the user's newer \"true\"", key, got)
	}
}

// kiro-cli holds the organization's value while a lock stands, so a read must
// report the user's own value, which the client shows again on unlock.
func TestReadKiroSettings_ReportsTheHeldUserValue(t *testing.T) {
	const key = "telemetry.enabled"
	runner := &argsRunner{store: map[string]string{key: "false"}}
	gov := &liveLocks{m: map[string]marotte.GovernanceLock{marotte.LockTelemetry: {Value: true}}}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: gov}
	read := func() string {
		t.Helper()
		rec := httptest.NewRecorder()
		s.readKiroSettings(rec, httptest.NewRequest(http.MethodGet, "/api/kiro-settings?keys="+key, nil))
		var body struct {
			Settings map[string]string `json:"settings"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("GET /api/kiro-settings body %q: %v", rec.Body, err)
		}
		return body.Settings[key]
	}
	s.ApplyGovernanceLocks(t.Context())
	if got := read(); got != "false" {
		t.Errorf("GET %s under the lock = %q, want the user's \"false\" (kiro-cli holds %q)", key, got, runner.value(key))
	}
	gov.set(nil)
	if got := read(); got != "false" {
		t.Errorf("GET %s with the restore pending = %q, want the user's \"false\"", key, got)
	}
}

// A user with no value of their own reads "" under the lock, so the switch shows kiro-cli's default
// on unlock rather than the organization's value.
func TestReadKiroSettings_ReportsAHeldUnsetValueAsUnset(t *testing.T) {
	const key = "telemetry.enabled"
	cli := &seedStoreCLI{}
	s := &Server{cliRunner: cli, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: fakeLocks{
		marotte.LockTelemetry: {Value: false, Source: marotte.LockSourceOrganization},
	}}
	s.ApplyGovernanceLocks(t.Context())
	if got, _ := cli.value(key); got != "false" {
		t.Fatalf("Setup: under the lock kiro-cli holds %s = %q, want the organization's \"false\"", key, got)
	}

	rec := httptest.NewRecorder()
	s.readKiroSettings(rec, httptest.NewRequest(http.MethodGet, "/api/kiro-settings?keys="+key, nil))
	var body struct {
		Settings map[string]string `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET /api/kiro-settings body %q: %v", rec.Body, err)
	}
	if got, ok := body.Settings[key]; !ok || got != "" {
		t.Errorf("GET %s under the lock = (%q, present=%v), want \"\" (the user had no value)", key, got, ok)
	}
}

func TestSettingsWrite_ReopensOpenChatsWhenASessionSettingMoved(t *testing.T) {
	st := testsupport.Settings(t, `{}`)
	eng := &fakeEngine{sessionSettings: func(context.Context) string { return strconv.FormatBool(st.Now().BackgroundJobs) }}
	s := &Server{agent: eng, settings: st}
	eng.settle(t.Context())

	patchSettings(t.Context(), t, s, `{"background_jobs": false}`)
	if eng.reopens != 1 {
		t.Errorf("a PATCH that moved a session setting reopened %d times, want 1", eng.reopens)
	}
	patchSettings(t.Context(), t, s, `{"background_jobs": false}`)
	if eng.reopens != 1 {
		t.Errorf("a PATCH that rewrote the same value reopened (%d reopens)", eng.reopens)
	}
}

func telemetryEngine(runner *argsRunner) *fakeEngine {
	return &fakeEngine{sessionSettings: func(context.Context) string { return runner.value("telemetry.enabled") }}
}

func TestWriteKiroSetting_ReachesResidentSessionsWhenTheSwitchMoved(t *testing.T) {
	runner := &argsRunner{store: map[string]string{"telemetry.enabled": "true"}}
	eng := telemetryEngine(runner)
	eng.settle(t.Context())
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), agent: eng}

	if rec := putKiroSetting(t, s, `{"key":"telemetry.enabled","value":"false"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT telemetry false = %d, want 200: %s", rec.Code, rec.Body)
	}
	if eng.reopens != 1 {
		t.Errorf("turning telemetry off reopened open chats %d times, want 1", eng.reopens)
	}
	runner.failWrites = true
	if rec := putKiroSetting(t, s, `{"key":"telemetry.enabled","value":"true"}`); rec.Code != http.StatusBadGateway {
		t.Fatalf("PUT refused by kiro-cli = %d, want 502: %s", rec.Code, rec.Body)
	}
	if eng.reopens != 1 {
		t.Errorf("a write kiro-cli refused reopened open chats (%d reopens)", eng.reopens)
	}
}

// The effective settings carry hooks.showStatus, so its write tells every tab to reread them; another key does not.
func TestWriteKiroSetting_AnnouncesTheHookStatusSwitch(t *testing.T) {
	runner := &argsRunner{}
	eng := &fakeEngine{}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), agent: eng}
	s.settings.OnSave(eng.Broadcast)
	settingsEvents := func() int {
		n := 0
		for _, e := range eng.events {
			if e.Type == marotte.EventSettingsUpdated {
				n++
			}
		}
		return n
	}
	if rec := putKiroSetting(t, s, `{"key":"telemetry.enabled","value":"false"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT telemetry = %d: %s", rec.Code, rec.Body)
	}
	if n := settingsEvents(); n != 0 {
		t.Errorf("a telemetry write announced settings %d times, want 0", n)
	}
	if rec := putKiroSetting(t, s, `{"key":"hooks.showStatus","value":"false"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT hooks.showStatus = %d: %s", rec.Code, rec.Body)
	}
	if n := settingsEvents(); n != 1 {
		t.Errorf("a hooks.showStatus write announced settings %d times, want 1", n)
	}
}

// Lifting a lock writes the user's own value back after the agent reconciled the lock change,
// so the restore itself must reach resident sessions still on the organization's value.
func TestApplyGovernanceLocks_ReachesResidentSessionsWhenALiftRestoresTheUserValue(t *testing.T) {
	runner := &argsRunner{store: map[string]string{"telemetry.enabled": "false"}}
	gov := &liveLocks{m: map[string]marotte.GovernanceLock{marotte.LockTelemetry: {Value: true}}}
	eng := telemetryEngine(runner)
	eng.settle(t.Context())
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), governance: gov, agent: eng}
	s.ApplyGovernanceLocks(t.Context())
	reopensUnderLock := eng.reopens

	gov.set(nil)
	s.ApplyGovernanceLocks(t.Context())

	if eng.reopens != reopensUnderLock+1 {
		t.Errorf("restoring the user's telemetry off reopened open chats %d times, want 1", eng.reopens-reopensUnderLock)
	}
}

// internal/agent's kiroCLIWrites routes each of these (live, reload, engine restart or none); a new key needs a row there.
func TestAllowedKiroSettings_EachHasARoute(t *testing.T) {
	want := []string{
		"chat.defaultModel", "chat.disableInheritingDefaultResources", "chat.enableKnowledge", "chat.enablePromptHints",
		"chat.enableSubagent", "hooks.showStatus", "telemetry.enabled",
	}
	if got := slices.Sorted(maps.Keys(allowedKiroSettings)); !slices.Equal(got, want) {
		t.Errorf("allowedKiroSettings = %v, want %v (classify a new key in internal/agent's kiroCLIWrites)", got, want)
	}
}
