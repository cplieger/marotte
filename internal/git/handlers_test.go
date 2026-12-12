package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/go/textsafe"
	"golang.org/x/sync/singleflight"
)

func TestRepoDir(t *testing.T) {
	workDir := filepath.FromSlash("/home/user/work")
	h := &Handler{workDir: workDir}

	tests := []struct {
		name string
		repo string
		want string
	}{
		{"empty string falls back to workDir", "", workDir},
		{"dot falls back to workDir", ".", workDir},
		{"parent traversal rejected", "..", workDir},
		{"nested parent traversal rejected", "foo/../../etc", workDir},
		{"any parent segment rejected", "child/../sibling", workDir},
		{"adjacent dots in a name are a name", "foo..bar", filepath.Join(workDir, "foo..bar")},
		{"leading double dots in a name are a name", "..drafts", filepath.Join(workDir, "..drafts")},
		{"absolute unix path rejected", "/etc/passwd", workDir},
		{"normal subdir joined", "project", filepath.Join(workDir, "project")},
		{"nested subdir joined", "a/b/c", filepath.Join(workDir, filepath.Clean("a/b/c"))},
		{"trailing slash cleaned", "project/", filepath.Join(workDir, "project")},
		{"multi-slash collapsed", "a//b", filepath.Join(workDir, filepath.Clean("a/b"))},
		{"single-dot segment cleaned", "a/./b", filepath.Join(workDir, filepath.Clean("a/b"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := h.repoDir(tt.repo)
			if got != tt.want {
				t.Errorf("repoDir(%q) = %q, want %q", tt.repo, got, tt.want)
			}
		})
	}
}

func TestRepoDir_NeverEscapesWorkDir(t *testing.T) {
	workDir := filepath.FromSlash("/home/user/work")
	h := &Handler{workDir: workDir}
	inputs := []string{
		"", ".", "..", "../../etc/passwd", "/absolute", "/etc",
		"project", "a/b", "a/../b", "./legit", "legit/./ok",
		"legit//double", "trailing/",
	}
	for _, in := range inputs {
		got := h.repoDir(in)
		if got != workDir {
			rel, err := filepath.Rel(workDir, got)
			if err != nil {
				t.Errorf("repoDir(%q) = %q: not relative to workDir: %v", in, got, err)
				continue
			}
			if rel == ".." || (len(rel) >= 3 && rel[:3] == ".."+string(filepath.Separator)) {
				t.Errorf("repoDir(%q) = %q: escapes workDir (rel=%q)", in, got, rel)
			}
		}
	}
}

func TestStatusLabel(t *testing.T) {
	tests := []struct {
		want string
		in   byte
	}{
		{in: 'M', want: "Modified"},
		{in: 'A', want: "Added"},
		{in: 'D', want: "Deleted"},
		{in: 'R', want: "Renamed"},
		{in: 'C', want: "Copied"},
		{in: 'U', want: "Unmerged"},
		{in: '?', want: "Untracked"},
		{in: ' ', want: "Unknown"},
		{in: 'X', want: "Unknown"},
		{in: 'Z', want: "Unknown"},
		{in: 0, want: "Unknown"},
	}
	for _, tt := range tests {
		got := statusLabel(tt.in)
		if got != tt.want {
			t.Errorf("statusLabel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRepoFromQuery(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"missing query param", "/api/git/status", ""},
		{"empty query param", "/api/git/status?repo=", ""},
		{"populated query param", "/api/git/status?repo=project", "project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.url, nil)
			got := repoFromQuery(req)
			if got != tt.want {
				t.Errorf("repoFromQuery(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestNewHandler_Fields(t *testing.T) {
	h := newTestHandler(t, "/work")
	if h.workDir != "/work" {
		t.Errorf("workDir = %q, want %q", h.workDir, "/work")
	}
}

func TestHandleShow_Rejections(t *testing.T) {
	type testCase struct {
		name    string
		path    string
		ref     string
		rawPath bool
		rawRef  bool
	}
	cases := []testCase{
		{name: "missing_path", path: "", ref: ""},
		{name: "ref_with_space", path: "foo", ref: "bad ref"},
		{name: "ref_starting_with_dash", path: "foo", ref: "-exec"},
		{name: "ref_carriage_return", path: "foo", ref: "HEAD\rmalicious", rawRef: true},
		{name: "ref_null_byte", path: "foo", ref: "HEAD\x00abc", rawRef: true},
		{name: "ref_colon_metachar", path: "foo", ref: "HEAD:inject", rawRef: true},
		{name: "ref_asterisk_metachar", path: "foo", ref: "HEAD*", rawRef: true},
		{name: "path_traversal_parent", path: "../../etc/passwd"},
		{name: "path_traversal_dotdot", path: ".."},
		{name: "path_traversal_nested", path: "a/../../x"},
		{name: "path_absolute", path: "/etc/passwd"},
		{name: "path_null_byte", path: "has\x00null", rawPath: true},
		{name: "path_newline", path: "has\nnewline", rawPath: true},
		{name: "path_cr", path: "has\rcr", rawPath: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			req := httptest.NewRequest(http.MethodGet, "/api/git/show", nil)
			q := req.URL.Query()
			if tc.path != "" {
				q.Set("path", tc.path)
			}
			if tc.ref != "" {
				q.Set("ref", tc.ref)
			}
			if tc.rawPath || tc.rawRef {
				req.URL.RawQuery = q.Encode()
			} else {
				req.URL.RawQuery = q.Encode()
			}
			rec := httptest.NewRecorder()
			h.handleShow(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("code = %d, want 400", rec.Code)
			}
		})
	}
}

// A workspace root that is not itself a repository has no committed revision of
// anything, which is the absence of a base rather than a git FAILURE. The distinction is
// what keeps a real failure legible: folded together, a broken object database renders
// as "this file is brand new" and silently claims every line was added.
func TestHandleShow_PathOutsideEveryRepoIsNotAFailure(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	req := httptest.NewRequest(http.MethodGet, "/api/git/show?path=nonexistent", nil)
	rec := httptest.NewRecorder()
	h.handleShow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"error":"`+string(kindNotInRepo)+`"`) {
		t.Errorf("body = %q, want the not-in-repo marker: no repository owns the path", body)
	}
	if strings.Contains(body, string(kindShowFailed)) {
		t.Errorf("body = %q, want the absence of a base reported as such rather than as a git failure", body)
	}
}

// An absent `repo` must resolve the OWNING repo, not default to the workspace root: for
// a file in a subdirectory repo, `git show HEAD:sub/tracked.txt` there finds nothing, the
// base comes back empty and the diff claims every line was added. Every caller holding
// only a workspace-relative path is in this shape — a turn's changed-file ledger, a tool
// card's filename — because translate.relPath knows nothing about repos.
func TestHandleShow_ResolvesTheOwningRepoWhenNoneIsNamed(t *testing.T) {
	work := t.TempDir()
	initFixtureRepo(t, work)
	sub := filepath.Join(work, "sub")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	initFixtureRepo(t, sub)
	writeCommit(t, sub, "tracked.txt", "from the subrepo\n", "add tracked")

	h := newTestHandler(t, work)
	req := httptest.NewRequest(http.MethodGet, "/api/git/show?path=sub/tracked.txt", nil)
	rec := httptest.NewRecorder()
	h.handleShow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Content string `json:"content"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", rec.Body.String(), err)
	}
	if got.Error != "" {
		t.Fatalf("error = %q, want the subrepo resolved", got.Error)
	}
	if got.Content != "from the subrepo\n" {
		t.Errorf("content = %q, want the committed base from the owning repo."+
			" Empty means the base was read from the workspace root, so the diff"+
			" claims every line was added", got.Content)
	}
}

// A file that genuinely does not exist at the ref, inside a real repo, is still
// the empty-base case: the diff renders as all-add, which is correct for a new
// file. This is the branch kindNotInRepo must NOT swallow.
func TestHandleShow_MissingFileInARepoReturnsEmptyContent(t *testing.T) {
	work := t.TempDir()
	initFixtureRepo(t, work)
	h := newTestHandler(t, work)
	req := httptest.NewRequest(http.MethodGet, "/api/git/show?path=never-committed.txt", nil)
	rec := httptest.NewRecorder()
	h.handleShow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, `"content":""`) {
		t.Errorf("body = %q, want empty content for a file absent at the ref", body)
	}
}

// TestHandleShow_AbsentAtRefCarriesTheMarker: without the marker the client captions the empty base
// pane with the ref, claiming the ref holds the file empty.
func TestHandleShow_AbsentAtRefCarriesTheMarker(t *testing.T) {
	work := t.TempDir()
	initFixtureRepo(t, work)
	h := newTestHandler(t, work)

	tests := []struct {
		name        string
		path        string
		wantPresent bool
	}{
		{name: "absent_at_head", path: "never-committed.txt", wantPresent: true},
		{name: "present_at_head", path: "README.md", wantPresent: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/git/show?path="+tc.path, nil)
			rec := httptest.NewRecorder()
			h.handleShow(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal %q: %v", rec.Body.String(), err)
			}
			marker, present := body["absent"]
			if present != tc.wantPresent {
				t.Fatalf("absent key present = %v, want %v for path %q (body = %s)",
					present, tc.wantPresent, tc.path, rec.Body.String())
			}
			if present && marker != true {
				t.Errorf("absent = %v, want true for path %q", marker, tc.path)
			}
		})
	}
}

// An explicitly named repo still wins: the resolution only fills in a MISSING
// answer, it never overrides a caller that knows which repository it means.
func TestHandleShow_ExplicitRepoIsNotReResolved(t *testing.T) {
	work := t.TempDir()
	sub := filepath.Join(work, "sub")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	initFixtureRepo(t, sub)
	writeCommit(t, sub, "tracked.txt", "named\n", "add tracked")

	h := newTestHandler(t, work)
	req := httptest.NewRequest(http.MethodGet,
		"/api/git/show?repo=sub&path=tracked.txt", nil)
	rec := httptest.NewRecorder()
	h.handleShow(rec, req)
	if body := rec.Body.String(); !strings.Contains(body, "named") {
		t.Errorf("body = %q, want the named repo's content (path stays repo-relative)", body)
	}
}

// ownerOf is the rule the handler leans on, and it has three shapes worth
// pinning independently of an HTTP round trip.
func TestOwnerOf(t *testing.T) {
	work := t.TempDir()
	initFixtureRepo(t, work)
	for _, name := range []string{"sub", "sub-longer"} {
		dir := filepath.Join(work, name)
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		initFixtureRepo(t, dir)
	}
	h := newTestHandler(t, work)

	tests := []struct {
		name      string
		path      string
		wantRepo  string
		wantInner string
		wantOK    bool
		reason    string
	}{{
		name: "SubdirRepoWins", path: "sub/a.go",
		wantRepo: "sub", wantInner: "a.go", wantOK: true,
		reason: "the nearest repo owns the file, not the workspace root",
	}, {
		name: "RootRepoOwnsTheRest", path: "top.go",
		wantRepo: ".", wantInner: "top.go", wantOK: true,
		reason: "the workspace-root repo is the fallback, which reproduces the old default",
	}, {
		name: "LongerRepoNameWins", path: "sub-longer/b.go",
		wantRepo: "sub-longer", wantInner: "b.go", wantOK: true,
		reason: "of two matching names the longer one is the nearer repo",
	}, {
		// A sibling directory whose name begins with a repo's name: a string-prefix test gets it
		// wrong.
		name: "ASiblingBeginningWithARepoNameIsNotInIt", path: "subx/file.go",
		wantRepo: ".", wantInner: "subx/file.go", wantOK: true,
		reason: "ownership is separator-precise, not a string prefix",
	}, {
		name: "RepoDirectoryItselfIsNotAFile", path: "sub",
		wantRepo: ".", wantInner: "sub", wantOK: true,
		reason: "naming the repo dir is not naming a file in it, so it falls back to the root",
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, inner, ok := h.ownerOf(t.Context(), tt.path)
			if repo != tt.wantRepo || inner != tt.wantInner || ok != tt.wantOK {
				t.Errorf("ownerOf(%q) = (%q, %q, %v), want (%q, %q, %v) — %s",
					tt.path, repo, inner, ok, tt.wantRepo, tt.wantInner, tt.wantOK, tt.reason)
			}
		})
	}
}

// With no repository anywhere there is no owner, which is what makes the
// handler's not-in-repo answer reachable.
func TestOwnerOf_NoRepositoryMeansNoOwner(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	if repo, inner, ok := h.ownerOf(t.Context(), "anything.go"); ok {
		t.Errorf("ownerOf = (%q, %q, true), want no owner in a workspace with no repos", repo, inner)
	}
}

func TestPRRefShape(t *testing.T) {
	tests := []struct {
		name, remote, want string
	}{
		{"github https", "https://github.com/owner/repo.git", "refs/pull/%d/head"},
		{"github ssh", "git@github.com:owner/repo.git", "refs/pull/%d/head"},
		{"gitea self-hosted", "https://gitea.example.com/owner/repo.git", "refs/pull/%d/head"},
		{"codeberg", "https://codeberg.org/owner/repo.git", "refs/pull/%d/head"},
		{"gitlab cloud https", "https://gitlab.com/owner/repo.git", "refs/merge-requests/%d/head"},
		{"gitlab self-hosted", "https://gitlab.internal.example.com/o/r.git", "refs/merge-requests/%d/head"},
		{"gitlab ssh", "git@gitlab.com:owner/repo.git", "refs/merge-requests/%d/head"},
		{"empty remote falls back to github shape", "", "refs/pull/%d/head"},
		{"unknown remote falls back to github shape", "https://bitbucket.org/o/r.git", "refs/pull/%d/head"},
		{"github path contains gitlab", "https://github.com/gitlab/tooling.git", "refs/pull/%d/head"},
		{"codeberg path contains gitlab", "https://codeberg.org/o/gitlab-clone.git", "refs/pull/%d/head"},
		{"gitea scp path contains gitlab", "git@gitea.example.com:org/gitlab-runner.git", "refs/pull/%d/head"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := prRefShape(tt.remote)
			if got != tt.want {
				t.Errorf("prRefShape(%q) = %q, want %q", tt.remote, got, tt.want)
			}
		})
	}
}

func TestRequirePOST_AcceptsPOST(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	rec := httptest.NewRecorder()
	if !requirePOST(rec, req) {
		t.Errorf("requirePOST(POST) = false, want true")
	}
}

func TestRequirePOST_RejectsOtherMethods(t *testing.T) {
	methods := []string{
		http.MethodGet, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodHead,
	}
	for _, m := range methods {
		t.Run(m, func(t *testing.T) {
			req := httptest.NewRequest(m, "/x", nil)
			rec := httptest.NewRecorder()
			if requirePOST(rec, req) {
				t.Errorf("requirePOST(%s) = true, want false", m)
			}
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("code = %d, want 405", rec.Code)
			}
		})
	}
}

func TestDecodePostBody_SuccessPopulatesStruct(t *testing.T) {
	body := strings.NewReader(`{"repo":"foo"}`)
	req := httptest.NewRequest(http.MethodPost, "/x", body)
	rec := httptest.NewRecorder()

	var got repoBody
	ok := decodePostBody(rec, req, &got, "bad")

	if !ok {
		t.Fatalf("decodePostBody returned false, want true")
	}
	if got.Repo != "foo" {
		t.Errorf("Repo = %q, want %q", got.Repo, "foo")
	}
}

func TestDecodePostBody_MalformedJSONRejected(t *testing.T) {
	body := strings.NewReader(`{not-json`)
	req := httptest.NewRequest(http.MethodPost, "/x", body)
	rec := httptest.NewRecorder()

	var got repoBody
	ok := decodePostBody(rec, req, &got, "custom error msg")

	if ok {
		t.Fatalf("decodePostBody returned true on malformed JSON")
	}
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "custom error msg") {
		t.Errorf("body %q does not contain custom error message", rec.Body.String())
	}
}

func TestDecodePostBodyOptional_MalformedJSONRejected(t *testing.T) {
	body := strings.NewReader(`{not-json`)
	req := httptest.NewRequest(http.MethodPost, "/x", body)
	rec := httptest.NewRecorder()

	var got repoBody
	if decodePostBodyOptional(rec, req, &got) {
		t.Fatalf("decodePostBodyOptional(%q) = true, want false", `{not-json`)
	}
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
}

func TestDecodePostBodyOptional_EmptyBodyIgnored(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	rec := httptest.NewRecorder()

	var got repoBody
	if !decodePostBodyOptional(rec, req, &got) {
		t.Fatalf("decodePostBodyOptional(nil body) = false, want true")
	}
	if got.Repo != "" {
		t.Errorf("Repo = %q, want empty on nil body", got.Repo)
	}
}

// TestSyncHandlers_OversizeBodyRefusedBeforeGit pins the refusal on the four handlers
// whose body is optional: an oversize body means the server stopped reading before Repo
// arrived, and a zero Repo resolves to the WORKSPACE ROOT, so waving it through runs
// push/pull/stash against the wrong tree and answers 200. The status is what proves git
// was never reached — writeCmdResult answers 200 either way, so only the decode refuses.
func TestSyncHandlers_OversizeBodyRefusedBeforeGit(t *testing.T) {
	body := `{"repo":"` + strings.Repeat("A", int(httpserver.MaxJSONBody)) + `"}`

	tests := []struct {
		handler func(h *Handler) http.HandlerFunc
		name    string
	}{
		{func(h *Handler) http.HandlerFunc { return h.handlePush }, "push"},
		{func(h *Handler) http.HandlerFunc { return h.handlePull }, "pull"},
		{func(h *Handler) http.HandlerFunc { return h.handleStash }, "stash"},
		{func(h *Handler) http.HandlerFunc { return h.handleStashPop }, "stash-pop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			req := httptest.NewRequest(http.MethodPost, "/api/git/"+tt.name, strings.NewReader(body))
			rec := httptest.NewRecorder()

			tt.handler(h)(rec, req)

			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Errorf("%s with a %d-byte body (cap %d): code = %d, want %d",
					tt.name, len(body), httpserver.MaxJSONBody, rec.Code, http.StatusRequestEntityTooLarge)
			}
			if !strings.Contains(rec.Body.String(), "request body too large") {
				t.Errorf("%s with an oversize body: body = %q, want it to name the refusal",
					tt.name, rec.Body.String())
			}
		})
	}
}

