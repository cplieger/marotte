package forges

// A refresh the forge answers terminally makes the connection reconnect, and
// it shows reconnect only once a file a restart and git's helper read says so:
// forgeapi's mark on the credential may be held in this process alone when the
// store refused it, so the records file carries the standing too.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
)

// refusingTokenServer is a TLS stand-in for github.com whose token endpoint
// answers invalid_grant, first running beforeAnswer, and whose identity read
// answers alice. It counts the token requests.
type refusingTokenServer struct {
	*tokenServer
	beforeAnswer atomic.Pointer[func()]
}

func newRefusingTokenServer(t *testing.T) *refusingTokenServer {
	t.Helper()
	ts := &refusingTokenServer{tokenServer: &tokenServer{}}
	ts.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login/oauth/access_token":
			ts.refreshes.Add(1)
			if f := ts.beforeAnswer.Load(); f != nil {
				(*f)()
			}
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"the refresh token is revoked"}`)
		case "/api/v3/user":
			ts.users.Add(1)
			_, _ = io.WriteString(w, `{"login":"alice"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.srv.Close)
	return ts
}

// failTheMark makes the credential store refuse its next write while the token
// endpoint answers (refuseStoreAccess). The returned func puts the store back.
func (ts *refusingTokenServer) failTheMark(t *testing.T, configDir string) (restore func()) {
	t.Helper()
	refuse, putBack := refuseStoreAccess(t, configDir)
	ts.beforeAnswer.Store(&refuse)
	restore = func() {
		ts.beforeAnswer.Store(nil)
		putBack()
	}
	t.Cleanup(restore)
	return restore
}

// storedUsability is the mark the credential file holds for spec's active slot.
func storedUsability(t *testing.T, configDir string, spec *connectionSpec) creds.Usability {
	t.Helper()
	rec, ok, err := openTestStore(t, configDir).Load(slotKey(spec.ID, spec.Slot))
	if err != nil || !ok {
		t.Fatalf("read the credential: %v (present %v)", err, ok)
	}
	return rec.Usability
}

func TestCheck_ATerminalRefreshIsDurableBeforeItShows(t *testing.T) {
	t.Run("the mark and the records write both fail", func(t *testing.T) {
		ts := newRefusingTokenServer(t)
		spec := ts.record()
		cred := rotatingCredential(ts.srv.URL, time.Minute)
		m, _, _ := keeperManager(t, &spec, &cred)
		putBack := ts.failTheMark(t, m.configDir)
		restore := failingWrites(t, m)

		NewKeeper(m).pass(t.Context())
		putBack()
		got := viewFor(t, m, spec.ID)
		if got.Status != forgeRetrying || got.Error == nil || !strings.Contains(got.Error.Message, "disk refused the write") {
			t.Fatalf("row after a terminal refresh neither file took = %+v, want retrying naming the write failure", got)
		}
		if u := storedUsability(t, m.configDir, &spec); u != creds.UsabilityUnmarked {
			t.Fatalf("Setup: the credential file holds mark %v, want the mark owed and unwritten", u)
		}

		restore()
		NewKeeper(m).pass(t.Context())
		if n := ts.refreshes.Load(); n != 1 {
			t.Errorf("the forge saw %d token requests, want 1: the next pass settles the owed verdict without asking again", n)
		}
		if got := viewFor(t, m, spec.ID); got.Status != forgeReconnect {
			t.Errorf("row after the next pass = %+v, want reconnect", got)
		}
		if recs := readRecords(t, m.configDir); len(recs) != 1 || recs[0].Standing != standingReconnect {
			t.Errorf("records = %+v, want standing reconnect", recs)
		}
		if u := storedUsability(t, m.configDir, &spec); u != creds.UsabilityReconnectRequired {
			t.Errorf("the credential file holds mark %v, want the owed mark written", u)
		}
		if out := helperAnswer(t, m.configDir, strings.TrimPrefix(ts.srv.URL, "https://")); out != "" {
			t.Errorf("the git helper answered %q, want nothing", out)
		}
		if row := viewFor(t, restarted(t, m), spec.ID); row.Status != forgeReconnect {
			t.Errorf("a restart loads %+v, want reconnect", row)
		}
	})

	t.Run("only the mark fails", func(t *testing.T) {
		ts := newRefusingTokenServer(t)
		spec := ts.record()
		cred := rotatingCredential(ts.srv.URL, time.Minute)
		m, _, _ := keeperManager(t, &spec, &cred)
		restore := ts.failTheMark(t, m.configDir)

		NewKeeper(m).pass(t.Context())
		restore()
		if got := viewFor(t, m, spec.ID); got.Status != forgeReconnect {
			t.Fatalf("row after a terminal refresh = %+v, want reconnect", got)
		}
		if out := helperAnswer(t, m.configDir, strings.TrimPrefix(ts.srv.URL, "https://")); out != "" {
			t.Errorf("the git helper answered %q, want nothing although the credential file holds no mark", out)
		}
		again := restarted(t, m)
		if row := viewFor(t, again, spec.ID); row.Status != forgeReconnect {
			t.Errorf("a restart loads %+v, want reconnect from the records file", row)
		}
	})

	t.Run("a Check of a refused row", func(t *testing.T) {
		ts := newRefusingTokenServer(t)
		spec := ts.record()
		cred := rotatingCredential(ts.srv.URL, time.Minute)
		m, _, _ := keeperManager(t, &spec, &cred)
		writeRecords(t, m.configDir, connectionRecord{connectionSpec: spec, Standing: standingRefused})
		m.Load(t.Context())
		restore := failingWrites(t, m)

		if _, err := m.check(t.Context(), spec.ID, checkBudget); err != nil {
			t.Fatalf("Check() = %v", err)
		}
		if got := viewFor(t, m, spec.ID); got.Status != forgeRefused {
			t.Errorf("row after a Check whose verdict the file refused = %+v, want still refused, as the file says", got)
		}
		if out := helperAnswer(t, m.configDir, strings.TrimPrefix(ts.srv.URL, "https://")); out != "" {
			t.Errorf("the git helper answered %q, want nothing", out)
		}
		restore()
		if _, err := m.check(t.Context(), spec.ID, checkBudget); err != nil {
			t.Fatalf("Check() = %v", err)
		}
		if got := viewFor(t, m, spec.ID); got.Status != forgeReconnect || ts.refreshes.Load() != 1 {
			t.Errorf("row after a Check with the file writable = %+v after %d token requests, want reconnect after 1",
				got, ts.refreshes.Load())
		}
		if row := viewFor(t, restarted(t, m), spec.ID); row.Status != forgeReconnect {
			t.Errorf("a restart loads %+v, want reconnect", row)
		}
	})
}
