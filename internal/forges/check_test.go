package forges

// The check: the one writer of a connection's status after Load, run by the keeper for every usable row each pass and
// by the Check route.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/testsupport"
)

func TestKeeper_ATemporaryFailureStaysUsableAndHeals(t *testing.T) {
	r := checkManager(t, scripted(errTransient, nil))
	k := NewKeeper(r.m)

	k.pass(t.Context())
	if got := viewFor(t, r.m, ghID); got.Status != forgeRetrying {
		t.Fatalf("row after a transient failure = %+v, want retrying", got)
	}
	if _, err := r.m.reader(ghID); err != nil {
		t.Errorf("reader() of a retrying row = %v, want its handle: an outage leaves the row usable", err)
	}
	k.pass(t.Context())
	if got := viewFor(t, r.m, ghID); got.Status != forgeConnected || got.Error != nil {
		t.Errorf("row after the forge answered again = %+v, want connected with no error", got)
	}
	if got := r.changes.all(); len(got) != 2 {
		t.Errorf("notified %+v, want one change into retrying and one out of it", got)
	}
}

func TestKeeper_APolicyOrTLSFailureStaysUsableAndHeals(t *testing.T) {
	m := checkManager(t, scripted(
		&forgeapi.Error{
			Op: "Whoami", Kind: forgeapi.KindUpstream, Code: forgeapi.CodePrivateAddressRefused,
			Message: "the instance resolved to a private address",
		},
		&forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindUpstream, Message: "x509: certificate signed by unknown authority"},
		nil,
	)).m
	k := NewKeeper(m)

	for _, want := range []ForgeStatus{forgeRetrying, forgeRetrying, forgeConnected} {
		k.pass(t.Context())
		if got := viewFor(t, m, ghID); got.Status != want {
			t.Errorf("row after a pass = %+v, want %s", got, want)
		}
	}
}

// Every check of a site that never answers ends inside its own time, says so with the site's name, and still saves.
func TestCheck_ASiteThatNeverAnswers(t *testing.T) {
	isolateGit(t)
	synctest.Test(t, func(t *testing.T) {
		core := &whoSite{block: make(chan struct{})}
		s := githubRecord()
		s.Standing = standingRefused
		r := newRig(t, t.TempDir(), always(core))
		seed(t, r.m, "bob", s)
		r.m.Load(t.Context())
		start := time.Now()

		if _, err := r.m.check(t.Context(), ghID, checkBudget); err != nil {
			t.Fatalf("check() = %v, want a verdict", err)
		}
		if took := time.Since(start); took != checkBudget-checkBudget/checkSaveShare {
			t.Errorf("the check took %v, want %v: the rest is the save's", took, checkBudget-checkBudget/checkSaveShare)
		}
		got := viewFor(t, r.m, ghID)
		if got.Status != forgeRetrying || got.Error == nil || !strings.Contains(got.Error.Message, "no answer from github.com") {
			t.Errorf("row after a check the site never answered = %+v, want retrying naming the host", got)
		}
		if st := storedRow(t, r.m, ghID).record.Standing; st != standingUsable {
			t.Errorf("the row is saved as %q, want usable: an outage is no refusal", st)
		}
	})
}

func TestCheck_ACallerCancelWritesNoVerdict(t *testing.T) {
	t.Run("the caller leaves mid-request", func(t *testing.T) {
		core := &whoSite{block: make(chan struct{})}
		r := checkManager(t, core)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := r.m.check(ctx, ghID, checkBudget)
			done <- err
		}()
		testsupport.Eventually(t, "the identity read to start", func() bool { return core.calls() == 1 })
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("check() after its caller left = %v, want the caller's own error", err)
		}
		if got := viewFor(t, r.m, ghID); got.Status != forgeConnected || got.CheckedAt != 0 || len(r.changes.all()) != 0 {
			t.Errorf("row after a cancelled check = %+v with changes %+v, want it untouched", got, r.changes.all())
		}
	})
	t.Run("another change holds the account", func(t *testing.T) {
		core := &whoSite{}
		m := checkManager(t, core).m
		unlock, err := m.locks.Lock(t.Context(), ghID)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if _, err := m.check(t.Context(), ghID, 50*time.Millisecond); !errors.Is(err, errCheckBusy) {
			t.Errorf("check() behind a held lock = %v, want errCheckBusy", err)
		}
		if got := viewFor(t, m, ghID); got.Status != forgeConnected || got.CheckedAt != 0 || core.calls() != 0 {
			t.Errorf("row %+v after %d forge requests, want it untouched and nothing sent", got, core.calls())
		}
	})
}