// A truncated body also lost its Repo, so it is refused before git like an oversize one.
func TestSyncHandlers_TruncatedBodyRefusedBeforeGit(t *testing.T) {
	tests := []struct {
		handler func(h *Handler) http.HandlerFunc
		name    string
	}{
		{func(h *Handler) http.HandlerFunc { return h.handlePush }, "push"},
		{func(h *Handler) http.HandlerFunc { return h.handlePull }, "pull"},
		{func(h *Handler) http.HandlerFunc { return h.handleStash }, "stash"},
		{func(h *Handler) http.HandlerFunc { return h.handleStashPop }, "stash-pop"},
		{func(h *Handler) http.HandlerFunc { return h.handlePullAll }, "pull-all"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workDir := t.TempDir()
			initFixtureRepo(t, workDir)
			h := newTestHandler(t, workDir)
			req := httptest.NewRequest(http.MethodPost, "/api/git/"+tt.name, strings.NewReader(`{"repo":"marotte"`))
			rec := httptest.NewRecorder()

			tt.handler(h)(rec, req)

			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid json") {
				t.Errorf("%s with a truncated body: %d %s, want 400 invalid json", tt.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestWriteCmdResult_SuccessEmitsOutputOnly(t *testing.T) {
	rec := httptest.NewRecorder()
	writeCmdResult(rec, "hello world", nil)

	if rec.Code != http.StatusOK {
		t.Errorf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"output":"hello world"`) {
		t.Errorf("body %q missing output field", body)
	}
	if strings.Contains(body, `"error"`) {
		t.Errorf("body %q contains error field on success", body)
	}
}

func TestWriteCmdResult_ErrorSetsErrorFieldNotOutput(t *testing.T) {
	rec := httptest.NewRecorder()
	writeCmdResult(rec, "fatal: not a git repo", errors.New("exit 128"))

	body := rec.Body.String()
	if !strings.Contains(body, `"error":"fatal: not a git repo"`) {
		t.Errorf("body %q missing error field", body)
	}
	if strings.Contains(body, `"output"`) {
		t.Errorf("body %q must not contain output on failure", body)
	}
}

func TestWriteCmdResult_EmptyOutputFallsBackToErrMessage(t *testing.T) {
	rec := httptest.NewRecorder()
	writeCmdResult(rec, "", errors.New(`exec: "git": executable file not found`))

	body := rec.Body.String()
	if !strings.Contains(body, `exec: \"git\"`) {
		t.Errorf("body %q does not surface err.Error() fallback", body)
	}
}

func TestWriteCmdResult_ScrubsAuthInErrorOutput(t *testing.T) {
	rec := httptest.NewRecorder()
	writeCmdResult(rec,
		"fatal: authentication failed for https://alice:ghp_TOKEN123@github.com/org/repo.git",
		errors.New("exit 128"))
	body := rec.Body.String()
	if strings.Contains(body, "ghp_TOKEN123") {
		t.Errorf("body %q leaked token", body)
	}
	if strings.Contains(body, "alice") {
		t.Errorf("body %q leaked username in userinfo", body)
	}
	if !strings.Contains(body, "github.com") {
		t.Errorf("body %q scrubbed too aggressively (host missing)", body)
	}
}

// A private header in git's output never reaches the body, whether the output is git's own or a wrapped error's text.
func TestWriteCmdResult_ScrubsPrivateHeaders(t *testing.T) {
	const secret = "pr1v4t3s3nt1n3l"
	for name, tc := range map[string]struct {
		out string
		err error
	}{
		"git's output":    {out: "error: RPC failed\n< x-api-key: " + secret + "\n", err: errors.New("exit 128")},
		"a wrapped error": {err: fmt.Errorf("git push: %w", errors.New("Proxy-Authorization: Negotiate "+secret))},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeCmdResult(rec, tc.out, tc.err)
			if body := rec.Body.String(); strings.Contains(body, secret) || !strings.Contains(body, "[REDACTED]") {
				t.Errorf("body %q, want the header value redacted", body)
			}
		})
	}
}

// A failed git show answers show_failed with git's own text redacted: a credential URL, a token and a private header
// planted in its stderr reach neither the detail nor the body.
func TestHandleShow_AFailedShowRedactsItsDetail(t *testing.T) {
	const token, header, userinfo = "f41l3dsh0wt0k3n", "sh0whe4d3rs3cr3t", "us3r:pa55w0rd"
	work := t.TempDir()
	stageFakeGit(t, `echo "fatal: unable to read https://`+userinfo+`@example.com/r.git" >&2
echo "remote: retry with token=`+token+`" >&2
echo "< x-api-key: `+header+`" >&2
exit 1`)
	h := newTestHandler(t, work)
	rec := httptest.NewRecorder()
	h.handleShow(rec, httptest.NewRequest(http.MethodGet, "/api/git/show?repo=.&path=a.txt", nil))

	body := rec.Body.String()
	if !strings.Contains(body, string(kindShowFailed)) || !strings.Contains(body, "unable to read") {
		t.Fatalf("body = %s, want show_failed carrying git's redacted text", body)
	}
	for _, secret := range []string{token, header, "pa55w0rd"} {
		if strings.Contains(body, secret) {
			t.Errorf("body %s holds %q", body, secret)
		}
	}
}

// Each Git diagnostic shape logsafe's spans stop short of reaches neither a failed show's body nor its log record.
func TestHandleShow_AFailedShowRedactsGitShapes(t *testing.T) {
	const marker = "M4RK3R"
	for name, stderr := range map[string]string{
		"userinfo in a JSON member name": `echo "error: fetch failed" >&2
echo '{"https://u:` + marker + `@host/x":1}' >&2`,
		"a JSON line inside an open secret": `echo 'secret=[' >&2
echo '{"v":"` + marker + `"}' >&2
echo ']' >&2`,
		"a query value past a quote":    `echo "fatal: https://host/r?token=a'` + marker + `&x=1" >&2`,
		"an Authorization folded value": `printf 'Authorization: Bearer\r\n ` + marker + `\n' >&2`,
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			work := t.TempDir()
			stageFakeGit(t, stderr+"\nexit 1")
			h := newTestHandler(t, work)
			rec := httptest.NewRecorder()
			h.handleShow(rec, httptest.NewRequest(http.MethodGet, "/api/git/show?repo=.&path=a.txt", nil))
			if body := rec.Body.String(); !strings.Contains(body, string(kindShowFailed)) || strings.Contains(body, marker) {
				t.Errorf("body = %s, want show_failed without %q", body, marker)
			}
			if strings.Contains(logs.String(), marker) {
				t.Errorf("log = %s, holds %q", logs.String(), marker)
			}
		})
	}
}

// The clone Info log takes a query value whole, through a quote, to the next pair.
func TestHandleClone_LogsAQuotedQueryValueRedacted(t *testing.T) {
	const marker = "M4RK3R"
	logs := captureLogs(t)
	work := t.TempDir()
	stageFakeGitExiting(t, "mkdir -p r/.git", 0)
	h := newTestHandler(t, work)
	body := `{"url":"https://example.com/r.git?token=a'` + marker + `&x=1"}`
	h.handleClone(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/git/clone", strings.NewReader(body)))
	if strings.Contains(logs.String(), marker) || !strings.Contains(logs.String(), "git clone") {
		t.Errorf("log = %s, want the clone record without %q", logs.String(), marker)
	}
}

// gitMarkers are independent credential markers: one in URL userinfo, one under a named token key, one in an
// authorization header, so a route keeping any one of them fails on its own marker.
var gitMarkers = map[string]string{
	"userinfo": "https://alice:U53R1NF0M4RK@github.com/org/repo.git",
	"token":    "https://github.com/org/repo.git?access_token=T0K3NM4RK&x=1",
	"header":   "Authorization: Bearer H34D3RM4RK",
	"labelled": `Authorization: 'label' L4B3LM4RK`,
}

func assertNoGitMarker(t *testing.T, where, text string) {
	t.Helper()
	for _, m := range []string{"U53R1NF0M4RK", "T0K3NM4RK", "H34D3RM4RK", "L4B3LM4RK"} {
		if strings.Contains(text, m) {
			t.Errorf("%s holds %q: %s", where, m, text)
		}
	}
}

// Every ruled route carries each marker out redacted: a command result's body, and a failed clone's final envelope
// and log.
func TestGitRoutes_RedactEachIndependentMarker(t *testing.T) {
	for name, line := range gitMarkers {
		t.Run(name+" in a command result", func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeCmdResult(rec, "fatal: unable to access '"+line+"': denied", errors.New("exit 128"))
			assertNoGitMarker(t, "body", rec.Body.String())
		})
		t.Run(name+" in a failed clone", func(t *testing.T) {
			prevInterval := progressInterval
			progressInterval = 0
			t.Cleanup(func() { progressInterval = prevInterval })
			logs := captureLogs(t)
			work := t.TempDir()
			stageFakeGitExiting(t, `echo "fatal: unable to access '`+line+`': denied" >&2`, 128)
			h := newTestHandler(t, work)
			rec := httptest.NewRecorder()
			h.handleClone(rec, httptest.NewRequest(http.MethodPost, "/api/git/clone",
				strings.NewReader(`{"url":"https://github.com/cplieger/loki.git"}`)))
			lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
			last := lines[len(lines)-1]
			if !strings.Contains(last, "unable to access") {
				t.Errorf("final envelope = %q, want git's failure kept", last)
			}
			assertNoGitMarker(t, "the clone stream", rec.Body.String())
			assertNoGitMarker(t, "the log", logs.String())
		})
	}
}

// TestGitExec_ScrubsInheritedEnv pins gitExec's env scrub and its cmdline -c hardening against
// prompt hijacking and runtime gitconfig injection.
func TestGitExec_ScrubsInheritedEnv(t *testing.T) {
	// Every known runtime-injection path from a compromised parent env; the scrub must win by
	// os/exec's last-wins duplicate-key semantics.
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.ext.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'protocol.ext.allow=always'")

	want := map[string]string{
		"GIT_TERMINAL_PROMPT":    "0",
		"GIT_ASKPASS":            "",
		"SSH_ASKPASS":            "",
		"GIT_PROTOCOL_FROM_USER": "0",
		"GIT_CONFIG_COUNT":       "",
		"GIT_CONFIG_PARAMETERS":  "",
	}
	cmd := gitExec(t.Context(), t.TempDir(), "status")

	got := make(map[string]string, len(cmd.Env))
	for _, kv := range cmd.Env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			got[k] = v
		}
	}
	for k, wantVal := range want {
		gotVal, ok := got[k]
		if !ok {
			t.Errorf("gitExec env missing %q (security regression: CVE-class exposure)", k)
			continue
		}
		if gotVal != wantVal {
			t.Errorf("gitExec env %q = %q, want %q", k, gotVal, wantVal)
		}
	}

	// gitconfig FILES stay loadable, so the registered credential helpers serve private HTTPS
	// clones.
	for _, k := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		if v, ok := got[k]; ok {
			t.Errorf("gitExec env %q = %q must not be set; pinning it disables credential helpers from gitconfig", k, v)
		}
	}

	wantArgPair := []string{"-c", "protocol.ext.allow=never"}
	foundExt := false
	for i := range len(cmd.Args) - 1 {
		if cmd.Args[i] == wantArgPair[0] && cmd.Args[i+1] == wantArgPair[1] {
			foundExt = true
			break
		}
	}
	if !foundExt {
		t.Errorf("gitExec args missing `-c protocol.ext.allow=never` (security regression: ext:: transport may be re-enabled by gitconfig); got %v", cmd.Args)
	}

	if len(cmd.Args) < 2 || cmd.Args[0] == "" {
		t.Fatalf("gitExec args = %v, want [git, -c, ..., status, ...]", cmd.Args)
	}
	if !strings.HasSuffix(cmd.Args[0], "git") {
		t.Errorf("gitExec arg[0] = %q, want binary ending in 'git'", cmd.Args[0])
	}
	foundStatus := slices.Contains(cmd.Args[1:], "status")
	if !foundStatus {
		t.Errorf("gitExec args missing 'status' subcommand: %v", cmd.Args)
	}
}

func TestRedactCredentials_Idempotent(t *testing.T) {
	inputs := []string{
		"https://user:pwd@host/path",
		"http://a@b@c@host/",
		"git://a@b@c@host/repo",
		"?token=secret&other=ok",
		"Authorization: Bearer abc",
	}
	for _, in := range inputs {
		once := redactCredentials(in)
		twice := redactCredentials(once)
		if once != twice {
			t.Errorf("redactCredentials not idempotent: f(%q)=%q, f(f(x))=%q", in, once, twice)
		}
	}
}

func TestSanitizeRepoPaths_Accepts(t *testing.T) {
	got, err := sanitizeRepoPaths([]string{"a/b.txt", "./c", "d/e/f.go", "single"})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	want := []string{"a/b.txt", "c", filepath.Clean("d/e/f.go"), "single"}
	if !slices.Equal(got, want) {
		t.Errorf("got = %v, want %v", got, want)
	}
}

func TestSanitizeRepoPaths_SkipsEmpty(t *testing.T) {
	got, err := sanitizeRepoPaths([]string{"", "a", ""})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(got, []string{"a"}) {
		t.Errorf("got = %v, want [a]", got)
	}
}

func TestSanitizeRepoPaths_Rejects(t *testing.T) {
	tests := []struct {
		name   string
		wantEr string
		in     []string
	}{
		{name: "parent traversal", in: []string{".."}, wantEr: "escapes"},
		{name: "prefix traversal", in: []string{"../etc/passwd"}, wantEr: "escapes"},
		{
			name: "mid-path traversal normalises to ..",
			in:   []string{"a/../../x"}, wantEr: "escapes",
		},
		{name: "absolute path", in: []string{"/etc/passwd"}, wantEr: "absolute"},
		{name: "null byte", in: []string{"a\x00b"}, wantEr: "null byte"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := sanitizeRepoPaths(tt.in)
			if err == nil {
				t.Fatalf("err = nil, want error containing %q", tt.wantEr)
			}
			if !strings.Contains(err.Error(), tt.wantEr) {
				t.Errorf("err = %v, want error containing %q", err, tt.wantEr)
			}
		})
	}
}

func TestSanitizeRepoPaths_TooManyPathsRejected(t *testing.T) {
	huge := make([]string, maxRepoPaths+1)
	for i := range huge {
		huge[i] = "f"
	}
	_, err := sanitizeRepoPaths(huge)
	if err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("err = %v, want 'too many paths'", err)
	}
}

func TestHandleClone_MalformedBodyRejected(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/git/clone", strings.NewReader("not json"))
	rec := httptest.NewRecorder()
	h.handleClone(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
}

func TestHandleClone_EmptyURLRejected(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/git/clone", strings.NewReader(`{"url":""}`))
	rec := httptest.NewRecorder()
	h.handleClone(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "url required") {
		t.Errorf("body %q missing expected error", rec.Body.String())
	}
}

func TestHandleClone_RejectsInvalidSchemes(t *testing.T) {
	cases := []string{
		"http://example.com/repo.git",
		"ftp://example.com/repo.git",
		"file:///etc/passwd",
		"--upload-pack=evil",
		"ssh://evil",
		"git://no-scheme-allowed",
	}
	for _, url := range cases {
		t.Run(url, func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			body := `{"url":` + strconv.Quote(url) + `}`
			req := httptest.NewRequest(http.MethodPost, "/api/git/clone", strings.NewReader(body))
			rec := httptest.NewRecorder()
			h.handleClone(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("scheme %q: code = %d, want 400", url, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "only https:// and git@ URLs allowed") {
				t.Errorf("scheme %q: body %q missing expected error", url, rec.Body.String())
			}
		})
	}
}

func TestCloneDirName(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"https with .git suffix", "https://github.com/cplieger/marotte.git", "marotte"},
		{"https without .git suffix", "https://github.com/cplieger/marotte", "marotte"},
		{"dot-named repo", "https://github.com/cplieger/.kiro.git", ".kiro"},
		{"trailing slash", "https://github.com/cplieger/marotte.git/", "marotte"},
		{"scp style", "git@github.com:cplieger/.kiro.git", ".kiro"},
		{"scp style without suffix", "git@github.com:cplieger/marotte", "marotte"},
		{"query stripped", "https://example.com/o/r.git?ref=main", "r"},
		{"host only", "https://github.com", ""},
		{"root path only", "https://github.com/", ""},
		{"repo named .git refused", "https://github.com/o/.git.git", ""},
		{"dot refused", "https://github.com/o/.", ""},
		{"parent traversal refused", "https://github.com/o/..", ""},
		{"flag-shaped name refused", "https://github.com/o/-x.git", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := cloneDirName(tc.url); got != tc.want {
				t.Errorf("cloneDirName(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestInspectCloneDest(t *testing.T) {
	stateName := func(s destState) string {
		switch s {
		case destAbsent:
			return "destAbsent"
		case destForeign:
			return "destForeign"
		case destEmpty:
			return "destEmpty"
		case destRepo:
			return "destRepo"
		case destOccupied:
			return "destOccupied"
		}
		return "unknown"
	}

	base := t.TempDir()
	mkdir := func(rel string) string {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	empty := mkdir("empty")
	repo := mkdir("repo/.git")
	_ = repo
	write(filepath.Join(mkdir("occupied/settings"), "lsp.json"))
	plainFile := filepath.Join(base, "afile")
	write(plainFile)
	link := filepath.Join(base, "link")
	if err := os.Symlink(empty, link); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		dir  string
		want destState
	}{
		{"absent", filepath.Join(base, "nope"), destAbsent},
		{"plain file", plainFile, destForeign},
		{"symlink to a directory", link, destForeign},
		{"empty directory", empty, destEmpty},
		{"git repository", filepath.Join(base, "repo"), destRepo},
		{"directory with content", filepath.Join(base, "occupied"), destOccupied},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := inspectCloneDest(t.Context(), tc.dir)
			if err != nil || got != tc.want {
				t.Errorf("inspectCloneDest(%q) = %s, %v; want %s", tc.dir, stateName(got), err, stateName(tc.want))
			}
		})
	}
}

// TestClone_ExistingRepoIsReportedByName replaces git's opaque "already
// exists and is not an empty directory" with a message naming the repo and
// the way out. Reaches no network: the destination check short-circuits
// before any git subprocess runs.
func TestClone_ExistingRepoIsReportedByName(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, "marotte", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, workDir)
	out, err := h.clone(t.Context(), "https://github.com/cplieger/marotte.git", nil)
	if err == nil {
		t.Fatalf("clone into an existing repo: err = nil, want a refusal (out %q)", out)
	}
	if !strings.Contains(err.Error(), "marotte") || !strings.Contains(err.Error(), "Delete it") {
		t.Errorf("err = %q, want it to name the repo and say to delete it", err)
	}
}

// A clone cancelled before it looks at the destination never reads an existing repository as an
// adoption target, so its history, unpushed commits included, survives.
func TestClone_CancelledCloneKeepsAnExistingRepository(t *testing.T) {
	workDir := t.TempDir()
	dest := filepath.Join(workDir, "marotte")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	initFixtureRepo(t, dest)
	writeCommit(t, dest, "local.txt", "unpushed\n", "unpushed work")
	head := strings.TrimSpace(runGitOut(t, dest, "rev-parse", "HEAD"))
	h := newTestHandler(t, workDir)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.clone(ctx, "https://github.com/cplieger/marotte.git", nil); err == nil {
		t.Fatal("cancelled clone: err = nil, want failure")
	}
	if got := strings.TrimSpace(runGitOut(t, dest, "rev-parse", "HEAD")); got != head {
		t.Errorf("HEAD after the cancelled clone = %q, want the unpushed commit %q", got, head)
	}
	if _, err := os.Stat(filepath.Join(dest, ".git", "objects")); err != nil {
		t.Errorf("the repository's objects are gone: %v", err)
	}
}

