package git

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func showReq(t *testing.T, h *Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleShow(rec, httptest.NewRequest(http.MethodGet, "/api/git/show?path="+path, nil))
	return rec
}

// A revision over the cap, a binary one and a malformed one are each
// refused with their code and no content, before any of it becomes a lossy JSON string.
func TestHandleShow_RefusesWhatTheDiffCannotShow(t *testing.T) {
	cases := map[string]struct {
		content  string
		wantCode int
		wantKind ShowRefusalCode
	}{
		"over the cap": {content: strings.Repeat("x", 3<<20), wantCode: http.StatusRequestEntityTooLarge, wantKind: showTooLarge},
		"binary":       {content: "PNG\x00\x01\x02", wantCode: http.StatusUnsupportedMediaType, wantKind: showBinary},
		"not utf-8":    {content: "caf\xe9\n", wantCode: http.StatusUnsupportedMediaType, wantKind: showNotUTF8},
	}
	for name, tc := range cases {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			skipNoGit(t)
			dir := t.TempDir()
			initFixtureRepo(t, dir)
			writeCommit(t, dir, "blob.dat", tc.content, "add blob")
			rec := showReq(t, newTestHandler(t, dir, WithShowMax(2<<20)), "blob.dat")
			var got struct {
				Content *string         `json:"content"`
				Error   string          `json:"error"`
				Code    ShowRefusalCode `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", rec.Body.String(), err)
			}
			if rec.Code != tc.wantCode || got.Code != tc.wantKind || got.Error == "" || got.Content != nil {
				t.Errorf("show %s = %d code %q error %q content %v, want %d code %q, a sentence and no content",
					name, rec.Code, got.Code, got.Error, got.Content != nil, tc.wantCode, tc.wantKind)
			}
		})
	}
}

// A blob exactly at the cap is served whole.
func TestHandleShow_ServesABlobAtTheCap(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeCommit(t, dir, "full.txt", strings.Repeat("y", 4096), "add")
	rec := showReq(t, newTestHandler(t, dir, WithShowMax(4096)), "full.txt")
	var got ShowResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(got.Content) != 4096 {
		t.Errorf("show at the cap = %d (%d bytes), want 200 with all 4096", rec.Code, len(got.Content))
	}
}

// A file whose name starts with a dash can be changed, so its committed side can be shown: the path
// reaches git inside the one HEAD:<path> operand, never as an option.
func TestHandleShow_ShowsADashLeadingFile(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "-notes", "kept\n")
	runGit(t, dir, "add", "--", "-notes")
	runGit(t, dir, "commit", "-q", "-m", "add notes")
	rec := showReq(t, newTestHandler(t, dir), "-notes")
	var got ShowResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil || got.Content != "kept\n" {
		t.Errorf("show -notes = %d %s, want 200 with its content", rec.Code, rec.Body.String())
	}
}