// A verdict the disk does not take shows all the same, and the next pass saves it. A restart before that asks again.
func TestCheck_AVerdictThatIsNotSavedShowsAndIsSavedLater(t *testing.T) {
	core := &whoSite{}
	r := checkManager(t, core)
	core.setCursor("repo-7:12")
	empty := fillDisk(t, r.m)

	NewKeeper(r.m).pass(t.Context())
	if got := viewFor(t, r.m, ghID); got.Status != forgeConnected || got.Username != "alice" {
		t.Errorf("row = %+v, want alice connected", got)
	}
	if got := storedRow(t, r.m, ghID).record; got.RotationCursor != "" || got.Login != "bob" {
		t.Fatalf("Setup: the row was saved on a full disk: %+v", got)
	}
	empty()
	NewKeeper(r.m).pass(t.Context())
	if got := storedRow(t, r.m, ghID).record; got.RotationCursor != "repo-7:12" || got.Login != "alice" {
		t.Errorf("the row after the next pass = %+v, want the verdict in it", got)
	}
}

func TestCheck_ARefusalOnAFullDiskIsAskedAgainAfterARestart(t *testing.T) {
	core := &whoSite{}
	r := checkManager(t, core)
	core.answer(errUnauthorized)
	fillDisk(t, r.m)
	NewKeeper(r.m).pass(t.Context())
	if got := viewFor(t, r.m, ghID); got.Status != forgeReconnect {
		t.Errorf("row after the site refused the token = %+v, want reconnect although the disk is full", got)
	}
	if out := gitAnswer(t, r.m, "github.com"); strings.Contains(out, "password") {
		t.Errorf("git hears %q, want no token", out)
	}

	again := r.restart(t)
	NewKeeper(again.m).pass(t.Context())
	if got := viewFor(t, again.m, ghID); got.Status != forgeReconnect {
		t.Errorf("row after a restart and a pass = %+v, want reconnect", got)
	}
	if st := storedRow(t, again.m, ghID).record.Standing; st != standingReconnect {
		t.Errorf("the row is saved as %q, want reconnect", st)
	}
}

func TestCheck_ARefusalStopsTheKeeperUntilCheck(t *testing.T) {
	core := scripted(errForbidden)
	m := checkManager(t, core).m
	k := NewKeeper(m)

	k.pass(t.Context())
	if got := viewFor(t, m, ghID); got.Status != forgeRefused {
		t.Fatalf("row after a 403 = %+v, want refused", got)
	}
	k.pass(t.Context())
	if n := core.calls(); n != 1 {
		t.Errorf("the forge saw %d identity reads after a second pass, want 1: a refused row waits for a Check", n)
	}
	core.answer(nil)
	checkNow(t, m, ghID)
	if got := viewFor(t, m, ghID); got.Status != forgeConnected {
		t.Errorf("row after a Check with the forge fixed = %+v, want connected", got)
	}
}

func TestStatus_EachTransitionClearsThePrior(t *testing.T) {
	core := &whoSite{}
	m := checkManager(t, core).m
	steps := []struct {
		answer error
		status ForgeStatus
		kind   string
	}{
		{errTransient, forgeRetrying, "transient"},
		{errForbidden, forgeRefused, "forbidden"},
		{nil, forgeConnected, ""},
	}
	for _, s := range steps {
		core.answer(s.answer)
		checkNow(t, m, ghID)
		got := viewFor(t, m, ghID)
		switch {
		case got.Status != s.status:
			t.Errorf("row = %+v, want %s", got, s.status)
		case s.kind == "" && got.Error != nil:
			t.Errorf("connected row carries %+v, want no error left from before", got.Error)
		case s.kind != "" && (got.Error == nil || got.Error.Kind != s.kind):
			t.Errorf("%s row carries %+v, want only its own %s error", s.status, got.Error, s.kind)
		}
	}
}

