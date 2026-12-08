package composition

import (
	"archive/zip"
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/preview"
)

// A KIRO_HOME inside a browse root, a real directory or a link to one, keeps kiro-cli's gateway key out of every file
// route, whether the key existed when the deny list was built or was set later, whether the link pointed there then
// or was retargeted later, and whatever link in the mount reaches it.
func TestKiroHomeKeysNotExposed(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		symlinked, keyAtStart, retarget bool
	}{
		{"real directory, key at start", false, true, false},
		{"real directory, key set after start", false, false, false},
		{"symlinked home, key at start", true, true, false},
		{"symlinked home, key set after start", true, false, false},
		{"symlinked home retargeted after start", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			target := filepath.Join(work, "kiro-state")
			keyDir := filepath.Join(target, "keys")
			key := filepath.Join(keyDir, "gateway.json")
			if err := os.MkdirAll(filepath.Join(target, "settings"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "settings", "ordinary.json"), []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			kiroHome := target
			if tc.symlinked {
				kiroHome = filepath.Join(t.TempDir(), "kiro-home")
				first := target
				if tc.retarget {
					first = t.TempDir()
				}
				if err := os.Symlink(first, kiroHome); err != nil {
					t.Fatal(err)
				}
			}
			if tc.keyAtStart {
				writeSentinel(t, key)
			}
			sensitive := browseSensitive(t.TempDir(), kiroHome, nil, nil)
			fb, err := filebrowse.New(sensitive, labelledRoots(work))
			if err != nil {
				t.Fatal(err)
			}
			signer, err := preview.NewSigner()
			if err != nil {
				t.Fatal(err)
			}
			rig := &exposureRig{
				files: http.NewServeMux(), work: work,
				preview: preview.New(work, sensitive, signer, slog.New(slog.DiscardHandler)),
			}
			fb.RegisterRoutes(rig.files)
			if !tc.keyAtStart {
				writeSentinel(t, key)
			}
			if tc.retarget {
				if err := os.Remove(kiroHome); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, kiroHome); err != nil {
					t.Fatal(err)
				}
			}
			keyLink, dirLink := filepath.Join(work, "key-link"), filepath.Join(work, "keys-link")
			if err := os.Symlink(key, keyLink); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(keyDir, dirLink); err != nil {
				t.Fatal(err)
			}
			rig.assertKeyHidden(t, key, keyLink, filepath.Join(dirLink, "gateway.json"))
			for _, dir := range []string{keyDir, dirLink} {
				if rec := rig.do(t, http.MethodGet, "/api/files?path="+url.QueryEscape(rig.rel(dir)), ""); rec.Code == http.StatusOK {
					t.Errorf("listing %s = %d %s, want a refusal", dir, rec.Code, rec.Body)
				}
			}
			t.Run("zip", func(t *testing.T) {
				names := rig.zipNames(t, work)
				if strings.Contains(names, "gateway.json") {
					t.Errorf("the archive of the browse root holds the gateway key: %s", names)
				}
				if !strings.Contains(names, "ordinary.json") {
					t.Errorf("the archive lost the Kiro home's ordinary file: %s", names)
				}
				rec := rig.do(t, http.MethodPost, "/api/files/download", `{"paths":["`+rig.rel(dirLink)+`"]}`)
				if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), "gateway.json") {
					t.Error("the archive of the link to keys/ holds the gateway key")
				}
			})
			t.Run("search", func(t *testing.T) {
				for mode, q := range map[string]string{"names": "gateway", "contents": sshSentinel} {
					v := url.Values{"path": {rig.rel(work)}, "q": {q}, "mode": {mode}}
					rec := rig.do(t, http.MethodGet, "/api/files/search?"+v.Encode(), "")
					if strings.Contains(rec.Body.String(), "gateway.json") {
						t.Errorf("%s search found the gateway key: %s", mode, rec.Body)
					}
				}
			})
			t.Run("preview", func(t *testing.T) {
				page := filepath.Join(keyDir, "page.html")
				writeSentinel(t, page)
				if _, err := rig.preview.Grant(page, time.Now().Add(time.Hour)); err == nil {
					t.Errorf("preview grant of %s succeeded, want a refusal", page)
				}
			})
		})
	}
}

// assertKeyHidden checks that reading and downloading each path refuses or omits the key.
func (r *exposureRig) assertKeyHidden(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		for _, route := range []string{"/api/file", filebrowse.DownloadPath} {
			rec := r.do(t, http.MethodGet, route+"?path="+url.QueryEscape(r.rel(p)), "")
			if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), sshSentinel) {
				t.Errorf("%s of %s = %d, want a refusal", route, p, rec.Code)
			}
		}
	}
}

// zipNames is the newline-joined entry names of the archive of dir.
func (r *exposureRig) zipNames(t *testing.T, dir string) string {
	t.Helper()
	rec := r.do(t, http.MethodPost, "/api/files/download", `{"paths":["`+r.rel(dir)+`"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("zip of %s = %d %s", dir, rec.Code, rec.Body)
	}
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("archive of %s: %v", dir, err)
	}
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return strings.Join(names, "\n")
}