// A failed adoption takes back a .git only when this clone's own `git init` made it: one that
// another writer put there after the destination was inspected stays.
func TestClone_FailedAdoptionKeepsAGitDirItDidNotCreate(t *testing.T) {
	work := t.TempDir()
	dest := filepath.Join(work, "loki")
	if err := os.MkdirAll(filepath.Join(dest, "settings"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake's `init` makes .git; the next step finds another writer's .git in its place and fails.
	stageFakeGit(t, `for a; do case $a in
init) mkdir -p .git; exit 0;;
remote) mv .git .git-ours; mkdir .git; echo theirs > .git/marker;;
esac; done`)
	h := newTestHandler(t, work)
	if _, err := h.clone(t.Context(), "https://github.com/cplieger/loki.git", nil); err == nil {
		t.Fatal("adoption with a failing git: err = nil, want failure")
	}
	if b, err := os.ReadFile(filepath.Join(dest, ".git", "marker")); err != nil || string(b) != "theirs\n" {
		t.Errorf("another writer's .git was removed by the failed adoption: %q %v", b, err)
	}
}

// Adoption claims the destination's .git before git init runs, so a .git another writer made in
// that window is refused and kept, never removed as this clone's.
func TestClone_AdoptionRefusesAGitDirMadeBeforeItsInit(t *testing.T) {
	work := t.TempDir()
	dest := filepath.Join(work, "loki")
	if err := os.MkdirAll(filepath.Join(dest, "settings"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := adoptionStarting
	adoptionStarting = func(dir string) {
		if err := os.MkdirAll(filepath.Join(dir, ".git", "objects"), 0o755); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { adoptionStarting = prev })
	stageFakeGit(t, `for a; do case $a in init) exit 0;; esac; done`)
	h := newTestHandler(t, work)
	if _, err := h.clone(t.Context(), "https://github.com/cplieger/loki.git", nil); err == nil {
		t.Fatal("adoption over another writer's .git: err = nil, want a refusal")
	}
	if _, err := os.Stat(filepath.Join(dest, ".git", "objects")); err != nil {
		t.Errorf("the other writer's .git was removed: %v", err)
	}
}

// stageFakeGit stages a fake `git` that mimics a clone killed mid-transfer: it runs script (staging
// a dead git's debris), then fails.
func stageFakeGit(t *testing.T, script string) {
	t.Helper()
	stageFakeGitExiting(t, script, 1)
}

// stageFakeGitExiting is stageFakeGit with the exit code chosen by the
// test — 0 for a transfer that must SUCCEED after its scripted behavior.
func stageFakeGitExiting(t *testing.T, script string, exit int) {
	t.Helper()
	bin := t.TempDir()
	fake := filepath.Join(bin, "git")
	tail := "echo 'fatal: early EOF' >&2\nexit 1\n"
	if exit == 0 {
		tail = "exit 0\n"
	}
	content := "#!/bin/sh\n" + script + "\n" + tail
	if err := os.WriteFile(fake, []byte(content), 0o755); err != nil { // #nosec G306 -- a test-local executable needs the exec bit
		t.Fatal(err)
	}
	// Staged through the seam, because gitExec pins argv[0] and a PATH fake cannot shadow it.
	prev := resolveGitBinary
	resolveGitBinary = func() (string, bool) { return fake, true }
	t.Cleanup(func() { resolveGitBinary = prev })
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A clone that failed after creating its destination must remove it whole:
// a leftover commitless .git skeleton reads as a cloned repository to
// discovery, so the UI shows "downloaded", offers delete-local, and refuses
// a second clone — all over a corpse. The live instance hit exactly this on a
// 511 MB clone the client's timeout killed mid-transfer.
func TestClone_FailedCloneRemovesTheDestinationItCreated(t *testing.T) {
	work := t.TempDir()
	stageFakeGit(t, `mkdir -p loki/.git`)
	h := newTestHandler(t, work)

	_, err := h.clone(t.Context(), "https://github.com/cplieger/loki.git", nil)
	if err == nil {
		t.Fatal("clone with a failing git: err = nil, want failure")
	}
	if _, statErr := os.Stat(filepath.Join(work, "loki")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("destination survives the failed clone: stat err = %v, want ErrNotExist", statErr)
	}
}

// A failed clone onto a name that already holds a file or a symlink removes nothing: what sits there is the user's,
// and git's own refusal is the answer.
func TestClone_FailedCloneLeavesANonDirectoryDestination(t *testing.T) {
	cases := map[string]func(t *testing.T, dest string){
		"a file": func(t *testing.T, dest string) {
			if err := os.WriteFile(dest, []byte("notes"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a symlink": func(t *testing.T, dest string) {
			if err := os.Symlink(t.TempDir(), dest); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			work := t.TempDir()
			dest := filepath.Join(work, "loki")
			plant(t, dest)
			stageFakeGit(t, `echo "fatal: destination path 'loki' already exists" >&2`)
			h := NewHandler(work)

			if _, err := h.clone(t.Context(), "https://github.com/cplieger/loki.git", nil); err == nil {
				t.Fatal("clone with a failing git: err = nil, want failure")
			}
			if _, statErr := os.Lstat(dest); statErr != nil {
				t.Errorf("%s at the destination was removed by the failed clone: %v", name, statErr)
			}
		})
	}
}

// A clone into a PRE-EXISTING empty directory keeps the directory (the user
// made it) and removes everything the failed transfer put inside it.
func TestClone_FailedCloneEmptiesAPreexistingEmptyDestination(t *testing.T) {
	work := t.TempDir()
	dest := filepath.Join(work, "loki")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	stageFakeGit(t, `mkdir -p loki/.git`)
	h := newTestHandler(t, work)

	_, err := h.clone(t.Context(), "https://github.com/cplieger/loki.git", nil)
	if err == nil {
		t.Fatal("clone with a failing git: err = nil, want failure")
	}
	if _, statErr := os.Stat(dest); statErr != nil {
		t.Fatalf("the user's directory must survive: stat err = %v", statErr)
	}
	entries, readErr := os.ReadDir(dest)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Errorf("destination holds %d entries after the failed clone, want 0 (first: %s)", len(entries), entries[0].Name())
	}
}

// A failed ADOPTION takes back only the .git that `git init` created; the
// content that made the directory an adoption target predates the operation
// and is the user's.
func TestClone_FailedAdoptionRemovesOnlyTheGitDir(t *testing.T) {
	work := t.TempDir()
	dest := filepath.Join(work, "loki")
	if err := os.MkdirAll(filepath.Join(dest, "settings"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "settings", "lsp.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// `init` succeeds and makes .git; the adoption's next step fails.
	stageFakeGit(t, `for a; do case $a in init) mkdir -p .git; exit 0;; esac; done`)
	h := newTestHandler(t, work)

	_, err := h.clone(t.Context(), "https://github.com/cplieger/loki.git", nil)
	if err == nil {
		t.Fatal("adoption with a failing git: err = nil, want failure")
	}
	if _, statErr := os.Stat(filepath.Join(dest, ".git")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf(".git survives the failed adoption: stat err = %v, want ErrNotExist", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "settings", "lsp.json")); statErr != nil {
		t.Errorf("the user's content must survive the failed adoption: stat err = %v", statErr)
	}
}

// A transfer that stops reporting progress is killed by the stall
// watchdog, and the error names the stall rather than echoing the last
// progress line as if it were git's verdict.
func TestRunTransfer_KillsAStalledTransfer(t *testing.T) {
	prev := cloneStallTimeout
	cloneStallTimeout = 200 * time.Millisecond
	t.Cleanup(func() { cloneStallTimeout = prev })
	work := t.TempDir()
	stageFakeGit(t, `echo 'Receiving objects:  42%' >&2
sleep 30`)

	start := time.Now()
	out, err := runTransfer(t.Context(), work, nil, "clone", "--progress", "--", "https://github.com/cplieger/loki.git")
	if err == nil {
		t.Fatalf("stalled transfer: err = nil, want a stall kill (out %q)", out)
	}
	if !strings.Contains(err.Error(), "stalled") {
		t.Errorf("err = %q, want it to name the stall", err)
	}
	if out != "" {
		t.Errorf("out = %q, want empty — a killed transfer's tail is a progress line, not a verdict", out)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("stall kill took %v, want well under the fake git's 30s sleep", elapsed)
	}
}

// A transfer that keeps reporting progress is NOT killed by the stall
// watchdog, however slow it is — progress is the liveness signal, not a
// wall clock. The fake reports past several stall windows and succeeds.
func TestRunTransfer_ProgressKeepsASlowTransferAlive(t *testing.T) {
	prev := cloneStallTimeout
	cloneStallTimeout = 400 * time.Millisecond
	t.Cleanup(func() { cloneStallTimeout = prev })
	work := t.TempDir()
	// 16 lines 50ms apart outlast the stall budget twice over, with each gap far inside it under load.
	stageFakeGitExiting(t, `i=0
while [ $i -lt 16 ]; do
  echo "Receiving objects: ${i}%" >&2
  sleep 0.05
  i=$((i+1))
done`, 0)

	var lines []string
	out, err := runTransfer(t.Context(), work, func(line string) { lines = append(lines, line) },
		"clone", "--progress", "--", "https://github.com/cplieger/loki.git")
	if err != nil {
		t.Fatalf("slow-but-alive transfer: err = %v (out %q), want success", err, out)
	}
	if len(lines) < 16 {
		t.Errorf("onProgress saw %d lines, want all 16", len(lines))
	}
}

// An ordinary git failure keeps git's own message so the error envelope
// names the real cause, exactly as the non-streaming path did.
func TestRunTransfer_KeepsGitsMessageOnOrdinaryFailure(t *testing.T) {
	work := t.TempDir()
	stageFakeGit(t, `echo 'fatal: repository not found' >&2`)

	out, err := runTransfer(t.Context(), work, nil, "clone", "--progress", "--", "https://github.com/cplieger/loki.git")
	if err == nil {
		t.Fatal("failing git: err = nil, want failure")
	}
	if !strings.Contains(out, "repository not found") {
		t.Errorf("out = %q, want git's own fatal message", out)
	}
}

// The clone response is an NDJSON stream: progress lines while the
// transfer runs, one final line carrying the output/error envelope.
func TestHandleClone_StreamsProgressAndAFinalEnvelope(t *testing.T) {
	prevInterval := progressInterval
	progressInterval = 0
	t.Cleanup(func() { progressInterval = prevInterval })
	work := t.TempDir()
	stageFakeGitExiting(t, `echo 'Receiving objects:  42% (21/50)' >&2
mkdir -p loki/.git`, 0)
	h := newTestHandler(t, work)

	req := httptest.NewRequest(http.MethodPost, "/api/git/clone",
		strings.NewReader(`{"url":"https://github.com/cplieger/loki.git"}`))
	rec := httptest.NewRecorder()
	h.handleClone(rec, req)

	if ct := rec.Header().Get("Content-Type"); ct != "application/x-ndjson" {
		t.Errorf("Content-Type = %q, want application/x-ndjson", ct)
	}
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("stream = %q, want at least a progress line and a final envelope", rec.Body.String())
	}
	if !strings.Contains(lines[0], `"progress"`) || !strings.Contains(lines[0], "42%") {
		t.Errorf("first line = %q, want the forwarded progress", lines[0])
	}
	last := lines[len(lines)-1]
	if !strings.Contains(last, `"output"`) {
		t.Errorf("final line = %q, want the output envelope", last)
	}
}

// A streamed progress frame carries only the percent: a remote's line, which can hold a cookie or a value whose key
// was on the line before, never reaches the browser.
func TestHandleClone_ProgressFrameScrubsPrivateHeaders(t *testing.T) {
	prevInterval := progressInterval
	progressInterval = 0
	t.Cleanup(func() { progressInterval = prevInterval })
	const secret = "pr0gr3sss3nt1n3l"
	work := t.TempDir()
	stageFakeGitExiting(t, `echo 'remote: Cookie: sid=`+secret+`' >&2
printf '"Set-Cookie": [\n  "`+secret+`"\nReceiving objects:   7%% (1/14) `+secret+`\n' >&2
mkdir -p loki/.git`, 0)
	h := newTestHandler(t, work)

	req := httptest.NewRequest(http.MethodPost, "/api/git/clone",
		strings.NewReader(`{"url":"https://github.com/cplieger/loki.git"}`))
	rec := httptest.NewRecorder()
	h.handleClone(rec, req)

	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) < 5 || lines[0] != `{"progress":""}` || lines[3] != `{"progress":"7%"}` {
		t.Errorf("stream = %q, want an empty progress frame per line without a percent, then {\"progress\":\"7%%\"}", lines)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Errorf("stream %q leaked the cookie", rec.Body.String())
	}
}

// A percent outside a progress record's own position, such as a masked query's `%25`, is not progress.
func TestProgressPercent_ReadsOnlyAProgressRecord(t *testing.T) {
	for line, want := range map[string]string{
		"Receiving objects:  42% (21/50), 1.2 MiB | 3 MiB/s": "42%",
		"remote: Counting objects: 100% (8/8), done.":        "100%",
		"Resolving deltas:   7% (1/14)":                      "7%",
		"fatal: https://host/r?token=42%25":                  "",
		"remote: see https://host/r?token=42%25 (1/2)":       "",
		"Receiving objects: 42%":                             "",
	} {
		if got := progressPercent(line); got != want {
			t.Errorf("progressPercent(%q) = %q, want %q", line, got, want)
		}
	}
}

// A clone that fails ends the stream with the error envelope, so a client
// reading the final line sees the same contract writeCmdResult provided.
func TestHandleClone_StreamEndsWithTheErrorEnvelope(t *testing.T) {
	work := t.TempDir()
	stageFakeGit(t, `echo 'fatal: repository not found' >&2`)
	h := newTestHandler(t, work)

	req := httptest.NewRequest(http.MethodPost, "/api/git/clone",
		strings.NewReader(`{"url":"https://github.com/cplieger/loki.git"}`))
	rec := httptest.NewRecorder()
	h.handleClone(rec, req)

	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, `"error"`) || !strings.Contains(last, "repository not found") {
		t.Errorf("final line = %q, want the error envelope naming git's reason", last)
	}
}

// serveFixtureRepo builds a fixture repo under work and publishes it over git's dumb HTTP protocol,
// returning the remote URL, since the clone path accepts only https and scp-style remotes.
func serveFixtureRepo(t *testing.T, work string) string {
	t.Helper()
	skipNoGit(t)
	src := filepath.Join(work, "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	initFixtureRepo(t, src)
	runGit(t, work, "clone", "--bare", "-q", "src", "srv.git")
	runGit(t, filepath.Join(work, "srv.git"), "update-server-info")
	srv := httptest.NewServer(http.FileServer(http.Dir(work)))
	t.Cleanup(srv.Close)
	return srv.URL + "/srv.git"
}

// TestClone_AdoptsAnOccupiedDestination covers the routing rather than the
// mechanism: h.clone must send an occupied destination to adoptDestination
// instead of to the plain `git clone` that refused it.
func TestClone_AdoptsAnOccupiedDestination(t *testing.T) {
	base := t.TempDir()
	remote := serveFixtureRepo(t, base)
	const name = "srv"

	workDir := filepath.Join(base, "work")
	dest := filepath.Join(workDir, name)
	if err := os.MkdirAll(filepath.Join(dest, "settings"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "settings", "lsp.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := newTestHandler(t, workDir)
	out, err := h.clone(t.Context(), remote, nil)
	if err != nil {
		t.Fatalf("clone into an occupied destination = %v, want nil\n%s", err, out)
	}
	if !IsRepo(t.Context(), dest) {
		t.Errorf("IsRepo(%q) = false, want true", dest)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "README.md")); statErr != nil {
		t.Errorf("tracked file not checked out: %v", statErr)
	}
}

// TestAdoptDestination_ClonesIntoAnOccupiedDirectory — marotte writes
// <workspace>/.kiro/settings/lsp.json when it activates code intelligence, so a
// repo NAMED .kiro meets a non-empty destination that plain `git clone` refuses.
func TestAdoptDestination_ClonesIntoAnOccupiedDirectory(t *testing.T) {
	base := t.TempDir()
	remote := serveFixtureRepo(t, base)

	dest := filepath.Join(base, "work", ".kiro")
	if err := os.MkdirAll(filepath.Join(dest, "settings"), 0o755); err != nil {
		t.Fatal(err)
	}
	lsp := filepath.Join(dest, "settings", "lsp.json")
	if err := os.WriteFile(lsp, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := adoptDestination(t.Context(), dest, remote, nil)
	if err != nil {
		t.Fatalf("adoptDestination(%q, %q) = %v, want nil\n%s", dest, remote, err, out)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "README.md")); statErr != nil {
		t.Errorf("tracked file not checked out: %v", statErr)
	}
	if !IsRepo(t.Context(), dest) {
		t.Error("IsRepo(dest) = false, want true")
	}
	got, readErr := os.ReadFile(lsp)
	if readErr != nil {
		t.Fatalf("read %s: %v", lsp, readErr)
	}
	if string(got) != "{}" {
		t.Errorf("lsp.json = %q, want %q", got, "{}")
	}
	branch, revErr := gitCmd(t.Context(), dest, "rev-parse", "--abbrev-ref", "HEAD")
	if revErr != nil {
		t.Fatalf("rev-parse --abbrev-ref HEAD: %v", revErr)
	}
	if branch != "main" {
		t.Errorf("checked-out branch = %q, want %q", branch, "main")
	}
}

// TestAdoptDestination_RefusesToOverwriteUntrackedContent pins the property
// that makes adoption acceptable at all: git's own checkout refuses a
// collision, so pre-existing content is never overwritten silently.
func TestAdoptDestination_RefusesToOverwriteUntrackedContent(t *testing.T) {
	base := t.TempDir()
	remote := serveFixtureRepo(t, base)

	dest := filepath.Join(base, "work", "repo")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(dest, "README.md")
	if err := os.WriteFile(readme, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := adoptDestination(t.Context(), dest, remote, nil)
	if err == nil {
		t.Fatalf("adoptDestination(%q, %q) = nil, want a checkout refusal\n%s", dest, remote, out)
	}
	if !strings.Contains(out, "README.md") {
		t.Errorf("output %q does not name the colliding file", out)
	}
	got, readErr := os.ReadFile(readme)
	if readErr != nil {
		t.Fatalf("read %s: %v", readme, readErr)
	}
	if string(got) != "mine\n" {
		t.Errorf("README.md = %q, want %q: adoption overwrote it", got, "mine\n")
	}
}

// --- handleCheckout ---
func TestHandleCheckout_MalformedBodyRejected(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/git/checkout", strings.NewReader("{"))
	rec := httptest.NewRecorder()
	h.handleCheckout(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
}

func TestHandleCheckout_InvalidBranchNames(t *testing.T) {
	tests := []struct {
		name, branch, wantErr string
	}{
		{"empty branch", "", "branch required"},
		{"leading dash looks like flag", "-rf", "invalid branch name"},
		{"double-dash flag", "--force", "invalid branch name"},
		{"space in name", "feature branch", "invalid branch name"},
		{"tab in name", "feature\tbranch", "invalid branch name"},
		{"newline in name", "feature\nbranch", "invalid branch name"},
		{"cr in name", "feature\rbranch", "invalid branch name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			body := `{"branch":` + strconv.Quote(tt.branch) + `}`
			req := httptest.NewRequest(http.MethodPost, "/api/git/checkout", strings.NewReader(body))
			rec := httptest.NewRecorder()
			h.handleCheckout(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("branch %q: code = %d, want 400", tt.branch, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), tt.wantErr) {
				t.Errorf("branch %q: body %q missing %q", tt.branch, rec.Body.String(), tt.wantErr)
			}
		})
	}
}

func TestHandleRemove_WorkspaceRootRejected(t *testing.T) {
	for _, repo := range []string{"", "."} {
		t.Run("repo="+repo, func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			body := `{"repo":` + strconv.Quote(repo) + `}`
			req := httptest.NewRequest(http.MethodPost, "/api/git/remove", strings.NewReader(body))
			rec := httptest.NewRecorder()
			h.handleRemove(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("repo=%q: code = %d, want 400", repo, rec.Code)
			}
		})
	}
}

func TestHandleRemove_TraversalResolvesToWorkDirAndRejected(t *testing.T) {
	workDir := t.TempDir()
	h := newTestHandler(t, workDir)
	body := `{"repo":"../other"}`
	req := httptest.NewRequest(http.MethodPost, "/api/git/remove", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.handleRemove(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "not a repository") {
		t.Errorf("body %q missing guard message", rec.Body.String())
	}
	if _, err := os.Stat(workDir); err != nil {
		t.Errorf("workDir vanished after traversal attempt: %v", err)
	}
}

// Remove deletes only a repository the workspace lists: a folder that is no repository, or one
// below the top level, is refused and stays.
func TestHandleRemove_RefusesAFolderThatIsNoListedRepository(t *testing.T) {
	workDir := t.TempDir()
	for _, p := range []string{"plain", "outer/inner/.git"} {
		if err := os.MkdirAll(filepath.Join(workDir, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h := newTestHandler(t, workDir)
	for _, repo := range []string{"plain", "outer/inner", ".git"} {
		rec := httptest.NewRecorder()
		h.handleRemove(rec, httptest.NewRequest(http.MethodPost, "/api/git/remove",
			strings.NewReader(`{"repo":`+strconv.Quote(repo)+`,"token":"x"}`)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("remove %q: code = %d, want 400 (%s)", repo, rec.Code, rec.Body.String())
		}
	}
	for _, p := range []string{"plain", "outer/inner/.git"} {
		if _, err := os.Stat(filepath.Join(workDir, p)); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}

func TestHandleCommit_EmptyMessageRejected(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/git/commit", strings.NewReader(`{"message":""}`))
	rec := httptest.NewRecorder()
	h.handleCommit(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "message required") {
		t.Errorf("body %q missing 'message required'", rec.Body.String())
	}
}

func TestHandlePRFetch_InvalidNumberRejected(t *testing.T) {
	for _, n := range []int{0, -1, -42, 1_000_000_000} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			body := `{"number":` + strconv.Itoa(n) + `}`
			req := httptest.NewRequest(http.MethodPost, "/api/git/pr-fetch", strings.NewReader(body))
			rec := httptest.NewRecorder()
			h.handlePRFetch(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("n=%d: code = %d, want 400", n, rec.Code)
			}
		})
	}
}

func TestHandlePRFetch_InvalidHeadRejected(t *testing.T) {
	cases := []string{"-rf", "--force", "feat branch", "has\ttab", "has\nnewline"}
	for _, head := range cases {
		t.Run(head, func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			body := `{"number":42,"head":` + strconv.Quote(head) + `}`
			req := httptest.NewRequest(http.MethodPost, "/api/git/pr-fetch", strings.NewReader(body))
			rec := httptest.NewRecorder()
			h.handlePRFetch(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("head=%q: code = %d, want 400", head, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "invalid head name") {
				t.Errorf("head=%q: body %q missing expected error", head, rec.Body.String())
			}
		})
	}
}

func TestHandleRepos_ListsReposSkippingDotAndNonRepos(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, ".hidden", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workDir, "plaindir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, "repoA", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/repos", nil)
	rec := httptest.NewRecorder()
	h.handleRepos(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var resp struct {
		Repos []string `json:"repos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := []string{".", ".hidden", "repoA"}
	if len(resp.Repos) != len(want) {
		t.Fatalf("repos = %v, want %v", resp.Repos, want)
	}
	for i, w := range want {
		if resp.Repos[i] != w {
			t.Errorf("repos[%d] = %q, want %q (full: %v)", i, resp.Repos[i], w, resp.Repos)
		}
	}
}

func TestHandleRepos_IncludesDotWhenWorkDirIsRepo(t *testing.T) {
	workDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(workDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/repos", nil)
	rec := httptest.NewRecorder()
	h.handleRepos(rec, req)
	var resp struct {
		Repos []string `json:"repos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Repos) != 1 || resp.Repos[0] != "." {
		t.Errorf("repos = %v, want [.]", resp.Repos)
	}
}

func skipNoGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
}

// runGit runs a git command in dir with an isolated, deterministic
// identity and config (no global/system gitconfig), failing the test on
// a non-zero exit. Shared by the fixture builders below.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// Skips the test if git isn't on PATH.
func initFixtureRepo(t *testing.T, dir string) {
	t.Helper()
	skipNoGit(t)
	runGit(t, dir, "init", "--initial-branch=main", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-q", "-m", "initial commit")
}

// commitIdentity gives dir's repository an author, for a commit the server's own git makes: that
// git reads no test environment, and a CI runner has no global identity.
func commitIdentity(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "config", "user.name", "test")
	runGit(t, dir, "config", "user.email", "test@example.com")
}

func writeCommit(t *testing.T, dir, file, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", file)
	runGit(t, dir, "commit", "-q", "-m", msg)
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

func behindRepo(t *testing.T) string {
	t.Helper()
	skipNoGit(t)
	base := t.TempDir()
	origin := filepath.Join(base, "origin")
	work := filepath.Join(base, "work")
	if err := os.Mkdir(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	initFixtureRepo(t, origin)
	runGit(t, base, "clone", "-q", origin, work)
	writeCommit(t, origin, "README.md", "second\n", "second commit")
	runGit(t, work, "fetch", "-q", "origin")
	return work
}

func TestHandleStatus_NonRepoReturnsIsRepoFalse(t *testing.T) {
	workDir := t.TempDir()
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/status", nil)
	rec := httptest.NewRecorder()
	h.handleStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var resp gitStatusResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.IsRepo {
		t.Errorf("IsRepo = true, want false for empty dir")
	}
}

func TestHandleStatusAll_EmptyWorkspaceReturnsEmptyArray(t *testing.T) {
	workDir := t.TempDir()
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/status-all", nil)
	rec := httptest.NewRecorder()
	h.handleStatusAll(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Repos []allRepoStatus `json:"repos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Repos) != 0 {
		t.Errorf("Repos = %d entries, want 0 for empty workspace", len(resp.Repos))
	}
}

func TestHandleStatusAll_CleanRepoListedOnce(t *testing.T) {
	workDir := t.TempDir()
	repoDir := filepath.Join(workDir, "myrepo")
	if err := os.Mkdir(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	initFixtureRepo(t, repoDir)
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/status-all", nil)
	rec := httptest.NewRecorder()
	h.handleStatusAll(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var resp struct {
		Repos []allRepoStatus `json:"repos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Repos) != 1 {
		t.Fatalf("Repos = %d entries, want 1 (the myrepo subdir)", len(resp.Repos))
	}
	got := resp.Repos[0]
	if got.Repo != "myrepo" {
		t.Errorf("Repo = %q, want \"myrepo\"", got.Repo)
	}
	if !got.IsRepo {
		t.Errorf("IsRepo = false, want true")
	}
	if got.HasDirty {
		t.Errorf("HasDirty = true, want false for clean fixture")
	}
}

func TestHandleStatus_CleanRepoReportsBranchAndNoFiles(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/status?quick=1", nil)
	rec := httptest.NewRecorder()
	h.handleStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp gitStatusResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !resp.IsRepo {
		t.Errorf("IsRepo = false, want true")
	}
	if resp.Branch != "main" {
		t.Errorf("Branch = %q, want %q", resp.Branch, "main")
	}
	if resp.HasDirty {
		t.Errorf("HasDirty = true, want false on clean repo")
	}
}

func TestHandleStatus_DirtyRepoReportsFiles(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/status?quick=1", nil)
	rec := httptest.NewRecorder()
	h.handleStatus(rec, req)
	var resp gitStatusResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !resp.HasDirty {
		t.Errorf("HasDirty = false, want true")
	}
	if len(resp.Files) < 2 {
		t.Errorf("Files = %+v, want >=2 entries", resp.Files)
	}
}

// TestHandleDiscard_ClearsTrackedAndUntracked: "Discard all" sends every dirty path in one request,
// so tracked and untracked files must clear together.
func TestHandleDiscard_ClearsTrackedAndUntracked(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)

	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "staged-new.txt"), []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "staged-new.txt")

	h := newTestHandler(t, dir)
	body := `{"files":["README.md","untracked.txt","staged-new.txt"],"snapshot":` + strconv.Quote(snapshotOf(t, dir)) + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/git/discard", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.handleDiscard(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("body = %q, want no error envelope", rec.Body.String())
	}

	if got, err := os.ReadFile(filepath.Join(dir, "README.md")); err != nil {
		t.Errorf("README.md after discard: %v", err)
	} else if string(got) != "hi\n" {
		t.Errorf("README.md = %q, want the committed %q restored", got, "hi\n")
	}
	if _, err := os.Stat(filepath.Join(dir, "untracked.txt")); !os.IsNotExist(err) {
		t.Errorf("untracked.txt still present after discard (stat err = %v), want removed", err)
	}
	// A staged new file has no unstaged change, so discard leaves it staged.
	if staged := runGitOut(t, dir, "diff", "--cached", "--name-only"); !strings.Contains(staged, "staged-new.txt") {
		t.Errorf("staged changes = %q, want staged-new.txt kept staged", staged)
	}
}

// A path from the status listing can hold a Unicode noncharacter, and the panel sends it back unchanged.
func TestHandleStage_APathHoldingANoncharacter(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	const name = "a\uffffb.txt"
	writeFileT(t, dir, name, "x\n")

	h := newTestHandler(t, dir)
	req := httptest.NewRequest(http.MethodPost, "/api/git/stage", strings.NewReader(`{"files":[`+strconv.Quote(name)+`]}`))
	rec := httptest.NewRecorder()
	h.handleStage(rec, req)

	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("stage %q = %d %q, want 200 with no error envelope", name, rec.Code, rec.Body.String())
	}
	if staged := runGitOut(t, dir, "-c", "core.quotePath=false", "diff", "--cached", "--name-only"); !strings.Contains(staged, name) {
		t.Errorf("staged changes = %q, want %q staged", staged, name)
	}
}

// A discard failure must name a cause: the message joins per-subcommand
// failures, so an empty subprocess output would render as a bare "<subcommand>:".
func TestHandleDiscard_FailureNamesACause(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "edited\n")
	real, ok := resolveGitBinary()
	if !ok {
		t.Skip("no git")
	}
	// A git whose checkout fails as a real one can (a file it cannot write); every other command
	// is the real git's.
	fake := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\nfor a; do [ \"$a\" = checkout ] && { echo 'error: unable to write README.md' >&2; exit 1; }; done\nexec " + real + " \"$@\"\n"
	syscall.ForkLock.RLock()
	err := os.WriteFile(fake, []byte(script), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	prev := resolveGitBinary
	resolveGitBinary = func() (string, bool) { return fake, true }
	t.Cleanup(func() { resolveGitBinary = prev })
	h := newTestHandler(t, dir)
	got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"README.md"}, "snapshot": snapshotOf(t, dir)})
	if !strings.Contains(got, subCheckout+": error: unable to write README.md") {
		t.Errorf("discard = %s, want the failure named with git's cause", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "edited\n" {
		t.Errorf("README.md = %q, want the edit kept", b)
	}
}

func TestHandleLog_RepoReturnsCommitLines(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/log", nil)
	rec := httptest.NewRecorder()
	h.handleLog(rec, req)
	var resp struct {
		Entries []string `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Entries) < 1 {
		t.Fatalf("entries = %+v, want >=1", resp.Entries)
	}
	if !strings.Contains(resp.Entries[0], "initial commit") {
		t.Errorf("first entry %q missing 'initial commit'", resp.Entries[0])
	}
}

func TestHandleBranches_RepoReturnsCurrentBranch(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/branches", nil)
	rec := httptest.NewRecorder()
	h.handleBranches(rec, req)
	var resp struct {
		Branches []struct {
			Name    string `json:"name"`
			Current bool   `json:"current"`
		} `json:"branches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var current []string
	for _, b := range resp.Branches {
		if b.Current {
			current = append(current, b.Name)
		}
	}
	if !slices.Equal(current, []string{"main"}) {
		t.Errorf("current rows = %q, want main", current)
	}
}

// The blob's exact bytes, trailing newline included: a trimmed base reads as a changed last line.
func TestHandleShow_ExistingFileAtHEADReturnsContent(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	h := newTestHandler(t, workDir)
	req := httptest.NewRequest(http.MethodGet, "/api/git/show?path=README.md", nil)
	rec := httptest.NewRecorder()
	h.handleShow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Content != "hi\n" {
		t.Errorf("content = %q, want %q", resp.Content, "hi\n")
	}
}

func TestSplitTrackedUntracked_ParsesFixture(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := readStatus(t.Context(), workDir)
	if err != nil {
		t.Fatal(err)
	}

	tracked, untracked, _ := splitTrackedUntracked(&st, []string{"README.md", "new.txt"})
	if len(tracked) != 1 || tracked[0] != "README.md" {
		t.Errorf("tracked = %v, want [README.md]", tracked)
	}
	if len(untracked) != 1 || untracked[0] != "new.txt" {
		t.Errorf("untracked = %v, want [new.txt]", untracked)
	}

	tracked, untracked, _ = splitTrackedUntracked(&st, []string{"ghost.go"})
	if len(tracked) != 0 || len(untracked) != 0 {
		t.Errorf("unknown-file: tracked=%v untracked=%v, want both empty", tracked, untracked)
	}
}

func TestIsValidGitRef(t *testing.T) {
	tests := []struct {
		ref  string
		want bool
	}{
		{"HEAD", true},
		{"main", true},
		{"origin/main", true},
		{"release/1.2", true},
		{"feature/v1.2.3", true},
		{"", false},
		{"-exec", false},
		{"--upload-pack=/tmp/x", false},
		{"has space", false},
		{"has\ttab", false},
		{"has\nnewline", false},
		{"has\rcarriage", false},
		{"has\x00nul", false},
		{"has:colon", false},
		{"has?question", false},
		{"has*asterisk", false},
		{"has[bracket", false},
		{"has\\backslash", false},
		{"HEAD~3", false},
		{"main^", false},

		{"a..b", false},
		{"foo.lock", false},
		{".foo", false},
		{"foo.", false},
		{"foo//bar", false},
		{"/foo", false},
		{"foo/", false},
		{"foo@{1}", false},
		{"refs/heads/.hidden", false},
		{"refs/heads/x.lock", false},

		{"bidi\u202eoverride", false},
		{"c1\u0085control", false},
		{"line\u2028separator", false},
		{"del\x7fbyte", false},

		{"refs/heads/main", true},
		{"9f2c1b4e6a8d0f3c5b7a9e1d2f4c6b8a0d2e4f60", true},
		{"feature/café", true},
		{"機能/ブランチ", true},
		{"v1.2.3", true},
		{"has.dots.inside", true},
		{"lockfile", true},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			if got := isValidGitRef(tt.ref); got != tt.want {
				t.Errorf("isValidGitRef(%q) = %v, want %v", tt.ref, got, tt.want)
			}
		})
	}
}

func TestRedactCredentials_LongUserInfoChain(t *testing.T) {
	in := "http://a@b@c@d@e@f@g@h@i@j@k@l@m@n@o@p@host/path"
	want := "http://host/path"
	if got := redactCredentials(in); got != want {
		t.Errorf("redactCredentials(long chain) = %q, want %q", got, want)
	}
	if got := redactCredentials(redactCredentials(in)); got != want {
		t.Errorf("redactCredentials idempotent = %q, want %q", got, want)
	}
}

func TestRedactCredentials_DeeplyChainedUserinfo(t *testing.T) {
	in := "http://a@b@c@d@e@host/path"
	want := "http://host/path"
	if got := redactCredentials(in); got != want {
		t.Errorf("redactCredentials(%q) = %q, want %q", in, got, want)
	}
}

func TestStagingHandlers_InputValidation(t *testing.T) {
	type testCase struct {
		name     string
		method   string
		endpoint string
		handler  string
		body     string
		wantBody string
		wantCode int
	}
	cases := []testCase{
		{"stage_malformed_body", http.MethodPost, "/api/git/stage", "stage", "{not", "bad request", http.StatusBadRequest},
		{"stage_absolute_path", http.MethodPost, "/api/git/stage", "stage", `{"files":["/etc/passwd"]}`, "absolute", http.StatusBadRequest},
		{"stage_traversal_path", http.MethodPost, "/api/git/stage", "stage", `{"files":["../etc/passwd"]}`, "escapes", http.StatusBadRequest},
		{"unstage_malformed_body", http.MethodPost, "/api/git/unstage", "unstage", "garbage", "", http.StatusBadRequest},
		{"unstage_traversal_path", http.MethodPost, "/api/git/unstage", "unstage", `{"files":["../../escape"]}`, "", http.StatusBadRequest},
		{"discard_malformed_body", http.MethodPost, "/api/git/discard", "discard", "not json", "files required", http.StatusBadRequest},
		{"discard_empty_files", http.MethodPost, "/api/git/discard", "discard", `{"files":[]}`, "files required", http.StatusBadRequest},
		{"discard_null_byte_in_path", http.MethodPost, "/api/git/discard", "discard", "{\"files\":[\"bad\\u0000file\"]}", "null byte", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHandler(t, t.TempDir())
			req := httptest.NewRequest(tc.method, tc.endpoint, strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			switch tc.handler {
			case "stage":
				h.handleStage(rec, req)
			case "unstage":
				h.handleUnstage(rec, req)
			case "discard":
				h.handleDiscard(rec, req)
			}
			if rec.Code != tc.wantCode {
				t.Errorf("code = %d, want %d", rec.Code, tc.wantCode)
			}
			if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("body %q missing %q", rec.Body.String(), tc.wantBody)
			}
		})
	}
}

func TestSimpleHandlers_NonPostRejected(t *testing.T) {
	tests := []struct {
		handler func(h *Handler) http.HandlerFunc
		name    string
	}{
		{func(h *Handler) http.HandlerFunc { return h.handleClone }, "clone"},
		{func(h *Handler) http.HandlerFunc { return h.handleCheckout }, "checkout"},
		{func(h *Handler) http.HandlerFunc { return h.handleRemove }, "remove"},
		{func(h *Handler) http.HandlerFunc { return h.handleCommit }, "commit"},
		{func(h *Handler) http.HandlerFunc { return h.handlePRFetch }, "pr-fetch"},
		{func(h *Handler) http.HandlerFunc { return h.handleStage }, "stage"},
		{func(h *Handler) http.HandlerFunc { return h.handleUnstage }, "unstage"},
		{func(h *Handler) http.HandlerFunc { return h.handleDiscard }, "discard"},
		{func(h *Handler) http.HandlerFunc { return h.handlePush }, "push"},
		{func(h *Handler) http.HandlerFunc { return h.handlePull }, "pull"},
		{func(h *Handler) http.HandlerFunc { return h.handleStash }, "stash"},
		{func(h *Handler) http.HandlerFunc { return h.handleStashPop }, "stash-pop"},
	}
	methods := []string{
		http.MethodGet, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions,
	}
	for _, tt := range tests {
		for _, m := range methods {
			t.Run(tt.name+"_"+m, func(t *testing.T) {
				h := newTestHandler(t, t.TempDir())
				req := httptest.NewRequest(m, "/api/git/"+tt.name, nil)
				rec := httptest.NewRecorder()
				tt.handler(h)(rec, req)
				if rec.Code != http.StatusMethodNotAllowed {
					t.Errorf("%s %s: code = %d, want 405", m, tt.name, rec.Code)
				}
			})
		}
	}
}

func TestPRRemoteHost(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"whitespace", "   ", ""},
		{"github https", "https://github.com/owner/repo.git", "github.com"},
		{"github https with port", "https://github.com:8443/owner/repo.git", "github.com"},
		{"gitlab https", "https://gitlab.example.com/o/r.git", "gitlab.example.com"},
		{"github scp", "git@github.com:owner/repo.git", "github.com"},
		{"gitea scp", "git@gitea.example.com:org/repo.git", "gitea.example.com"},
		{"scp missing user", ":host:path", ""},
		{"scp missing host", "user@:path", ""},
		{"scp ext helper rejected", "ext::foo@host:pwn", ""},
		{"scp with slash in user rejected", "user@ho/st:path", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseRemoteHost(tt.in)
			if got != tt.want {
				t.Errorf("ParseRemoteHost(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestPRRemoteHost_NeverContainsPathOrUserinfo(t *testing.T) {
	inputs := []string{
		"https://user:token@github.com/repo.git",
		"https://a@b@c@host/path",
		"git@gitlab.com:org/repo.git",
		"https://gitea.example.com:8080/o/r.git",
		"file:///etc/passwd",
		"ssh://u@h:22/p",
		"not a url",
		"",
		"/just/a/path",
	}
	for _, in := range inputs {
		got := parseRemoteHost(in)
		if got == "" {
			continue
		}
		if strings.ContainsAny(got, "/@") {
			t.Errorf("ParseRemoteHost(%q) = %q: contains / or @", in, got)
		}
	}
}

func FuzzRedactCredentials(f *testing.F) {
	seeds := []string{
		"",
		"plain error",
		"fatal: https://user:token@github.com/org/repo.git",
		"https://ghp_ABC123@github.com/org/repo.git",
		"http://a@b:c@host/path",
		"https://gitea.example/repo?access_token=secret",
		"Authorization: Bearer ghp_TOKEN123",
		`{"x-api-key":"k","authorization":"Digest d"}`,
		"Cookie: a=b\nProxy-Authorization: Basic x",
		"https://user:pwd@host/path",
		"http://a@b@c@host/",
		"git://a@b@c@host/repo",
		"?token=secret&other=ok",
		"http://a@b@c@d@e@f@g@h@i@j@k@l@m@n@o@p@host/path",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		result := redactCredentials(data)
		if twice := redactCredentials(result); twice != result {
			t.Errorf("redactCredentials not idempotent: f(%q)=%q, f(f(x))=%q", data, result, twice)
		}
		if _, rest, ok := strings.Cut(result, "://"); ok {
			if hostPart, _, hasSlash := strings.Cut(rest, "/"); hasSlash {
				if strings.Contains(hostPart, "@") {
					t.Errorf("redactCredentials(%q) = %q: userinfo '@' remains between :// and /", data, result)
				}
			}
		}
	})
}

func FuzzPRRemoteHost(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"https://github.com/owner/repo.git",
		"https://github.com:8443/owner/repo.git",
		"https://gitlab.example.com/o/r.git",
		"git@github.com:owner/repo.git",
		"git@gitea.example.com:org/repo.git",
		":host:path",
		"user@:path",
		"ext::foo@host:pwn",
		"user@ho/st:path",
		"https://user:token@github.com/repo.git",
		"https://a@b@c@host/path",
		"ssh://u@h:22/p",
		"file:///etc/passwd",
		"not a url",
		"/just/a/path",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		got := parseRemoteHost(data)
		if got == "" {
			return
		}
		for _, c := range got {
			if c == '/' || c == '@' || c == ':' {
				t.Errorf("ParseRemoteHost(%q) = %q: contains forbidden char %q", data, got, string(c))
				return
			}
			if c < 0x20 || c == 0x7f {
				t.Errorf("ParseRemoteHost(%q) = %q: contains control char %U", data, got, c)
				return
			}
		}
	})
}

func BenchmarkScrubAuth(b *testing.B) {
	clean := "fatal: repository '/home/user/repo' does not appear to be a git repository"
	singleUserinfo := "fatal: https://user:ghp_TOKEN123@github.com/org/repo.git not found"
	chained16 := "http://a@b@c@d@e@f@g@h@i@j@k@l@m@n@o@p@host/path"
	longOutput := strings.Repeat("Receiving objects: 100% (1234/1234), 512.00 KiB | 1.02 MiB/s, done.\n", 16)

	for _, tc := range []struct {
		name  string
		input string
	}{
		{"clean", clean},
		{"single_userinfo", singleUserinfo},
		{"chained_16", chained16},
		{"long_output_1KB", longOutput},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				_ = redactCredentials(tc.input)
			}
		})
	}
}

