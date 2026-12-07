package composition

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
)

// A KIRO_HOME moved inside a browse root keeps kiro-cli's gateway key out of every file route.
func TestRelocatedKiroHomeKeysNotExposed(t *testing.T) {
	work := t.TempDir()
	kiroHome := filepath.Join(work, "kiro-state")
	key := filepath.Join(kiroHome, "keys", "gateway.json")
	writeSentinel(t, key)
	writeSentinel(t, filepath.Join(kiroHome, "settings", "ordinary.json"))
	fb, err := filebrowse.New(browseSensitive(t.TempDir(), kiroHome, nil, nil), labelledRoots(work))
	if err != nil {
		t.Fatal(err)
	}
	rig := &exposureRig{files: http.NewServeMux(), work: work}
	fb.RegisterRoutes(rig.files)

	t.Run("read", func(t *testing.T) {
		rec := rig.do(t, http.MethodGet, "/api/file?path="+url.QueryEscape(rig.rel(key)), "")
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), sshSentinel) {
			t.Errorf("read %s = %d, want a refusal", key, rec.Code)
		}
	})
	t.Run("download", func(t *testing.T) {
		rec := rig.do(t, http.MethodGet, filebrowse.DownloadPath+"?path="+url.QueryEscape(rig.rel(key)), "")
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), sshSentinel) {
			t.Errorf("download %s = %d, want a refusal", key, rec.Code)
		}
	})
	t.Run("zip", func(t *testing.T) {
		rec := rig.do(t, http.MethodPost, "/api/files/download", `{"paths":["`+rig.rel(work)+`"]}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("zip of the browse root = %d %s", rec.Code, rec.Body)
		}
		body := rec.Body.String()
		if strings.Contains(body, "gateway.json") {
			t.Error("the archive of the browse root holds the gateway key")
		}
		if !strings.Contains(body, "ordinary.json") {
			t.Error("the archive lost the Kiro home's ordinary file")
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
}
