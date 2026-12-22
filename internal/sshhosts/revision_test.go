package sshhosts

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// publishSeamFS runs after once, right after marotte.conf is renamed into place: another writer acting between
// marotte's publication and its re-read.
type publishSeamFS struct {
	osFS
	after func()
}

func (p *publishSeamFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	if err := p.osFS.Renameat2(olddirfd, oldname, newdirfd, newname, flags); err != nil {
		return err
	}
	if newname == path.Base(managedName) && p.after != nil {
		after := p.after
		p.after = nil
		after()
	}
	return nil
}

// replaceFile swaps path's content in one rename, as an editor saving it would.
func replaceFile(t *testing.T, path, data string) {
	t.Helper()
	writeFile(t, path+".edit", data, 0o600)
	if err := os.Rename(path+".edit", path); err != nil {
		t.Fatal(err)
	}
}

// saveHosts saves a managed host per alias with web1's other fields.
func saveHosts(t *testing.T, s *Service, aliases ...string) {
	t.Helper()
	for _, a := range aliases {
		in := web1()
		in.Alias = a
		if _, err := s.SaveHost(t.Context(), in); err != nil {
			t.Fatalf("SaveHost %s: %v", a, err)
		}
	}
}

// TestRevisionIsTheStoredBlock pins SSHHost.revision: 16 hex digits of the block's stored bytes, changed by a
// hand edit of that block and kept when another block changes.
func TestRevisionIsTheStoredBlock(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	saveHosts(t, s, "web1", "web2")
	r1, r2 := revisionOf(t, s, "web1"), revisionOf(t, s, "web2")
	if validRevision(r1) != nil || validRevision(r2) != nil || r1 == r2 {
		t.Fatalf("revisions %q %q, want two distinct 16-digit hex values", r1, r2)
	}
	managed := filepath.Join(dir, managedName)
	replaceFile(t, managed, strings.Replace(readFile(t, managed), "Host web2\n", "Host web2\n  # edited\n", 1))
	if got := revisionOf(t, s, "web2"); got == r2 {
		t.Error("web2's revision kept after its block was edited")
	}
	if got := revisionOf(t, s, "web1"); got != r1 {
		t.Errorf("web1's revision %q changed to %q by an edit of web2", r1, got)
	}
}