func FuzzIsValidGitRef(f *testing.F) {
	seeds := []string{
		"",
		"HEAD",
		"main",
		"refs/heads/feature",
		"-exec",
		"bad ref",
		"has\ttab",
		"has\nnewline",
		"has\x00null",
		"has:colon",
		"has?question",
		"has*star",
		"has[bracket",
		"has\\backslash",
		"has~tilde",
		"has^caret",
		"v1.2.3",
		"feature/branch-name",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		ok := isValidGitRef(data)
		if !ok {
			return
		}
		if strings.HasPrefix(data, "-") {
			t.Errorf("isValidGitRef(%q) = true, but starts with '-'", data)
		}
		if strings.ContainsAny(data, " \t\n\r\x00:?*[\\~^") {
			t.Errorf("isValidGitRef(%q) = true, but contains forbidden char", data)
		}
		if data == "" {
			t.Errorf("isValidGitRef(%q) = true, but is empty", data)
		}
		if strings.Contains(data, "..") {
			t.Errorf("isValidGitRef(%q) = true, but contains %q", data, "..")
		}
		if strings.Contains(data, "@{") {
			t.Errorf("isValidGitRef(%q) = true, but contains %q", data, "@{")
		}
		if i := strings.IndexFunc(data, textsafe.IsUnsafeSingleLine); i != -1 {
			t.Errorf("isValidGitRef(%q) = true, but holds an unsafe rune %q at %d", data, data[i], i)
		}
		for component := range strings.SplitSeq(data, "/") {
			switch {
			case component == "":
				t.Errorf("isValidGitRef(%q) = true, but has an empty component", data)
			case strings.HasPrefix(component, "."):
				t.Errorf("isValidGitRef(%q) = true, but component %q begins with a dot", data, component)
			case strings.HasSuffix(component, "."):
				t.Errorf("isValidGitRef(%q) = true, but component %q ends with a dot", data, component)
			case strings.HasSuffix(component, ".lock"):
				t.Errorf("isValidGitRef(%q) = true, but component %q ends with .lock", data, component)
			}
		}
	})
}

