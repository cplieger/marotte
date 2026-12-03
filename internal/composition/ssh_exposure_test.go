package composition

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/preview"
	"github.com/cplieger/marotte/internal/sshhosts"
)

const sshSentinel = "SENTINEL-NOT-A-KEY"

// exposureRig is a workspace browse root holding HOME, with the deny list composition builds for it.
type exposureRig struct {
	files   *http.ServeMux
	preview *preview.Handler
	work    string
	home    string
}

func writeSentinel(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(sshSentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newExposureRig opens the SSH directory through the gate, builds the deny list, then runs move (when set) before
// the browser and the preview open, as a sync tool moving ~/.ssh after start would.
func newExposureRig(t *testing.T, move func(rig *exposureRig)) *exposureRig {
	t.Helper()
	work := t.TempDir()
	rig := &exposureRig{work: work, home: filepath.Join(work, "home")}
	writeSentinel(t, filepath.Join(rig.home, ".ssh", "sentinel_key"))
	writeSentinel(t, filepath.Join(rig.home, ".aws", "credentials"))
	writeSentinel(t, filepath.Join(work, "a", "page.html"))
	dir, err := sshhosts.OpenDir(t.Context(), &dumpRunner{out: knownHostsDump(filepath.Join(rig.home, ".ssh"))},
		rig.home, 1000, sshhosts.DirSeams{})
	if err != nil {
		t.Fatalf("OpenDir: %v", err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	dirs, files := sshProtected(rig.home, dir, labelledRoots(work))
	sensitive := filebrowse.NewSensitive(t.TempDir()).WithProtectedDirs(dirs...).WithProtectedFiles(files...)
	if move != nil {
		move(rig)
	}
	fb, err := filebrowse.New(sensitive, labelledRoots(work))
	if err != nil {
		t.Fatal(err)
	}
	rig.files = http.NewServeMux()
	fb.RegisterRoutes(rig.files)
	signer, err := preview.NewSigner()
	if err != nil {
		t.Fatal(err)
	}
	rig.preview = preview.New(work, sensitive, signer, slog.New(slog.DiscardHandler))
	return rig
}

func (r *exposureRig) do(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.files.ServeHTTP(rec, req)
	return rec
}

func (r *exposureRig) rel(abs string) string { return strings.TrimPrefix(abs, "/") }

// assertHidden checks every file-browser route and the preview against the key at key, whose directory is keyDir.
func (r *exposureRig) assertHidden(t *testing.T, keyDir, key string) {
	t.Helper()
	t.Run("browse", func(t *testing.T) {
		rec := r.do(t, http.MethodGet, "/api/files?path="+url.QueryEscape(r.rel(keyDir)), "")
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "sentinel_key") {
			t.Errorf("listing %s = %d %s, want a refusal", keyDir, rec.Code, rec.Body)
		}
	})
	t.Run("read", func(t *testing.T) {
		rec := r.do(t, http.MethodGet, "/api/file?path="+url.QueryEscape(r.rel(key)), "")
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), sshSentinel) {
			t.Errorf("read %s = %d, want a refusal", key, rec.Code)
		}
	})
	t.Run("download", func(t *testing.T) {
		rec := r.do(t, http.MethodGet, filebrowse.DownloadPath+"?path="+url.QueryEscape(r.rel(key)), "")
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), sshSentinel) {
			t.Errorf("download %s = %d, want a refusal", key, rec.Code)
		}
	})
	t.Run("zip", func(t *testing.T) {
		rec := r.do(t, http.MethodPost, "/api/files/download", `{"paths":["`+r.rel(r.work)+`"]}`)
		if strings.Contains(rec.Body.String(), "sentinel_key") || strings.Contains(rec.Body.String(), "credentials") {
			t.Error("the archive of the browse root holds a protected file")
		}
	})
	t.Run("search", func(t *testing.T) {
		for mode, q := range map[string]string{"names": "sentinel", "contents": sshSentinel} {
			v := url.Values{"path": {r.rel(r.work)}, "q": {q}, "mode": {mode}}
			rec := r.do(t, http.MethodGet, "/api/files/search?"+v.Encode(), "")
			if strings.Contains(rec.Body.String(), "sentinel_key") || strings.Contains(rec.Body.String(), ".aws") {
				t.Errorf("%s search found a protected file: %s", mode, rec.Body)
			}
		}
	})
	t.Run("preview", func(t *testing.T) {
		page := filepath.Join(keyDir, "page.html")
		writeSentinel(t, page)
		if _, err := r.preview.Grant(page, time.Now().Add(time.Hour)); err == nil {
			t.Errorf("preview grant of %s succeeded, want a refusal", page)
		}
		if err := os.Remove(page); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	})
}

func TestSSHDirNotExposed(t *testing.T) {
	rig := newExposureRig(t, nil)
	rig.assertHidden(t, filepath.Join(rig.home, ".ssh"), filepath.Join(rig.home, ".ssh", "sentinel_key"))
	t.Run("aws", func(t *testing.T) {
		rec := rig.do(t, http.MethodGet, "/api/file?path="+url.QueryEscape(rig.rel(filepath.Join(rig.home, ".aws", "credentials"))), "")
		if rec.Code == http.StatusOK {
			t.Errorf("read of .aws/credentials = %d, want a refusal", rec.Code)
		}
	})
	t.Run("ordinary page previews", func(t *testing.T) {
		if _, err := rig.preview.Grant(filepath.Join(rig.work, "a", "page.html"), time.Now().Add(time.Hour)); err != nil {
			t.Errorf("preview grant of an ordinary page: %v", err)
		}
	})
}

// The real .ssh renamed under the browse root with an empty .ssh at its name escapes every path spelling.
func TestMovedSSHDirUnderBrowseRoot(t *testing.T) {
	rig := newExposureRig(t, func(rig *exposureRig) {
		ssh := filepath.Join(rig.home, ".ssh")
		if err := os.Rename(ssh, filepath.Join(rig.work, "x")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(ssh, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	moved := filepath.Join(rig.work, "x")
	rig.assertHidden(t, moved, filepath.Join(moved, "sentinel_key"))
	t.Run("preview of a nested file", func(t *testing.T) {
		if err := os.Rename(moved, filepath.Join(rig.work, "a", "x")); err != nil {
			t.Fatal(err)
		}
		g, err := rig.preview.Grant(filepath.Join(rig.work, "a", "page.html"), time.Now().Add(time.Hour))
		if err != nil {
			t.Fatalf("grant of the ordinary page: %v", err)
		}
		mux := http.NewServeMux()
		rig.preview.RegisterRoutes(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, g.Base+"x/sentinel_key", nil))
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), sshSentinel) {
			t.Errorf("preview of the moved key = %d %q, want a refusal", rec.Code, rec.Body)
		}
	})
}