// TestReplaceNeedsRevision pins a replacing Save: without a revision it is refused field by field, and with a
// stale one it answers host_moved naming the stored revision, marotte.conf byte-identical.
func TestReplaceNeedsRevision(t *testing.T) {
	t.Parallel()
	mux, s, dir, _ := newHTTPFixture(t)
	plantKeyFiles(t, dir, "web1_ed25519")
	saveHosts(t, s, "web1")
	r1 := revisionOf(t, s, "web1")
	tabB := web1()
	tabB.Replace, tabB.Revision, tabB.User = true, r1, "ops"
	if _, err := s.SaveHost(t.Context(), tabB); err != nil {
		t.Fatalf("tab B's save: %v", err)
	}
	r2 := revisionOf(t, s, "web1")
	before := readFile(t, filepath.Join(dir, managedName))

	tabA := web1()
	tabA.Replace, tabA.Revision, tabA.User = true, r1, "admin"
	rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts", jsonBody(t, tabA))
	got := decodeAs[Refusal](t, rec)
	if rec.Code != http.StatusConflict || got.Code != ReasonHostMoved || got.Revision != r2 {
		t.Errorf("stale replace = %d %+v, want 409 host_moved with revision %s", rec.Code, got, r2)
	}
	tabA.Revision = ""
	rec = serve(t, mux, http.MethodPost, "/api/ssh/hosts", jsonBody(t, tabA))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"revision"`) {
		t.Errorf("replace without a revision = %d %s, want 400 on revision", rec.Code, rec.Body.String())
	}
	if readFile(t, filepath.Join(dir, managedName)) != before {
		t.Error("marotte.conf changed by a refused replace")
	}
}

// TestRemovePostcondition pins Remove's own steps: revision, the postcondition on the re-read marotte.conf, the
// empty 204, and no mapping check on the removed alias.
func TestRemovePostcondition(t *testing.T) {
	t.Parallel()
	t.Run("a wildcard still resolving the alias", func(t *testing.T) {
		t.Parallel()
		mux, s, dir, fake := newHTTPFixture(t)
		plantKeyFiles(t, dir, "web1_ed25519")
		cfg := filepath.Join(dir, configName)
		writeFile(t, cfg, includeLine+"\n\nHost *\n  HostName fallback\n", 0o600)
		saveHosts(t, s, "web0", "web1", "web2")
		managed := filepath.Join(dir, managedName)
		before := scanManagedBlocks([]byte(readFile(t, managed)))
		calls := len(fake.calls)
		rec := serve(t, mux, http.MethodDelete, "/api/ssh/hosts/web1?revision="+revisionOf(t, s, "web1"), "")
		if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
			t.Fatalf("remove = %d %q, want 204 with an empty body", rec.Code, rec.Body.String())
		}
		after := scanManagedBlocks([]byte(readFile(t, managed)))
		if len(after) != 2 || string(after[0].raw) != string(before[0].raw) || string(after[1].raw) != string(before[2].raw) {
			t.Errorf("marotte.conf after the remove:\n%s\nwant web0 and web2 byte for byte", readFile(t, managed))
		}
		if len(fake.calls) != calls {
			t.Errorf("remove ran %d processes, want none", len(fake.calls)-calls)
		}
	})
	t.Run("second tab", func(t *testing.T) {
		t.Parallel()
		mux, s, dir, _ := newHTTPFixture(t)
		plantKeyFiles(t, dir, "web1_ed25519")
		saveHosts(t, s, "web1")
		r1 := revisionOf(t, s, "web1")
		in := web1()
		in.Replace, in.Revision, in.User = true, r1, "ops"
		if _, err := s.SaveHost(t.Context(), in); err != nil {
			t.Fatalf("tab B's save: %v", err)
		}
		rec := serve(t, mux, http.MethodDelete, "/api/ssh/hosts/web1?revision="+r1, "")
		got := decodeAs[Refusal](t, rec)
		if rec.Code != http.StatusConflict || got.Code != ReasonHostMoved || got.Revision != revisionOf(t, s, "web1") {
			t.Errorf("tab A's remove = %d %+v, want 409 host_moved with tab B's revision", rec.Code, got)
		}
		if revisionOf(t, s, "web1") == "" {
			t.Error("web1 removed by a stale revision")
		}
	})
	t.Run("revision required", func(t *testing.T) {
		t.Parallel()
		mux, s, dir, _ := newHTTPFixture(t)
		plantKeyFiles(t, dir, "web1_ed25519")
		saveHosts(t, s, "web1")
		// Uppercase hex of a revision's length is refused, never read in another case: a fixed value, since an upper
		// cased real revision is itself when its 16 digits hold no letter, and the stored one raised when it has one.
		upper := "0123456789ABCDEF"
		if len(upper) != revisionLen {
			t.Fatalf("Setup: %q is not a revision's length", upper)
		}
		cases := []string{"", "?revision=", "?revision=XYZ", "?revision=" + upper}
		if stored := revisionOf(t, s, "web1"); strings.ToUpper(stored) != stored {
			cases = append(cases, "?revision="+strings.ToUpper(stored))
		}
		for _, q := range cases {
			rec := serve(t, mux, http.MethodDelete, "/api/ssh/hosts/web1"+q, "")
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"revision"`) {
				t.Errorf("DELETE %q = %d %s, want 400 on revision", q, rec.Code, rec.Body.String())
			}
		}
		if revisionOf(t, s, "web1") == "" {
			t.Error("web1 removed without a revision")
		}
	})
	t.Run("marotte.conf rewritten after publication", func(t *testing.T) {
		t.Parallel()
		seam := &publishSeamFS{}
		notified := 0
		s, dir := newTestService(t, Config{fs: seam, OnChange: func(context.Context) { notified++ }})
		plantKeyFiles(t, dir, "web1_ed25519")
		saveHosts(t, s, "web1", "web2")
		managed := filepath.Join(dir, managedName)
		other := readFile(t, managed) + "\nHost other\n  HostName 10.9.9.9\n"
		seam.after = func() { replaceFile(t, managed, other) }
		notified = 0
		err := s.removeHost(t.Context(), "web1", revisionOf(t, s, "web1"))
		var unv *removeUnverifiedError
		if !errors.As(err, &unv) || unv.File != managedName {
			t.Fatalf("remove = %v, want remove_unverified on %s", err, managedName)
		}
		if notified != 1 {
			t.Errorf("OnChange ran %d times, want once: the removal was published", notified)
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/ssh/hosts/web1", http.NoBody)
		NewHTTPHandler(s).writeError(w, r, err)
		if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `"code":"remove_unverified"`) ||
			!strings.Contains(w.Body.String(), `"file":"config.d/marotte.conf"`) {
			t.Errorf("answer %d %s", w.Code, w.Body.String())
		}
	})
}