// Installs swap whole values under the lock, so readers running beside a keeper flipping a row never see one half
// built (the race detector is the assertion).
func TestCheck_AnInstallRacesNoReader_Concurrent(t *testing.T) {
	core := &whoSite{}
	m := checkManager(t, core).m
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for ctx.Err() == nil {
				_ = m.List()
				if h, err := m.reader(ghID); err == nil && h.id != ghID {
					t.Errorf("reader() answered %q, want %s", h.id, ghID)
				}
				_ = m.readers()
			}
		})
	}
	for i := range 50 {
		if i%2 == 0 {
			core.answer(errTransient)
		} else {
			core.answer(nil)
		}
		checkNow(t, m, ghID)
	}
	cancel()
	wg.Wait()
}

func TestCheck_AStatusChangeEvictsCapabilities(t *testing.T) {
	core := &whoSite{}
	m := checkManager(t, core).m
	mux := repoRoutes(m)
	if rec := getRoute(t, mux, githubCapsPath); rec.Code != http.StatusOK {
		t.Fatalf("Setup: GET capabilities = %d %s", rec.Code, rec.Body)
	}
	core.answer(errForbidden, nil)
	checkNow(t, m, ghID)
	checkNow(t, m, ghID)
	if got := viewFor(t, m, ghID); got.Status != forgeConnected {
		t.Fatalf("Setup: row after refused then fixed = %+v, want connected", got)
	}

	if rec := getRoute(t, mux, githubCapsPath); rec.Code != http.StatusOK {
		t.Fatalf("GET capabilities = %d %s", rec.Code, rec.Body)
	}
	if core.capsRead != 2 {
		t.Errorf("the client was asked for capabilities %d times, want 2: the revival must read them again", core.capsRead)
	}
}

func TestCheck_ARenewedRateLimitNotifies(t *testing.T) {
	isolateGit(t)
	synctest.Test(t, func(t *testing.T) {
		r := managerWith(t, always(scripted(&forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindRateLimited, Status: 429, RetryAfter: time.Minute})), githubRecord())
		k := NewKeeper(r.m)
		k.pass(t.Context())
		first := viewFor(t, r.m, ghID)
		time.Sleep(time.Second)
		k.pass(t.Context())
		second := viewFor(t, r.m, ghID)

		if first.Error == nil || first.Error.RetryAt != first.CheckedAt+60_000 {
			t.Fatalf("first limited row = %+v, want retry_at its check's end plus 60 s", first)
		}
		if second.Error == nil || second.Error.RetryAt != first.Error.RetryAt+1000 ||
			second.Error.Message != first.Error.Message || second.Error.Kind != first.Error.Kind {
			t.Errorf("second limited row = %+v after %+v, want the same reason with the wait counted from its own end", second, first)
		}
		if got := r.changes.all(); len(got) != 2 {
			t.Errorf("two limited passes notified %+v, want two: the renewed wait is news", got)
		}
	})

	t.Run("two healthy passes", func(t *testing.T) {
		r := checkManager(t, &whoSite{})
		k := NewKeeper(r.m)
		k.pass(t.Context())
		k.pass(t.Context())
		if got := r.changes.all(); len(got) != 1 {
			t.Errorf("two healthy passes notified %+v, want only the first's new login: a moved checked_at is not news", got)
		}
	})
}

// keeperDone is the attributes of each keeper done line a capture recorded.
func keeperDone(logs *capture.Recorder) []map[string]any {
	var out []map[string]any
	for _, r := range logs.Records() {
		if r.Message != "forges: keeper pass done" {
			continue
		}
		attrs := map[string]any{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.Any()
			return true
		})
		out = append(out, attrs)
	}
	return out
}

