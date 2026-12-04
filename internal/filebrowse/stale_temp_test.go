package filebrowse

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// staleTemp is the name filesafe gives the temp it writes forge-connections.json through; a crash between the write
// and the rename leaves it beside the file, holding the same key and tokens.
const staleTemp = ".atomicfile-4242.tmp"

func TestSensitive_BlocksAStaleWriteTempBesideADeniedFile(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"forge-connections.json", staleTemp} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(`{"key":"tlskey-marker"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sens := NewSensitive(root)
	if p := filepath.Join(root, staleTemp); !sens.Blocks(p) {
		t.Errorf("Blocks(%q) = false, want the stale temp beside forge-connections.json refused", p)
	}
	if p := filepath.Join(root, "sub", staleTemp); sens.Blocks(p) {
		t.Errorf("Blocks(%q) = true, want a temp in a folder holding no denied file left alone", p)
	}
	h, err := New(sens, testRoots(root))
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.TrimPrefix(root, "/")
	if rec := getReq(t, h, "/api/file?path="+prefix+"/"+staleTemp); rec.Code != http.StatusForbidden {
		t.Errorf("GET the stale temp: status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if rec := getReq(t, h, "/api/files?path="+prefix); strings.Contains(rec.Body.String(), staleTemp) {
		t.Errorf("the listing shows the stale temp: %s", rec.Body.String())
	}
	if rec := searchReq(t, h, map[string]string{"path": prefix, "q": "atomicfile"}); strings.Contains(rec.Body.String(), staleTemp) {
		t.Errorf("search finds the stale temp: %s", rec.Body.String())
	}
	if rec := searchReq(t, h, map[string]string{"mode": "contents", "path": prefix, "q": "tlskey-marker"}); strings.Contains(rec.Body.String(), "tlskey-marker") {
		t.Errorf("a content search reads the stale temp: %s", rec.Body.String())
	}
}