// TestIsValidGitRef_MatchesGitCheckRefFormat is the differential test with the real git binary as
// the oracle (`git check-ref-format refs/heads/<name>`).
func TestIsValidGitRef_MatchesGitCheckRefFormat(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not on PATH: %v", err)
	}
	names := []string{
		"HEAD", "main", "origin/main", "refs/heads/main", "release/1.2",
		"feature/v1.2.3", "v1.2.3", "has.dots.inside", "lockfile", "CON",
		"feature/café", "機能/ブランチ", "9f2c1b4e6a8d0f3c5b7a9e1d2f4c6b8a0d2e4f60",
		"", "-exec", "--upload-pack=/tmp/x", "has space", "has\ttab", "has:colon",
		"has?question", "has*asterisk", "has[bracket", "has\\backslash",
		"HEAD~3", "main^", "a..b", "foo.lock", ".foo", "foo.", "foo//bar",
		"/foo", "foo/", "foo@{1}", "refs/heads/.hidden", "refs/heads/x.lock",
		"bidi\u202eoverride", "c1\u0085control", "line\u2028separator", "del\x7fbyte",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if !isValidGitRef(name) {
				return
			}
			cmd := exec.CommandContext(t.Context(), "git", "check-ref-format", "refs/heads/"+name)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("isValidGitRef(%q) accepted a name git check-ref-format refuses: %v: %s",
					name, err, out)
			}
		})
	}
}

func FuzzSanitizeRepoPaths(f *testing.F) {
	seeds := []string{
		"a/b.txt", "./c", "d/e/f.go", "single",
		"", "..", "../etc/passwd", "a/../../x",
		"/etc/passwd", "has\x00null",
		"normal/path", "a/./b", "a//b",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		got, err := sanitizeRepoPaths([]string{data})
		if err != nil {
			return
		}
		for _, p := range got {
			if filepath.Clean(p) != p {
				t.Errorf("sanitizeRepoPaths(%q): result %q is not Clean", data, p)
			}
			if p == ".." || strings.HasPrefix(p, ".."+string(filepath.Separator)) {
				t.Errorf("sanitizeRepoPaths(%q): result %q escapes via ..", data, p)
			}
			if filepath.IsAbs(p) {
				t.Errorf("sanitizeRepoPaths(%q): result %q is absolute", data, p)
			}
			if strings.ContainsRune(p, '\x00') {
				t.Errorf("sanitizeRepoPaths(%q): result %q contains null byte", data, p)
			}
		}
	})
}

func FuzzRepoDir(f *testing.F) {
	seeds := []string{
		"", ".", "..", "../../etc/passwd", "/absolute", "/etc",
		"project", "a/b", "a/../b", "./legit", "legit/./ok",
		"legit//double", "trailing/",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		workDir := "/home/user/work"
		h := &Handler{workDir: workDir}
		got := h.repoDir(data)
		if got == workDir {
			return
		}
		rel, err := filepath.Rel(workDir, got)
		if err != nil {
			t.Errorf("repoDir(%q) = %q: not relative to workDir: %v", data, got, err)
			return
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Errorf("repoDir(%q) = %q: escapes workDir (rel=%q)", data, got, rel)
		}
	})
}

func TestHandlePush_ValidationMatrix(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantCode int
	}{
		{"empty_body_proceeds", "", http.StatusOK},
		{"malformed_json_refused", "{not-json", http.StatusBadRequest},
		{"truncated_json_refused", `{"repo":"myrepo"`, http.StatusBadRequest},
		{"unknown_member_refused", `{"repo":"myrepo","force":true}`, http.StatusBadRequest},
		{"valid_repo_proceeds", `{"repo":"myrepo"}`, http.StatusOK},
		{"traversal_repo_clamped_to_workdir", `{"repo":"../escape"}`, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workDir := t.TempDir()
			initFixtureRepo(t, workDir)
			h := newTestHandler(t, workDir)
			var req *http.Request
			if tt.body == "" {
				req = httptest.NewRequest(http.MethodPost, "/api/git/push", nil)
			} else {
				req = httptest.NewRequest(http.MethodPost, "/api/git/push", strings.NewReader(tt.body))
			}
			rec := httptest.NewRecorder()
			h.handlePush(rec, req)
			if rec.Code != tt.wantCode {
				t.Errorf("code = %d, want %d, body = %s", rec.Code, tt.wantCode, rec.Body.String())
			}
			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Errorf("response is not valid JSON: %v, body = %s", err, rec.Body.String())
			}
		})
	}
}

func FuzzCloneURLValidation(f *testing.F) {
	seeds := []string{
		"",
		"https://github.com/owner/repo.git",
		"git@github.com:owner/repo.git",
		"http://example.com/repo.git",
		"ftp://example.com/repo.git",
		"file:///etc/passwd",
		"--upload-pack=evil",
		"ssh://evil",
		"git://no-scheme-allowed",
		"HTTPS://GITHUB.COM/repo.git",
		"https%3A//github.com/repo.git",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, url string) {
		accepted := isAllowedRemoteScheme(url)
		if accepted {
			if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "git@") {
				t.Errorf("isAllowedRemoteScheme(%q) = true but doesn't start with https:// or git@", url)
			}
		}
	})
}

// Pull acts only on the tree its claim names: with no claim or a stale one it refuses and HEAD stays,
// whatever the body; with the current claim it fast-forwards.
func TestHandlePull_PullsOnlyOnTheCurrentClaim(t *testing.T) {
	workDir, repoDir := behindClone(t)
	h := newTestHandler(t, workDir)
	head := runGitOut(t, repoDir, "rev-parse", "HEAD")
	stale := snapshotOf(t, repoDir)
	writeFileT(t, repoDir, "later.txt", "x\n")
	for name, body := range map[string]map[string]any{
		"no body field":  {"repo": "work"},
		"an empty claim": {"repo": "work", "snapshot": ""},
		"a stale claim":  {"repo": "work", "snapshot": stale},
	} {
		if got := postClaim(t, h.handlePull, "/api/git/pull", body); !strings.Contains(got, codeStatusChanged) {
			t.Errorf("pull with %s: %s, want %s", name, got, codeStatusChanged)
		}
		if now := runGitOut(t, repoDir, "rev-parse", "HEAD"); now != head {
			t.Fatalf("pull with %s moved HEAD to %s", name, now)
		}
	}
	if got := postClaim(t, h.handlePull, "/api/git/pull", map[string]any{"repo": "work", "snapshot": snapshotOf(t, repoDir)}); strings.Contains(got, `"error"`) {
		t.Fatalf("pull with the current claim: %s", got)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "upstream.txt")); err != nil {
		t.Errorf("the upstream commit was not pulled: %v", err)
	}
}

// writeGitError includes the detail field only when it is non-empty.
func TestWriteGitError_DetailField(t *testing.T) {
	rec := httptest.NewRecorder()
	writeGitError(rec, kindShowFailed, "boundary-detail")
	var m map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if m["error"] != string(kindShowFailed) {
		t.Errorf("error = %q, want %q", m["error"], string(kindShowFailed))
	}
	if m["detail"] != "boundary-detail" {
		t.Errorf("detail = %q, want %q", m["detail"], "boundary-detail")
	}

	rec2 := httptest.NewRecorder()
	writeGitError(rec2, kindShowFailed, "")
	var m2 map[string]string
	if err := json.Unmarshal(rec2.Body.Bytes(), &m2); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := m2["detail"]; ok {
		t.Errorf("detail key present for empty detail; want it omitted")
	}
}

// In a real repo, `git show HEAD:<missing>` exits 128 without "not a git
// repository"; gitShowCmd classifies that as errPathNotInRef with empty
// output rather than surfacing the raw exec error.
func TestGitShowCmd_MissingPathInRealRepo(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	out, _, err := gitShowCmd(t.Context(), dir, refHEAD, "does-not-exist.txt", defaultShowMax)
	if !errors.Is(err, errPathNotInRef) {
		t.Errorf("err = %v, want ErrPathNotInRef", err)
	}
	if len(out) != 0 {
		t.Errorf("out = %q, want empty for path-not-in-ref", out)
	}
}