func TestCheck_AReconnectRowIsNeverSent(t *testing.T) {
	isolateGit(t)
	core := &whoSite{}
	r := newRig(t, t.TempDir(), always(core))
	refused, restored := githubRecord(), gitlabRecord()
	refused.Standing = standingReconnect
	seed(t, r.m, "bob", refused, restored)
	dropCredential(t, r.m, restored.ID)
	mux := repoRoutes(r.m)
	saves := r.disk.saves.Load()

	for _, id := range []string{refused.ID, restored.ID} {
		before := viewFor(t, r.m, id)
		if before.Status != forgeReconnect {
			t.Fatalf("Setup: %s = %+v, want reconnect", id, before)
		}
		rec := sendRoute(t, mux, http.MethodPost, rowPath(id, "/probe"), "")
		if body := decodeBody(t, rec); rec.Code != http.StatusConflict || body["code"] != codeReconnectRequired ||
			body["error"] != errReconnectRequired.Error() {
			t.Errorf("Check of %s = %d %v, want 409 reconnect_required with its sentence", id, rec.Code, body)
		}
		if after := viewFor(t, r.m, id); !reflect.DeepEqual(after, before) {
			t.Errorf("row %s after the Check = %+v, want it untouched %+v", id, after, before)
		}
	}
	logs := capture.Default(t)
	NewKeeper(r.m).pass(t.Context())

	if core.calls() != 0 || len(r.changes.all()) != 0 || r.disk.saves.Load() != saves {
		t.Errorf("the forge saw %d requests, %d changes were notified and %d rows saved, want none",
			core.calls(), len(r.changes.all()), r.disk.saves.Load()-saves)
	}
	if done := keeperDone(logs); len(done) != 1 || done[0]["checked"] != int64(0) {
		t.Errorf("the pass's done line = %v, want checked 0", done)
	}
}

func TestKeeper_LogsAStartAndADoneLinePerPass(t *testing.T) {
	m := checkManager(t, &whoSite{}).m
	logs := capture.Default(t)
	k := NewKeeper(m)

	k.pass(t.Context())
	k.pass(t.Context())

	starts := 0
	for _, r := range logs.Records() {
		if r.Message == "forges: keeper pass started" && r.Level == slog.LevelInfo {
			starts++
		}
	}
	done := keeperDone(logs)
	if starts != 2 || len(done) != 2 {
		t.Fatalf("two passes logged %d start and %d done lines, want two of each", starts, len(done))
	}
	for _, key := range []string{"connections", "checked", "changed", "duration", "hits", "misses", "saved", "bytes"} {
		if _, ok := done[1][key]; !ok {
			t.Errorf("the done line %v carries no %q", done[1], key)
		}
	}
	if done[1]["connections"] != int64(1) || done[1]["checked"] != int64(1) {
		t.Errorf("the done line = %v, want one connection checked", done[1])
	}

	t.Run("a pass cancelled mid-check", func(t *testing.T) {
		isolateGit(t)
		core := &whoSite{block: make(chan struct{})}
		m := managerWith(t, always(core), githubRecord(), gitlabRecord()).m
		logs := capture.Default(t)
		ctx, cancel := context.WithCancel(t.Context())
		finished := make(chan struct{})
		go func() {
			NewKeeper(m).pass(ctx)
			close(finished)
		}()
		testsupport.Eventually(t, "the first check's identity read", func() bool { return core.calls() == 1 })
		cancel()
		<-finished

		done := keeperDone(logs)
		if len(done) != 1 || done[0]["connections"] != int64(2) || done[0]["checked"] != int64(0) || core.calls() != 1 {
			t.Errorf("the done lines = %v after %d identity reads, want one with two connections, none checked, the second never sent",
				done, core.calls())
		}
		for _, r := range logs.Records() {
			if r.Level >= slog.LevelWarn {
				t.Errorf("a cancelled pass logged %s %q, want no warning: nothing failed", r.Level, r.Message)
			}
		}
	})
}