// A directory that is not a repository stays a repo-level failure when the process locale is one
// git translates: the not-a-repo arm reads git's English stderr, so show must run untranslated.
func TestGitShowCmd_NotARepoUnderATranslatedLocale(t *testing.T) {
	real, ok := resolveGitBinary()
	if !ok {
		t.Skip("no git")
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "plain")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", parent)
	// A git whose show answers as git's German catalog does unless LC_ALL=C is set.
	fake := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\ncase \" $* \" in *' show '*) if [ \"$LC_ALL\" != C ]; then " +
		"echo 'fatal: Kein Git-Repository (oder irgendeines der Elternverzeichnisse): .git' >&2; exit 128; fi;; esac\nexec " +
		real + " \"$@\"\n"
	syscall.ForkLock.RLock()
	err := os.WriteFile(fake, []byte(script), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	prev := resolveGitBinary
	resolveGitBinary = func() (string, bool) { return fake, true }
	t.Cleanup(func() { resolveGitBinary = prev })
	_, stderr, err := gitShowCmd(t.Context(), dir, refHEAD, "a.txt", defaultShowMax)
	if err == nil || errors.Is(err, errPathNotInRef) {
		t.Errorf("err = %v, want the not-a-repo failure, not an absent path", err)
	}
	if !strings.Contains(stderr, "not a git repository") {
		t.Errorf("stderr = %q, want git's untranslated not-a-repo line", stderr)
	}
}

// PR number 10_000_000 is the exact accepted cap: handlePRFetch passes the
// validation guard (failing only later at the remote lookup), so it must
// not be rejected as an invalid number.
func TestHandlePRFetch_NumberBoundary(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/git/pr-fetch", strings.NewReader(`{"number":10000000}`))
	rec := httptest.NewRecorder()
	h.handlePRFetch(rec, req)
	if rec.Code == http.StatusBadRequest {
		t.Errorf("code = 400 at number==10_000_000; body = %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "invalid PR number") {
		t.Errorf("boundary number rejected as invalid; body = %s", rec.Body.String())
	}
}

// handleLog resolves the log ref to origin/<branch> when the upstream
// verifies, so a work tree behind its origin still shows the origin
// commits.
func TestHandleLog_RefResolution(t *testing.T) {
	work := behindRepo(t)
	h := newTestHandler(t, work)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/git/log", nil)
	h.handleLog(rec, req)
	var resp struct {
		Entries []string `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Entries) != 2 {
		t.Fatalf("entries = %v (len %d), want 2", resp.Entries, len(resp.Entries))
	}
	if !strings.Contains(strings.Join(resp.Entries, "\n"), "second commit") {
		t.Errorf("entries %v missing 'second commit' (origin/main ref not used)", resp.Entries)
	}
}

// A warning git writes to stderr beside a successful log is not a log entry.
func TestHandleLog_AStderrWarningIsNoEntry(t *testing.T) {
	stageFakeGitExiting(t, `case "$*" in *" log "*)
	echo "warning: https://alice:U53R1NF0M4RK@github.com/org/repo.git" >&2
	echo "abc1234 first";;
esac`, 0)
	rec := httptest.NewRecorder()
	newTestHandler(t, t.TempDir()).handleLog(rec, httptest.NewRequest(http.MethodGet, "/api/git/log", nil))
	var resp struct {
		Entries []string `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !slices.Equal(resp.Entries, []string{"abc1234 first"}) {
		t.Errorf("entries = %q, want git's stdout alone", resp.Entries)
	}
}

// A warning git writes to stderr beside a successful status is not a porcelain record.
func TestReadStatus_AStderrWarningIsNotParsed(t *testing.T) {
	stageFakeGitExiting(t, `printf 'warning: unable to read attributes\n' >&2
printf '# branch.head topic\0'`, 0)
	st, err := readStatus(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("readStatus: %v", err)
	}
	if st.Branch != "topic" {
		t.Errorf("branch = %q, want topic from git's stdout", st.Branch)
	}
}

// A failed command's body carries the stderr git wrote.
func TestWriteCmdResult_AFailedPushShowsGitsStderr(t *testing.T) {
	stageFakeGit(t, `echo "Everything up-to-date"
echo "error: failed to push some refs to 'origin'" >&2
exit 1`)
	rec := httptest.NewRecorder()
	newTestHandler(t, t.TempDir()).handlePush(rec, httptest.NewRequest(http.MethodPost, "/api/git/push", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "failed to push some refs") || !strings.Contains(body, "Everything up-to-date") {
		t.Errorf("body = %s, want git's stdout and stderr", body)
	}
}

// handleLog logs a debug breadcrumb when `git remote get-url` fails (no
// origin) and stays silent when it succeeds.
func TestHandleLog_RemoteErrorLog(t *testing.T) {
	t.Run("no_origin_logs_failure", func(t *testing.T) {
		skipNoGit(t)
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		buf := captureLogs(t)
		h := newTestHandler(t, dir)
		h.handleLog(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/git/log", nil))
		if !strings.Contains(buf.String(), "git remote get-url failed during log") {
			t.Errorf("expected debug log for a failed remote get-url")
		}
	})
	t.Run("with_origin_no_failure_log", func(t *testing.T) {
		skipNoGit(t)
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		runGit(t, dir, "remote", "add", "origin", "https://example.com/x.git")
		buf := captureLogs(t)
		h := newTestHandler(t, dir)
		h.handleLog(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/git/log", nil))
		if strings.Contains(buf.String(), "git remote get-url failed during log") {
			t.Errorf("unexpected failure log when remote get-url succeeds")
		}
	})
}

// handleStatus fetches from the remote only when ?quick is absent: the
// default path attempts a fetch (logging its failure for a bogus remote);
// ?quick=1 skips it.
func TestHandleStatus_QuickControlsFetch(t *testing.T) {
	mk := func(t *testing.T) string {
		t.Helper()
		skipNoGit(t)
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		runGit(t, dir, "remote", "add", "origin", "/nonexistent-remote")
		return dir
	}

	t.Run("no_quick_fetches", func(t *testing.T) {
		dir := mk(t)
		buf := captureLogs(t)
		h := newTestHandler(t, dir)
		h.handleStatus(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/git/status", nil))
		if !strings.Contains(buf.String(), "git fetch during status failed") {
			t.Errorf("expected a fetch attempt without the quick param")
		}
	})

	t.Run("quick_skips_fetch", func(t *testing.T) {
		dir := mk(t)
		buf := captureLogs(t)
		h := newTestHandler(t, dir)
		h.handleStatus(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/git/status?quick=1", nil))
		if strings.Contains(buf.String(), "git fetch during status failed") {
			t.Errorf("unexpected fetch with the quick param")
		}
	})
}

// collectStatus populates Remote from `git remote get-url origin` when a
// remote is configured.
func TestCollectStatus_RemoteSet(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	const url = "https://example.com/x.git"
	runGit(t, dir, "remote", "add", "origin", url)
	st := collectStatus(t.Context(), dir, defaultTimeouts(), &singleflight.Group{}, false)
	if st.Remote != url {
		t.Errorf("Remote = %q, want %q", st.Remote, url)
	}
}

// collectStatus reports stash entries, which now ride the one status call's
// `# stash` header rather than a `git stash list` spawn of their own.
func TestCollectStatus_StashCount(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "stash")
	st := collectStatus(t.Context(), dir, defaultTimeouts(), &singleflight.Group{}, false)
	if st.Stashes != 1 {
		t.Errorf("Stashes = %d, want 1", st.Stashes)
	}
}

// The untracked record's lower bound: `? <path>` is 3 bytes at minimum, and a
// record with no path at all must be dropped rather than emitted as an
// empty-path row the panel would render as a nameless file.
func TestParsePorcelainV2_UntrackedLenBoundary(t *testing.T) {
	got := parsePorcelainV2([]byte("? x\x00")).Files
	if len(got) != 1 {
		t.Fatalf(`parsePorcelainV2("? x") len = %d, want 1`, len(got))
	}
	if got[0].Status != "?" || got[0].Display != "Untracked" || got[0].Path != "x" {
		t.Errorf(`entry = %+v, want {Path:"x" Status:"?" Display:"Untracked"}`, got[0])
	}
	if got := parsePorcelainV2([]byte("? \x00")).Files; len(got) != 0 {
		t.Errorf(`parsePorcelainV2("? ") = %+v, want no entries`, got)
	}
}

// discoverRepos does not emit the cap warning at exactly maxRepoEntries
// entries (the warning fires only strictly above the cap).
func TestDiscoverRepos_EntryCapBoundary(t *testing.T) {
	workDir := t.TempDir()
	for i := range maxRepoEntries {
		f := filepath.Join(workDir, fmt.Sprintf("e%05d", i))
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	buf := captureLogs(t)
	_ = discoverRepos(t.Context(), workDir)
	if strings.Contains(buf.String(), "entry count exceeds cap") {
		t.Errorf("cap warning fired at exactly maxRepoEntries")
	}
}

// sanitizeRepoPaths accepts exactly maxRepoPaths paths and rejects one
// more (maxRepoPaths itself is within the allowed count).
func TestSanitizeRepoPaths_CountBoundary(t *testing.T) {
	paths := make([]string, maxRepoPaths)
	for i := range paths {
		paths[i] = "f" + strconv.Itoa(i)
	}
	got, err := sanitizeRepoPaths(paths)
	if err != nil {
		t.Fatalf("err = %v at exactly maxRepoPaths", err)
	}
	if len(got) != maxRepoPaths {
		t.Errorf("len(got) = %d, want %d", len(got), maxRepoPaths)
	}
	if _, err := sanitizeRepoPaths(make([]string, maxRepoPaths+1)); err == nil {
		t.Errorf("expected an error for maxRepoPaths+1 paths")
	}
}

// validateFilePath's traversal rule is COMPONENT-precise
// (pathinside.HasDotDot), not a ".." substring search. This test pins
// the behaviour change that came with adopting it: a name that merely
// contains two adjacent dots is a name, and is accepted, while every
// real `..` component is still refused.
func TestValidateFilePath_DotDotIsAComponentNotASubstring(t *testing.T) {
	accepted := []string{
		"v1..v2.txt",
		"a..b/main.go",
		"..extras/x.mkv",
		"...",
		"a/./b",
	}
	for _, p := range accepted {
		t.Run("accept/"+p, func(t *testing.T) {
			if !validateFilePath(p) {
				t.Errorf("validateFilePath(%q) = false, want true (no `..` component)", p)
			}
		})
	}
	refused := []string{
		"..",
		"../x",
		"a/../b",
		"a/..",
		"a/../../etc/pw",
	}
	for _, p := range refused {
		t.Run("refuse/"+p, func(t *testing.T) {
			if validateFilePath(p) {
				t.Errorf("validateFilePath(%q) = true, want false (`..` component)", p)
			}
		})
	}
}

// validateFilePath accepts a space (0x20, the boundary) but rejects
// genuine control chars (< 0x20) and DEL (0x7f).
func TestValidateFilePath_ControlCharBoundary(t *testing.T) {
	if !validateFilePath("foo bar") {
		t.Errorf("validateFilePath(\"foo bar\") = false, want true")
	}
	if validateFilePath("foo\x1fbar") {
		t.Errorf("validateFilePath with a 0x1f control char = true, want false")
	}
	if validateFilePath("foo\x7fbar") {
		t.Errorf("validateFilePath with 0x7f (DEL) = true, want false")
	}
}

// handlePRFetch proceeds to the fetch when `git remote get-url origin`
// succeeds; an unreachable origin must surface as an error envelope, not
// a success response that echoes the origin URL back as output.
func TestHandlePRFetch_UnreachableOriginReportsError(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "remote", "add", "origin", "/nonexistent-origin-path")

	h := newTestHandler(t, dir)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/git/pr-fetch", strings.NewReader(`{"number":42}`))
	h.handlePRFetch(rec, req)

	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v; body=%s", err, rec.Body.String())
	}
	if _, isError := resp["error"]; !isError {
		t.Errorf("pr-fetch against an unreachable origin returned %v, want an error envelope", resp)
	}
	if out, ok := resp["output"]; ok {
		t.Errorf("pr-fetch returned success output %q; a successful origin lookup must not short-circuit to echoing the URL", out)
	}
}

// swappedAncestor stages the race a pinned parent exists for and returns the repo name to remove
// and the on-disk path that must survive a swapped directory component.
func swappedAncestor(t *testing.T, workDir string) (repo, victim string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(workDir, "store"), 0o750); err != nil {
		t.Fatal(err)
	}
	victim = filepath.Join(workDir, "store", "keep")
	if err := os.MkdirAll(victim, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "chats.json"), []byte("the chat store"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workDir, "x"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(workDir, "x")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("store", filepath.Join(workDir, "x")); err != nil {
		t.Fatal(err)
	}
	return "x/keep", victim
}

// TestRemoveRepoDir_RefusesASwappedAncestor is the race a lexical check cannot
// answer: it resolves the path once and the kernel re-resolves every component at
// the unlink, so a directory that was real when it was checked can be a symlink by
// the time the delete runs. Naming only the final element through a pinned parent
// is what closes it.
func TestRemoveRepoDir_RefusesASwappedAncestor(t *testing.T) {
	workDir := t.TempDir()
	repo, victim := swappedAncestor(t, workDir)
	h := &Handler{workDir: workDir}

	if err := h.removeRepoDir(h.repoDir(repo)); err == nil {
		t.Errorf("removeRepoDir through a symlinked ancestor returned nil, want a refusal")
	}
	if _, err := os.Lstat(filepath.Join(victim, "chats.json")); err != nil {
		t.Errorf("the protected tree was deleted through the symlinked ancestor: %v", err)
	}
}

// TestHandleRemove_RefusesASwappedAncestor is the same race at the handler, so the
// refusal is pinned on the route rather than only on the helper.
func TestHandleRemove_RefusesASwappedAncestor(t *testing.T) {
	workDir := t.TempDir()
	repo, victim := swappedAncestor(t, workDir)
	h := newTestHandler(t, workDir)

	req := httptest.NewRequest(http.MethodPost, "/api/git/remove",
		strings.NewReader(`{"repo":`+strconv.Quote(repo)+`}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.handleRemove(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("handleRemove status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if body := rec.Body.String(); !strings.Contains(body, "not a repository") {
		t.Errorf("handleRemove body = %q, want it to name the refusal", body)
	}
	if _, err := os.Lstat(filepath.Join(victim, "chats.json")); err != nil {
		t.Errorf("the protected tree was deleted through the symlinked ancestor: %v", err)
	}
}

// TestHandleRemove_RefusesAnEscapingAncestor stages a
// lexically clean "link/victim" whose intermediate component is a symlink OUT of
// the workspace. No `..`, not absolute, and the workspace-root guard does not
// fire, so an unlink by name deletes a tree the workspace does not contain.
func TestHandleRemove_RefusesAnEscapingAncestor(t *testing.T) {
	outside := t.TempDir()
	workDir := t.TempDir()
	victim := filepath.Join(outside, "victim")
	if err := os.MkdirAll(victim, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workDir, "link")); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, workDir)

	req := httptest.NewRequest(http.MethodPost, "/api/git/remove",
		strings.NewReader(`{"repo":"link/victim"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.handleRemove(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("handleRemove status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if body := rec.Body.String(); !strings.Contains(body, "not a repository") {
		t.Errorf("handleRemove body = %q, want it to name the refusal", body)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("remove deleted a tree outside the workspace: %v", err)
	}
}

// TestRemoveRepoDir_UnlinksASymlinkedRepo is the feature the lexical resolver
// exists for, and the reason the parent's own RemoveAll is used rather than
// filesafe.RemoveFileInRoot: a repo the user symlinked into the workspace must
// stay removable, as a LINK, without touching the tree it points at.
func TestRemoveRepoDir_UnlinksASymlinkedRepo(t *testing.T) {
	outside := t.TempDir()
	workDir := t.TempDir()
	realRepo := filepath.Join(outside, "realrepo")
	if err := os.MkdirAll(realRepo, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workDir, "repolink")
	if err := os.Symlink(realRepo, link); err != nil {
		t.Fatal(err)
	}
	h := &Handler{workDir: workDir}

	if err := h.removeRepoDir(h.repoDir("repolink")); err != nil {
		t.Fatalf("removeRepoDir(%q) = %v, want nil (a symlinked repo stays removable)", "repolink", err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("os.Lstat(%q) = %v, want the link to be gone", link, err)
	}
	if _, err := os.Stat(realRepo); err != nil {
		t.Errorf("the symlink's target was deleted with it: %v", err)
	}
}

// TestRemoveRepoDir_MissingPathIsSuccess preserves the observable outcome
// os.RemoveAll had: a path that is already gone answers success, whether it is the
// entry itself or a parent directory of it. Only the not-exist verdict maps back —
// a refused component is a failure, which the swapped-ancestor test above pins.
func TestRemoveRepoDir_MissingPathIsSuccess(t *testing.T) {
	workDir := t.TempDir()
	h := &Handler{workDir: workDir}
	for _, repo := range []string{"nope", "nope/deeper"} {
		if err := h.removeRepoDir(h.repoDir(repo)); err != nil {
			t.Errorf("removeRepoDir(%q) = %v, want nil", repo, err)
		}
	}
}

// handleLog carries the forge commit-URL prefix so the client can link each
// hash without deriving a web location itself, and carries an empty one when
// the repo has no origin — the client renders a plain hash then.
func TestHandleLog_CommitURLPrefix(t *testing.T) {
	tests := []struct {
		name   string
		origin string
		want   string
	}{
		{name: "github_origin", origin: "https://github.com/foo/bar.git", want: "https://github.com/foo/bar/commit/"},
		{name: "gitlab_origin", origin: "git@gitlab.com:foo/bar.git", want: "https://gitlab.com/foo/bar/-/commit/"},
		{name: "no_origin", origin: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			skipNoGit(t)
			dir := t.TempDir()
			initFixtureRepo(t, dir)
			if tt.origin != "" {
				runGit(t, dir, "remote", "add", "origin", tt.origin)
			}
			rec := httptest.NewRecorder()
			newTestHandler(t, dir).handleLog(rec, httptest.NewRequest(http.MethodGet, "/api/git/log", nil))
			var resp struct {
				CommitURLPrefix string `json:"commit_url_prefix"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("Setup: unmarshal handleLog body %q: %v", rec.Body.String(), err)
			}
			if resp.CommitURLPrefix != tt.want {
				t.Errorf("handleLog(origin=%q) commit_url_prefix = %q, want %q", tt.origin, resp.CommitURLPrefix, tt.want)
			}
		})
	}
}

// Two refs whose first 512 bytes agree share a capped display name; each still carries its own
// complete ref, which the picker keys its rows by and checks out.
func TestHandleBranches_LongRefsSharingADisplayPrefixKeepTheirFullRef(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	prefix := strings.Repeat("a", 200) + "/" + strings.Repeat("b", 200) + "/" + strings.Repeat("c", 200) + "/"
	runGit(t, workDir, "branch", prefix+"one")
	runGit(t, workDir, "branch", prefix+"two")
	h := newTestHandler(t, workDir)
	rec := httptest.NewRecorder()
	h.handleBranches(rec, httptest.NewRequest(http.MethodGet, "/api/git/branches", nil))
	var resp struct {
		Branches []struct {
			Name string `json:"name"`
			Ref  string `json:"ref"`
		} `json:"branches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	refs := map[string]string{}
	for _, b := range resp.Branches {
		refs[b.Ref] = b.Name
	}
	for _, want := range []string{"refs/heads/" + prefix + "one", "refs/heads/" + prefix + "two", "refs/heads/main"} {
		if _, ok := refs[want]; !ok {
			t.Errorf("no branch carries ref %.20q…%q; got %d branches", want, want[len(want)-4:], len(resp.Branches))
		}
	}
	one, two := refs["refs/heads/"+prefix+"one"], refs["refs/heads/"+prefix+"two"]
	if len(one) > 2*512 {
		t.Errorf("display name is %d bytes, want it capped", len(one))
	}
	// The person choosing sees which is which: each name ends in its own branch's tail.
	if one == two || !strings.HasSuffix(one, "one") || !strings.HasSuffix(two, "two") {
		t.Errorf("names %q and %q do not tell the two branches apart", one, two)
	}
}

// A repository directory whose name JSON cannot carry is not offered: the client would name its
// valid U+FFFD sibling instead.
func TestDiscoverRepos_ANameJSONCannotCarryIsLeftOut(t *testing.T) {
	workDir := t.TempDir()
	for _, name := range []string{"r\xff", "r\uFFFD"} {
		dir := filepath.Join(workDir, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Skipf("filesystem refuses %q: %v", name, err)
		}
		initFixtureRepo(t, dir)
	}
	var names []string
	for _, r := range discoverRepos(t.Context(), workDir) {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"r\uFFFD"}) {
		t.Errorf("repos = %q, want only r\\uFFFD", names)
	}
}

func branchRefs(t *testing.T, h *Handler) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleBranches(rec, httptest.NewRequest(http.MethodGet, "/api/git/branches", nil))
	var resp struct {
		Branches []struct {
			Ref string `json:"ref"`
		} `json:"branches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	refs := make([]string, 0, len(resp.Branches))
	for _, b := range resp.Branches {
		refs = append(refs, b.Ref)
	}
	return refs
}

// git's output is read byte for byte: a trailing no-break space on the last listed branch is part
// of its name, so two branches never share a ref.
func TestHandleBranches_ALastBranchEndingInWhitespaceKeepsItsName(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	runGit(t, workDir, "branch", "topic")
	runGit(t, workDir, "branch", "topic\u00a0")
	got := branchRefs(t, newTestHandler(t, workDir))
	want := []string{"refs/heads/main", "refs/heads/topic", "refs/heads/topic\u00a0"}
	if !slices.Equal(got, want) {
		t.Errorf("refs = %q, want %q", got, want)
	}
}

// A branch row names a branch, never a path: a branch deleted after the picker listed it fails to
// switch, and a modified file of the same name keeps its bytes.
func TestHandleCheckout_AVanishedBranchFailsAndLeavesTheSameNamedFile(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	writeCommit(t, workDir, "notes", "committed\n", "add notes")
	runGit(t, workDir, "branch", "notes")
	if err := os.WriteFile(filepath.Join(workDir, "notes"), []byte("my edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, workDir, "branch", "-D", "notes")
	h := newTestHandler(t, workDir)
	for _, branch := range []string{"notes", "refs/heads/notes"} {
		rec := httptest.NewRecorder()
		h.handleCheckout(rec, httptest.NewRequest(http.MethodPost, "/api/git/checkout",
			strings.NewReader(`{"branch":`+strconv.Quote(branch)+`}`)))
		if !strings.Contains(rec.Body.String(), "error") {
			t.Errorf("checkout of vanished %q = %d %s, want an error", branch, rec.Code, rec.Body.String())
		}
		if b, _ := os.ReadFile(filepath.Join(workDir, "notes")); string(b) != "my edit\n" {
			t.Fatalf("after %q notes = %q, want the edit kept", branch, b)
		}
	}
}

// A listed branch switches by its full ref: a local one checks it out, a remote one detaches at it.
func TestHandleCheckout_SwitchesByTheListedRef(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	runGit(t, workDir, "branch", "topic")
	runGit(t, workDir, "update-ref", "refs/remotes/origin/feature", "HEAD")
	h := newTestHandler(t, workDir)
	post := func(ref string) string {
		rec := httptest.NewRecorder()
		h.handleCheckout(rec, httptest.NewRequest(http.MethodPost, "/api/git/checkout",
			strings.NewReader(`{"branch":`+strconv.Quote(ref)+`}`)))
		return rec.Body.String()
	}
	if body := post("refs/heads/topic"); strings.Contains(body, `"error"`) {
		t.Fatalf("local switch: %s", body)
	}
	if got := strings.TrimSpace(runGitOut(t, workDir, "symbolic-ref", "--short", "HEAD")); got != "topic" {
		t.Errorf("HEAD = %q, want topic", got)
	}
	if body := post("refs/remotes/origin/feature"); strings.Contains(body, `"error"`) {
		t.Fatalf("remote switch: %s", body)
	}
	if _, err := exec.Command("git", "-C", workDir, "symbolic-ref", "-q", "HEAD").Output(); err == nil {
		t.Error("HEAD is on a branch after switching to a remote ref, want it detached")
	}
}

func runGitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

// A path that is not valid UTF-8 reaches the client as the U+FFFD spelling a valid sibling can
// hold, so its row is not listed; it still counts: the repository reads dirty, the commit counts
// it as staged, and the pull pre-flight sees it.
func TestHandleStatus_APathJSONCannotCarryIsCountedButNotListed(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	for _, name := range []string{"bad\xff", "ok.txt"} {
		if err := os.WriteFile(filepath.Join(workDir, name), []byte("x\n"), 0o644); err != nil {
			t.Skipf("filesystem refuses %q: %v", name, err)
		}
	}
	runGit(t, workDir, "add", "--", "bad\xff", "ok.txt")
	h := newTestHandler(t, workDir)
	read := func() gitStatusResp {
		rec := httptest.NewRecorder()
		h.handleStatus(rec, httptest.NewRequest(http.MethodGet, "/api/git/status?quick=1", nil))
		var resp gitStatusResp
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp
	}
	resp := read()
	var paths []string
	for _, f := range resp.Files {
		paths = append(paths, f.Path)
	}
	if !slices.Equal(paths, []string{"ok.txt"}) || resp.Unlisted == nil || *resp.Unlisted != (unlistedCounts{Paths: 1, Staged: 1, Tracked: 1}) || !resp.HasDirty {
		t.Errorf("status = files %q, unlisted %+v, dirty %v; want ok.txt, one staged tracked path, dirty",
			paths, resp.Unlisted, resp.HasDirty)
	}
	// Staged, then changed again: one path, counted once.
	writeFileT(t, workDir, "bad\xff", "again\n")
	if resp := read(); resp.Unlisted == nil || resp.Unlisted.Paths != 1 {
		t.Errorf("a path changed on both sides: unlisted %+v, want one path", resp.Unlisted)
	}

	runGit(t, workDir, "rm", "-q", "--cached", "--", "ok.txt")
	if err := os.Remove(filepath.Join(workDir, "ok.txt")); err != nil {
		t.Fatal(err)
	}
	if resp := read(); len(resp.Files) != 0 || !resp.HasDirty {
		t.Errorf("only the unlisted path dirty: files %+v dirty %v, want none listed and dirty", resp.Files, resp.HasDirty)
	}

	dirty, _, ok := worktreeState(t.Context(), workDir)
	if _, seen := dirty["bad\xff"]; !ok || !seen {
		t.Errorf("pull pre-flight dirty set = %q, want it to hold the unlisted path", dirty)
	}
}

// A ref whose short form reads as an option is refused, and never listed: the name git receives
// is checked, not only the full ref.
func TestHandleCheckout_ARefWhoseShortNameIsAnOptionIsRefused(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	runGit(t, workDir, "branch", "topic")
	writeCommit(t, workDir, "a.txt", "a\n", "ahead")
	runGit(t, workDir, "branch", "-f", "topic", "HEAD")
	runGit(t, workDir, "checkout", "-q", "HEAD~1")
	before := runGitOut(t, workDir, "rev-parse", "topic")
	runGit(t, workDir, "update-ref", "refs/heads/-Ctopic", "HEAD")
	h := newTestHandler(t, workDir)
	rec := httptest.NewRecorder()
	h.handleCheckout(rec, httptest.NewRequest(http.MethodPost, "/api/git/checkout",
		strings.NewReader(`{"branch":"refs/heads/-Ctopic"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("checkout of refs/heads/-Ctopic = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if after := runGitOut(t, workDir, "rev-parse", "topic"); after != before {
		t.Errorf("topic moved from %s to %s", before, after)
	}
	if refs := branchRefs(t, h); slices.Contains(refs, "refs/heads/-Ctopic") {
		t.Errorf("refs = %q, want refs/heads/-Ctopic left out", refs)
	}
}

// A local branch named like a remote-tracking one keeps git's own unambiguous short name.
func TestHandleBranches_ALocalBranchNamedLikeARemoteOneIsTold(t *testing.T) {
	workDir := t.TempDir()
	initFixtureRepo(t, workDir)
	runGit(t, workDir, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGit(t, workDir, "branch", "origin/main")
	rec := httptest.NewRecorder()
	newTestHandler(t, workDir).handleBranches(rec, httptest.NewRequest(http.MethodGet, "/api/git/branches", nil))
	var resp struct {
		Branches []struct {
			Name string `json:"name"`
			Ref  string `json:"ref"`
		} `json:"branches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, b := range resp.Branches {
		names[b.Ref] = b.Name
	}
	if l, r := names["refs/heads/origin/main"], names["refs/remotes/origin/main"]; l == r || l == "" || r == "" {
		t.Errorf("local %q and remote %q, want two different names", l, r)
	}
}

// snapshotOf is dir's status snapshot now, which a whole-tree action presents.
func snapshotOf(t *testing.T, dir string) string {
	t.Helper()
	st, err := readStatus(t.Context(), dir)
	if err != nil {
		t.Fatalf("readStatus: %v", err)
	}
	return st.Snapshot
}

// postClaim posts body to handler and answers the reply body.
func postClaim(t *testing.T, handle func(http.ResponseWriter, *http.Request), path string, body map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handle(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw))))
	return rec.Body.String()
}

// A commit writes only the tree the page showed: a path staged since, even one the page cannot
// list, refuses the commit and leaves HEAD where it was.
func TestHandleCommit_RefusesATreeStagedSinceItWasShown(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "ok.txt", "x\n")
	runGit(t, dir, "add", "ok.txt")
	shown := snapshotOf(t, dir)
	writeFileT(t, dir, "bad\xff", "x\n")
	runGit(t, dir, "add", "--", "bad\xff")
	commitIdentity(t, dir)
	h := newTestHandler(t, dir)
	head := runGitOut(t, dir, "rev-parse", "HEAD")
	for name, snap := range map[string]string{"stale": shown, "missing": ""} {
		got := postClaim(t, h.handleCommit, "/api/git/commit", map[string]any{"message": "m", "snapshot": snap})
		if !strings.Contains(got, codeStatusChanged) {
			t.Errorf("%s claim: %s, want %s", name, got, codeStatusChanged)
		}
	}
	if runGitOut(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("HEAD moved on a refused commit")
	}
	if got := postClaim(t, h.handleCommit, "/api/git/commit", map[string]any{"message": "m", "snapshot": snapshotOf(t, dir)}); strings.Contains(got, `"error"`) {
		t.Errorf("current claim: %s, want the commit", got)
	}
}

// Discard and stash present the snapshot too; a tree changed since it was shown is left alone.
func TestHandleDiscardAndStash_RefuseATreeChangedSinceItWasShown(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "mine\n")
	shown := snapshotOf(t, dir)
	writeFileT(t, dir, "later.txt", "x\n")
	h := newTestHandler(t, dir)
	if got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"README.md"}, "snapshot": shown}); !strings.Contains(got, codeStatusChanged) {
		t.Errorf("discard: %s, want %s", got, codeStatusChanged)
	}
	if got := postClaim(t, h.handleStash, "/api/git/stash", map[string]any{"snapshot": shown}); !strings.Contains(got, codeStatusChanged) {
		t.Errorf("stash: %s, want %s", got, codeStatusChanged)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "mine\n" {
		t.Errorf("README.md = %q, want the edit kept", b)
	}
}

// Pop takes the stash the page showed: a stash pushed since, or a claim naming none, refuses and
// leaves every stash and the worktree as they were.
func TestHandleStashPop_PopsOnlyTheStashThePageShowed(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "first\n")
	runGit(t, dir, "stash", "push", "-q")
	h := newTestHandler(t, dir)
	shown := collectStatus(t.Context(), dir, h.timeouts, &h.fetchFlight, false)
	if shown.Stash == "" || shown.Stashes != 1 {
		t.Fatalf("status = stash %q, %d stashes; want the tip of the one stash", shown.Stash, shown.Stashes)
	}
	writeFileT(t, dir, "README.md", "second\n")
	runGit(t, dir, "stash", "push", "-q")
	for name, claim := range map[string]string{"an older stash": shown.Stash, "no stash": ""} {
		if got := postClaim(t, h.handleStashPop, "/api/git/stash-pop", map[string]any{"stash": claim}); !strings.Contains(got, codeStatusChanged) {
			t.Errorf("pop claiming %s: %s, want %s", name, got, codeStatusChanged)
		}
	}
	if n := strings.Count(runGitOut(t, dir, "stash", "list"), "\n"); n != 2 {
		t.Errorf("%d stashes after the refusals, want both kept", n)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "hi\n" {
		t.Errorf("README.md = %q, want the clean tree", b)
	}
	now := collectStatus(t.Context(), dir, h.timeouts, &h.fetchFlight, false)
	if got := postClaim(t, h.handleStashPop, "/api/git/stash-pop", map[string]any{"stash": now.Stash}); strings.Contains(got, `"error"`) {
		t.Fatalf("pop claiming the newest stash: %s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "second\n" {
		t.Errorf("README.md = %q, want the newest stash applied", b)
	}
	if st := collectStatus(t.Context(), dir, h.timeouts, &h.fetchFlight, false); st.Stash != shown.Stash {
		t.Errorf("stash after the pop = %q, want the older one %q on top", st.Stash, shown.Stash)
	}
}

// A status that cannot be read never reads as a clean tree and offers no snapshot to claim.
func TestCollectStatus_AnUnreadableStatusIsNotClean(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "mine\n")
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("not an index"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, dir)
	st := collectStatus(t.Context(), dir, h.timeouts, &h.fetchFlight, false)
	if !st.Unreadable || st.Snapshot != "" {
		t.Errorf("status = unreadable %v snapshot %q, want unreadable with no snapshot", st.Unreadable, st.Snapshot)
	}
}

func writeFileT(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Skipf("write %q: %v", name, err)
	}
}

// Discard throws away a path's unstaged change only, as its confirm says: the staged half, a
// staged rename hidden from the page included, keeps its index entry and its bytes.
func TestHandleDiscard_LeavesTheStagedHalfAlone(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	// The origin's name is not valid UTF-8, so the page cannot list the rename's staged side.
	origin := "caf\xe9.txt"
	writeCommit(t, dir, origin, "same bytes\n", "add")
	runGit(t, dir, "mv", "--", origin, "plain")
	tree := runGitOut(t, dir, "write-tree")
	writeFileT(t, dir, "plain", "same bytes\nthen edited\n")
	h := newTestHandler(t, dir)
	got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"plain"}, "snapshot": snapshotOf(t, dir)})
	if strings.Contains(got, `"error"`) {
		t.Fatalf("discard: %s", got)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "plain")); err != nil || string(b) != "same bytes\n" {
		t.Errorf("plain = %q (%v), want the staged bytes", b, err)
	}
	if now := runGitOut(t, dir, "write-tree"); now != tree {
		t.Errorf("index tree = %s after the discard, want the staged rename's %s", now, tree)
	}
}

func postCheckout(t *testing.T, h *Handler, branch string) string {
	t.Helper()
	return postClaim(t, h.handleCheckout, "/api/git/checkout", map[string]any{"branch": branch})
}

// A switch never overwrites an ignored local file the target branch tracks.
func TestHandleCheckout_KeepsAnIgnoredLocalFile(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "switch", "-q", "-c", "target")
	writeCommit(t, dir, "local.env", "tracked\n", "track local.env")
	runGit(t, dir, "switch", "-q", "main")
	writeCommit(t, dir, ".gitignore", "local.env\n", "ignore local.env")
	writeFileT(t, dir, "local.env", "mine\n")
	runGit(t, dir, "update-ref", "refs/remotes/origin/target", "target")
	h := newTestHandler(t, dir)
	for _, ref := range []string{"refs/heads/target", "refs/remotes/origin/target", "origin/target"} {
		if got := postCheckout(t, h, ref); !strings.Contains(got, `"error"`) {
			t.Errorf("switch to %s: %s, want a refusal", ref, got)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "local.env")); string(b) != "mine\n" {
			t.Errorf("after %s local.env = %q, want it kept", ref, b)
		}
		if head := strings.TrimSpace(runGitOut(t, dir, "symbolic-ref", "--short", "HEAD")); head != "main" {
			t.Errorf("after %s HEAD = %q, want main", ref, head)
		}
	}
}

// A listed remote ref detaches at exactly that ref; once it is gone the switch fails, even when a
// tag spells the same name.
func TestHandleCheckout_AVanishedRemoteRefFailsDespiteASameNamedTag(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	remoteAt := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "update-ref", "refs/remotes/origin/topic", "HEAD")
	writeCommit(t, dir, "x.txt", "x\n", "later")
	tagAt := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "tag", "refs/remotes/origin/topic", tagAt)
	h := newTestHandler(t, dir)
	if got := postCheckout(t, h, "refs/remotes/origin/topic"); strings.Contains(got, `"error"`) {
		t.Fatalf("switch: %s", got)
	}
	if at := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD")); at != remoteAt {
		t.Errorf("HEAD = %s, want the remote ref's %s", at, remoteAt)
	}
	runGit(t, dir, "switch", "-q", "main")
	runGit(t, dir, "update-ref", "-d", "refs/remotes/origin/topic")
	if got := postCheckout(t, h, "refs/remotes/origin/topic"); !strings.Contains(got, `"error"`) {
		t.Errorf("switch to a vanished remote ref: %s, want a refusal", got)
	}
	if head := strings.TrimSpace(runGitOut(t, dir, "symbolic-ref", "--short", "HEAD")); head != "main" {
		t.Errorf("HEAD = %q, want main", head)
	}
}

// A client that sends the short name a branch list showed before full refs still switches: a
// local branch first, else the remote-tracking one, detached.
func TestHandleCheckout_AShortNameResolvesLocalThenRemote(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "update-ref", "refs/remotes/origin/topic", "HEAD")
	h := newTestHandler(t, dir)
	if got := postCheckout(t, h, "origin/topic"); strings.Contains(got, `"error"`) {
		t.Fatalf("switch to origin/topic: %s", got)
	}
	if _, err := exec.Command("git", "-C", dir, "symbolic-ref", "-q", "HEAD").Output(); err == nil {
		t.Error("HEAD is on a branch, want it detached at origin/topic")
	}
	runGit(t, dir, "branch", "topic", "HEAD")
	if got := postCheckout(t, h, "topic"); strings.Contains(got, `"error"`) {
		t.Fatalf("switch to topic: %s", got)
	}
	if head := strings.TrimSpace(runGitOut(t, dir, "symbolic-ref", "--short", "HEAD")); head != "topic" {
		t.Errorf("HEAD = %q, want topic", head)
	}
}

// A short name git itself lists to tell a local branch from its remote namesake (heads/origin/main,
// remotes/origin/main) switches to the ref that name stands for.
func TestHandleCheckout_AListedShortNameSwitchesToItsRef(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeCommit(t, dir, "remote.txt", "r\n", "remote side")
	remote := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "update-ref", "refs/remotes/origin/main", remote)
	runGit(t, dir, "branch", "origin/main", "HEAD~1")
	shorts := runGitOut(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/origin/main", "refs/remotes/origin/main")
	if shorts != "heads/origin/main\nremotes/origin/main\n" {
		t.Skipf("this git spells the namesakes %q", shorts)
	}
	h := newTestHandler(t, dir)
	if got := postCheckout(t, h, "heads/origin/main"); strings.Contains(got, `"error"`) {
		t.Fatalf("switch to heads/origin/main: %s", got)
	}
	if head := strings.TrimSpace(runGitOut(t, dir, "symbolic-ref", "--short", "HEAD")); head != "heads/origin/main" && head != "origin/main" {
		t.Errorf("HEAD = %q, want the local branch origin/main", head)
	}
	if got := postCheckout(t, h, "remotes/origin/main"); strings.Contains(got, `"error"`) {
		t.Fatalf("switch to remotes/origin/main: %s", got)
	}
	if now := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD")); now != remote {
		t.Errorf("HEAD = %s, want detached at the remote's %s", now, remote)
	}
}

// The branch list keeps its top-level current field, the checked-out branch's name.
func TestHandleBranches_KeepsTheTopLevelCurrent(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	rec := httptest.NewRecorder()
	newTestHandler(t, dir).handleBranches(rec, httptest.NewRequest(http.MethodGet, "/api/git/branches", nil))
	var resp struct {
		Current string `json:"current"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Current != "main" {
		t.Errorf("current = %q (%v), want main", resp.Current, err)
	}
}

// Four long refs differing in two places far apart, which no single window tells apart, still show
// four different names.
func TestLabelCollisions_EveryLabelIsUnique(t *testing.T) {
	head, mid, tail := strings.Repeat("a", 300), strings.Repeat("m", 300), strings.Repeat("z", 300)
	var branches []branchEntry
	for _, x := range []string{"1", "2"} {
		for _, y := range []string{"1", "2"} {
			short := head + x + mid + y + tail
			branches = append(branches, branchEntry{Name: clientLine(textsafe.CapBytes(short, maxRemoteURLBytes)), Ref: "refs/heads/" + short, short: short})
		}
	}
	labelCollisions(branches)
	seen := map[string]bool{}
	for _, b := range branches {
		if seen[b.Name] {
			t.Errorf("two refs share the label %q", b.Name)
		}
		seen[b.Name] = true
	}
}

// Two long refs whose names agree at both ends still show two different names.
func TestHandleBranches_LongRefsDifferingInTheMiddleAreTold(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	head := strings.Repeat("a", 200) + "/" + strings.Repeat("b", 200) + "/" + strings.Repeat("e", 150) + "/"
	tail := "/" + strings.Repeat("c", 200) + "/" + strings.Repeat("d", 200)
	runGit(t, dir, "branch", head+"one"+tail)
	runGit(t, dir, "branch", head+"two"+tail)
	rec := httptest.NewRecorder()
	newTestHandler(t, dir).handleBranches(rec, httptest.NewRequest(http.MethodGet, "/api/git/branches", nil))
	var resp struct {
		Branches []struct {
			Name string `json:"name"`
			Ref  string `json:"ref"`
		} `json:"branches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, b := range resp.Branches {
		names[b.Ref] = b.Name
	}
	one, two := names["refs/heads/"+head+"one"+tail], names["refs/heads/"+head+"two"+tail]
	if one == "" || one == two || !strings.Contains(one, "one") || !strings.Contains(two, "two") {
		t.Errorf("names do not tell the refs apart:\n%q\n%q", one, two)
	}
}

// A conflicted path has no clean index side to restore from, so Discard takes it back to HEAD.
func TestHandleDiscard_RestoresAConflictedPathToHEAD(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "switch", "-q", "-c", "other")
	writeCommit(t, dir, "README.md", "other\n", "other side")
	runGit(t, dir, "switch", "-q", "main")
	writeCommit(t, dir, "README.md", "main\n", "main side")
	cmd := exec.Command("git", "-c", "user.email=t@x", "-c", "user.name=t", "merge", "other")
	cmd.Dir = dir
	_ = cmd.Run()
	h := newTestHandler(t, dir)
	got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"README.md"}, "snapshot": snapshotOf(t, dir)})
	if strings.Contains(got, `"error"`) {
		t.Fatalf("discard: %s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "main\n" {
		t.Errorf("README.md = %q, want HEAD's", b)
	}
}

// The snapshot covers what the worktree holds: a file edited again after the page showed it moves
// the snapshot, so a Discard claiming the old one refuses and the later edit survives.
func TestHandleDiscard_RefusesAFileEditedSinceItWasShown(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "first edit\n")
	writeFileT(t, dir, "new.txt", "a\n")
	shown := snapshotOf(t, dir)
	time.Sleep(10 * time.Millisecond)
	writeFileT(t, dir, "README.md", "first edit\nsecond edit\n")
	h := newTestHandler(t, dir)
	got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"README.md"}, "snapshot": shown})
	if !strings.Contains(got, codeStatusChanged) {
		t.Errorf("discard: %s, want %s", got, codeStatusChanged)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "first edit\nsecond edit\n" {
		t.Errorf("README.md = %q, want the later edit kept", b)
	}
	shown = snapshotOf(t, dir)
	time.Sleep(10 * time.Millisecond)
	writeFileT(t, dir, "new.txt", "a\nb\n")
	if snapshotOf(t, dir) == shown {
		t.Error("appending to an untracked file kept the snapshot")
	}
	// A rewrite in place that keeps the size and puts the mtime back still moves the snapshot.
	readme := filepath.Join(dir, "README.md")
	fi, err := os.Stat(readme)
	if err != nil {
		t.Fatal(err)
	}
	shown = snapshotOf(t, dir)
	time.Sleep(20 * time.Millisecond)
	f, err := os.OpenFile(readme, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte("FIRST EDIT\nSECOND EDIT\n"), 0)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chtimes(readme, fi.ModTime(), fi.ModTime())
	}
	if err != nil {
		t.Fatal(err)
	}
	got = postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"README.md"}, "snapshot": shown})
	if !strings.Contains(got, codeStatusChanged) {
		t.Errorf("discard after a same-size rewrite with its mtime restored: %s, want %s", got, codeStatusChanged)
	}
	if b, _ := os.ReadFile(readme); string(b) != "FIRST EDIT\nSECOND EDIT\n" {
		t.Errorf("README.md = %q, want the rewrite kept", b)
	}
}

// Every kind of conflict discards: a path both sides added, one deleted on either side, or both
// modified. One that HEAD has goes back to HEAD's bytes; one HEAD lacks is removed.
func TestHandleDiscard_DiscardsEveryKindOfConflict(t *testing.T) {
	for name, tc := range map[string]struct {
		ours, theirs func(t *testing.T, dir string)
		wantHEAD     bool
	}{
		"both added": {
			ours:     func(t *testing.T, dir string) { writeCommit(t, dir, "new.txt", "ours\n", "ours") },
			theirs:   func(t *testing.T, dir string) { writeCommit(t, dir, "new.txt", "theirs\n", "theirs") },
			wantHEAD: true,
		},
		"deleted by them": {
			ours: func(t *testing.T, dir string) { writeCommit(t, dir, "new.txt", "ours\n", "ours") },
			theirs: func(t *testing.T, dir string) {
				runGit(t, dir, "rm", "-q", "new.txt")
				runGit(t, dir, "commit", "-q", "-m", "rm")
			},
			wantHEAD: true,
		},
		"deleted by us": {
			ours: func(t *testing.T, dir string) {
				runGit(t, dir, "rm", "-q", "new.txt")
				runGit(t, dir, "commit", "-q", "-m", "rm")
			},
			theirs: func(t *testing.T, dir string) { writeCommit(t, dir, "new.txt", "theirs\n", "theirs") },
		},
		// Once out of the index, the path is one our ignore rules cover.
		"deleted by us and now ignored": {
			ours: func(t *testing.T, dir string) {
				runGit(t, dir, "rm", "-q", "new.txt")
				writeCommit(t, dir, ".gitignore", "new.txt\n", "ignore")
			},
			theirs: func(t *testing.T, dir string) { writeCommit(t, dir, "new.txt", "theirs\n", "theirs") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			initFixtureRepo(t, dir)
			if name != "both added" {
				writeCommit(t, dir, "new.txt", "base\n", "base")
			}
			runGit(t, dir, "switch", "-q", "-c", "other")
			tc.theirs(t, dir)
			runGit(t, dir, "switch", "-q", "main")
			tc.ours(t, dir)
			cmd := exec.Command("git", "-c", "user.email=t@x", "-c", "user.name=t", "merge", "other")
			cmd.Dir = dir
			_ = cmd.Run()
			h := newTestHandler(t, dir)
			got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"new.txt"}, "snapshot": snapshotOf(t, dir)})
			if strings.Contains(got, `"error"`) {
				t.Fatalf("discard: %s", got)
			}
			b, err := os.ReadFile(filepath.Join(dir, "new.txt"))
			switch {
			case tc.wantHEAD && string(b) != "ours\n":
				t.Errorf("new.txt = %q (%v), want HEAD's", b, err)
			case !tc.wantHEAD && err == nil:
				t.Errorf("new.txt = %q, want it removed: HEAD has no such file", b)
			}
			if st := runGitOut(t, dir, "status", "--porcelain=v2", "--ignored"); strings.Contains(st, "new.txt") {
				t.Errorf("status still lists new.txt:\n%s", st)
			}
		})
	}
}

// A conflicted path that now holds a directory is refused before the index changes: the
// directory's files, ignored ones included, and the conflict's stages all stay.
func TestHandleDiscard_RefusesAConflictedPathHoldingADirectory(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeCommit(t, dir, ".gitignore", ".env\n", "ignore")
	writeCommit(t, dir, "build", "base\n", "base")
	runGit(t, dir, "switch", "-q", "-c", "other")
	writeCommit(t, dir, "build", "theirs\n", "theirs")
	runGit(t, dir, "switch", "-q", "main")
	runGit(t, dir, "rm", "-q", "build")
	runGit(t, dir, "commit", "-q", "-m", "rm")
	cmd := exec.Command("git", "-c", "user.email=t@x", "-c", "user.name=t", "merge", "other")
	cmd.Dir = dir
	_ = cmd.Run()
	if err := os.Remove(filepath.Join(dir, "build")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, dir, "build/.env", "secret\n")
	stages := runGitOut(t, dir, "ls-files", "-u")
	h := newTestHandler(t, dir)
	got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{"files": []string{"build"}, "snapshot": snapshotOf(t, dir)})
	if !strings.Contains(got, `"error"`) || !strings.Contains(got, "build") {
		t.Errorf("discard: %s, want a refusal naming build", got)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "build", ".env")); err != nil || string(b) != "secret\n" {
		t.Errorf("build/.env = %q %v, want it kept", b, err)
	}
	if now := runGitOut(t, dir, "ls-files", "-u"); now != stages || now == "" {
		t.Errorf("conflict stages after the refusal:\n%s\nwant\n%s", now, stages)
	}
}

// A submodule's conflict is refused: discarding it is no file write.
func TestPlanConflicted_RefusesASubmoduleConflict(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	_, refused := planConflicted(t.Context(), dir, []gitFile{{Path: "README.md", Conflicted: true, submodule: true}})
	if len(refused) == 0 || !strings.Contains(strings.Join(refused, " "), "README.md") {
		t.Errorf("planConflicted(submodule) refused %q, want a refusal naming the path", refused)
	}
}

// Whether HEAD has a path is answered only by git saying so: a failed lookup is an error, never
// "HEAD has none", which would send the path to the remove arm.
func TestHeadEntry_AFailedLookupIsAnError(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	if oid, found, err := headEntry(t.Context(), dir, "README.md"); err != nil || !found || oid == "" {
		t.Errorf("headEntry(README.md) = %q, %v, %v; want its blob", oid, found, err)
	}
	if _, found, err := headEntry(t.Context(), dir, "nope"); err != nil || found {
		t.Errorf("headEntry(nope) = %v, %v; want not found", found, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := headEntry(ctx, dir, "nope"); err == nil {
		t.Error("headEntry under a cancelled context answered no error")
	}
}

// One Discard of a both-modified, a both-added and a deleted-by-us path takes each back to HEAD
// and leaves no unmerged entry behind.
func TestHandleDiscard_DiscardsMixedConflictsInOneBatch(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeCommit(t, dir, "du.txt", "base\n", "base")
	runGit(t, dir, "switch", "-q", "-c", "other")
	writeCommit(t, dir, "README.md", "theirs\n", "theirs readme")
	writeCommit(t, dir, "aa.txt", "theirs\n", "theirs aa")
	writeCommit(t, dir, "du.txt", "theirs\n", "theirs du")
	runGit(t, dir, "switch", "-q", "main")
	writeCommit(t, dir, "README.md", "ours\n", "ours readme")
	writeCommit(t, dir, "aa.txt", "ours\n", "ours aa")
	runGit(t, dir, "rm", "-q", "du.txt")
	runGit(t, dir, "commit", "-q", "-m", "rm du")
	cmd := exec.Command("git", "-c", "user.email=t@x", "-c", "user.name=t", "merge", "other")
	cmd.Dir = dir
	_ = cmd.Run()
	h := newTestHandler(t, dir)
	got := postClaim(t, h.handleDiscard, "/api/git/discard", map[string]any{
		"files": []string{"README.md", "aa.txt", "du.txt"}, "snapshot": snapshotOf(t, dir),
	})
	if strings.Contains(got, `"error"`) {
		t.Fatalf("discard: %s", got)
	}
	for name, want := range map[string]string{"README.md": "ours\n", "aa.txt": "ours\n"} {
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s = %q, want HEAD's %q", name, b, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "du.txt")); err == nil {
		t.Error("du.txt survived: HEAD has no such file")
	}
	if st := runGitOut(t, dir, "status", "--porcelain=v2", "--ignored"); st != "" {
		t.Errorf("status after the discard:\n%s\nwant a clean tree", st)
	}
}

// A commit from the page runs the repository's hooks with git's ordinary pathspecs, so a hook that
// picks files by a glob still sees them.
func TestHandleCommit_HooksKeepGlobPathspecs(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	script := "#!/bin/sh\ngit diff --cached --name-only -- '*.go' > \"$(git rev-parse --git-dir)/hook.out\"\n"
	syscall.ForkLock.RLock()
	err := os.WriteFile(hook, []byte(script), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	writeFileT(t, dir, "a.go", "package a\n")
	runGit(t, dir, "add", "a.go")
	commitIdentity(t, dir)
	h := newTestHandler(t, dir)
	got := postClaim(t, h.handleCommit, "/api/git/commit", map[string]any{"message": "m", "snapshot": snapshotOf(t, dir)})
	if strings.Contains(got, `"error"`) {
		t.Fatalf("commit: %s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".git", "hook.out")); string(b) != "a.go\n" {
		t.Errorf("the pre-commit hook's glob saw %q, want a.go", b)
	}
}

// A pathspec setting inherited from the server's environment never widens what Discard removes:
// with case-insensitive pathspecs on, discarding a.txt leaves A.TXT, and with literal pathspecs on
// the path still names the file.
func TestHandleDiscard_IgnoresInheritedPathspecSettings(t *testing.T) {
	for _, env := range []string{"GIT_ICASE_PATHSPECS", "GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS"} {
		t.Run(env, func(t *testing.T) {
			dir := t.TempDir()
			initFixtureRepo(t, dir)
			writeFileT(t, dir, "a.txt", "mine\n")
			writeFileT(t, dir, "A.TXT", "keep\n")
			t.Setenv(env, "1")
			got := postClaim(t, newTestHandler(t, dir).handleDiscard, "/api/git/discard",
				map[string]any{"files": []string{"a.txt"}, "snapshot": snapshotOf(t, dir)})
			if strings.Contains(got, `"error"`) {
				t.Fatalf("discard: %s", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "a.txt")); err == nil {
				t.Error("a.txt survived its discard")
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "A.TXT")); string(b) != "keep\n" {
				t.Errorf("A.TXT = %q, want it kept", b)
			}
		})
	}
}

// Stage and Unstage with no path refuse: git given no pathspec acts on the whole index.
func TestStagingHandlers_RefuseAnEmptyPathList(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "staged\n")
	runGit(t, dir, "add", "README.md")
	writeFileT(t, dir, "README.md", "staged\nand more\n")
	writeFileT(t, dir, "new.txt", "untracked\n")
	index := runGitOut(t, dir, "ls-files", "-s")
	h := newTestHandler(t, dir)
	for _, route := range []struct {
		name   string
		handle func(http.ResponseWriter, *http.Request)
	}{{"stage", h.handleStage}, {"unstage", h.handleUnstage}} {
		for _, body := range []string{`{}`, `{"files":[]}`, `{"files":[""]}`} {
			rec := httptest.NewRecorder()
			route.handle(rec, httptest.NewRequest(http.MethodPost, "/api/git/"+route.name, strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s %s: code = %d, want 400 (%s)", route.name, body, rec.Code, rec.Body.String())
			}
		}
	}
	if now := runGitOut(t, dir, "ls-files", "-s"); now != index {
		t.Errorf("index after the refusals:\n%s\nwant\n%s", now, index)
	}
}

// A path is matched as itself, never as a pattern: discarding or staging a file named '*.txt'
// leaves other.txt beside it alone.
func TestStagingHandlers_MatchEachPathAsItself(t *testing.T) {
	setup := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		writeFileT(t, dir, "*.txt", "glob\n")
		writeFileT(t, dir, "other.txt", "keep\n")
		return dir
	}
	t.Run("discard untracked", func(t *testing.T) {
		dir := setup(t)
		got := postClaim(t, newTestHandler(t, dir).handleDiscard, "/api/git/discard",
			map[string]any{"files": []string{"*.txt"}, "snapshot": snapshotOf(t, dir)})
		if strings.Contains(got, `"error"`) {
			t.Fatalf("discard: %s", got)
		}
		if _, err := os.Stat(filepath.Join(dir, "*.txt")); err == nil {
			t.Error("*.txt survived its discard")
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "other.txt")); string(b) != "keep\n" {
			t.Errorf("other.txt = %q, want it kept", b)
		}
	})
	t.Run("discard deleted by us", func(t *testing.T) {
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		writeCommit(t, dir, "*.txt", "base\n", "base")
		runGit(t, dir, "switch", "-q", "-c", "other")
		writeCommit(t, dir, "*.txt", "theirs\n", "theirs")
		runGit(t, dir, "switch", "-q", "main")
		runGit(t, dir, "rm", "-q", "--", "*.txt")
		runGit(t, dir, "commit", "-q", "-m", "rm")
		cmd := exec.Command("git", "-c", "user.email=t@x", "-c", "user.name=t", "merge", "other")
		cmd.Dir = dir
		_ = cmd.Run()
		writeFileT(t, dir, "other.txt", "keep\n")
		runGit(t, dir, "add", "other.txt")
		got := postClaim(t, newTestHandler(t, dir).handleDiscard, "/api/git/discard",
			map[string]any{"files": []string{"*.txt"}, "snapshot": snapshotOf(t, dir)})
		if strings.Contains(got, `"error"`) {
			t.Fatalf("discard: %s", got)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "other.txt")); string(b) != "keep\n" {
			t.Errorf("other.txt = %q, want it kept", b)
		}
		if staged := runGitOut(t, dir, "diff", "--cached", "--name-only"); staged != "other.txt\n" {
			t.Errorf("staged %q after the discard, want other.txt still staged", staged)
		}
	})
	// A deleted '*.txt' is matched by nothing on disk, so a glob would stage other.txt instead.
	t.Run("stage", func(t *testing.T) {
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		writeCommit(t, dir, "*.txt", "glob\n", "glob")
		if err := os.Remove(filepath.Join(dir, "*.txt")); err != nil {
			t.Fatal(err)
		}
		writeFileT(t, dir, "other.txt", "keep\n")
		got := postClaim(t, newTestHandler(t, dir).handleStage, "/api/git/stage", map[string]any{"files": []string{"*.txt"}})
		if strings.Contains(got, `"error"`) {
			t.Fatalf("stage: %s", got)
		}
		if staged := runGitOut(t, dir, "diff", "--cached", "--name-status"); staged != "D\t*.txt\n" {
			t.Errorf("staged %q, want only the deletion of *.txt", staged)
		}
	})
	t.Run("unstage", func(t *testing.T) {
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		writeCommit(t, dir, "*.txt", "glob\n", "glob")
		writeCommit(t, dir, "other.txt", "keep\n", "other")
		writeFileT(t, dir, "*.txt", "glob 2\n")
		writeFileT(t, dir, "other.txt", "keep 2\n")
		runGit(t, dir, "add", "--", "other.txt")
		runGit(t, dir, "add", "--", ":(literal)*.txt")
		got := postClaim(t, newTestHandler(t, dir).handleUnstage, "/api/git/unstage", map[string]any{"files": []string{"*.txt"}})
		if strings.Contains(got, `"error"`) {
			t.Fatalf("unstage: %s", got)
		}
		if staged := runGitOut(t, dir, "diff", "--cached", "--name-only"); staged != "other.txt\n" {
			t.Errorf("staged %q, want other.txt still staged", staged)
		}
	})
}

// Unstaging both ends of a staged rename leaves no deletion in the index for the next commit.
func TestHandleUnstage_TakesAWholeRenameOut(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "mv", "README.md", "moved.md")
	got := postClaim(t, newTestHandler(t, dir).handleUnstage, "/api/git/unstage", map[string]any{"files": []string{"moved.md", "README.md"}})
	if strings.Contains(got, `"error"`) {
		t.Fatalf("unstage: %s", got)
	}
	if staged := runGitOut(t, dir, "diff", "--cached", "--name-status"); staged != "" {
		t.Errorf("index after unstaging the rename: %q, want nothing staged", staged)
	}
}
