package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/marotte"
)

// specWorkspace builds a workspace holding one complete spec at
// .kiro/specs/feat, one in a nested repo at myrepo/.kiro/specs/feat, and one
// directory with no markdown at .kiro/specs/empty.
func specWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, ".kiro/specs/feat/tasks.md", "- [ ] 1 one\n- [x] 2 two\n")
	writeFile(t, dir, ".kiro/specs/feat/analysis.md", "# A\n")
	writeFile(t, dir, ".kiro/specs/feat/design.md", "# D\n")
	writeFile(t, dir, ".kiro/specs/feat/bugfix.md", "# B\n")
	writeFile(t, dir, ".kiro/specs/feat/tasks.meta.json", "{}")
	writeFile(t, dir, ".kiro/specs/empty/notes.txt", "not a doc")
	writeFile(t, dir, "myrepo/.kiro/specs/feat/requirements.md", "# R\n")
	return dir
}

// specMux registers the spec route alone, without the middleware stack, so a table exercises
// the handler's own refusals.
func specMux(workDir string) http.Handler {
	s := &Server{workDir: workDir}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/specs", s.handleSpec)
	return mux
}

func getSpec(t *testing.T, h http.Handler, target string, hdr http.Header) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
	maps.Copy(req.Header, hdr)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestHandleSpec_RefusesEverythingButASpecDirectory calls the handler with each non-empty dir in
// the query; an empty or missing dir is the 400 TestHandleSpec_OnlyTheQuerySpellingResolves pins.
func TestHandleSpec_RefusesEverythingButASpecDirectory(t *testing.T) {
	s := &Server{workDir: specWorkspace(t)}
	cases := []struct {
		name string
		dir  string
	}{
		{name: "space", dir: " "},
		{name: "dotdot", dir: ".."},
		{name: "bare_name", dir: "feat"},
		{name: "dotdot_name", dir: ".kiro/specs/.."},
		{name: "unknown_root", dir: "other/.kiro/specs/feat"},
		{name: "no_markdown", dir: ".kiro/specs/empty"},
		{name: "missing_dir", dir: ".kiro/specs/missing"},
		{name: "nested_segment", dir: ".kiro/specs/feat/tasks.md"},
		{name: "double_encoded", dir: ".kiro%2Fspecs%2Ffeat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/specs?dir="+url.QueryEscape(tc.dir), http.NoBody)
			rec := httptest.NewRecorder()
			s.handleSpec(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Errorf("GET /api/specs?dir=%q status = %d, want 404 (body %q)", tc.dir, rec.Code, rec.Body.String())
			}
		})
	}
}

// TestHandleSpec_OnlyTheQuerySpellingResolves pins, through the production route table and middleware
// stack, the dir query parameter as the one spelling that reaches a spec: the directory in the path is
// no route, and an encoded "/" there is the canonical-path gate's 400.
func TestHandleSpec_OnlyTheQuerySpellingResolves(t *testing.T) {
	s := docServer(specWorkspace(t))
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(s.routes(), s.middlewareStack(baseCSPPolicy, idem)...)
	cases := []struct {
		name   string
		target string
		code   string // the error code the answer must carry, if any
		want   int
	}{
		{name: "query", target: "/api/specs?dir=.kiro%2Fspecs%2Ffeat", want: http.StatusOK},
		{name: "query_unencoded", target: "/api/specs?dir=.kiro/specs/feat", want: http.StatusOK},
		{name: "query_twice_encoded", target: "/api/specs?dir=.kiro%252Fspecs%252Ffeat", want: http.StatusNotFound},
		{name: "no_dir", target: "/api/specs", want: http.StatusBadRequest},
		{name: "empty_dir", target: "/api/specs?dir=", want: http.StatusBadRequest},
		{name: "two_dirs", target: "/api/specs?dir=.kiro%2Fspecs%2Ffeat&dir=.kiro%2Fspecs%2Ffeat", want: http.StatusBadRequest},
		{name: "malformed_query", target: "/api/specs?dir=.kiro%2Fspecs%2Ffeat&x=%zz", want: http.StatusBadRequest},
		{name: "path_encoded", target: "/api/specs/.kiro%2Fspecs%2Ffeat", code: "non_canonical_path", want: http.StatusBadRequest},
		{name: "path_unencoded", target: "/api/specs/.kiro/specs/feat", want: http.StatusNotFound},
		{name: "path_traversal", target: "/api/specs/%2e%2e/.kiro/specs/feat", want: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := getSpec(t, h, tc.target, nil)
			if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.code) {
				t.Errorf("GET %s = %d %q, want %d with code %q", tc.target, rec.Code, rec.Body.String(), tc.want, tc.code)
			}
			if tc.want == http.StatusOK && !strings.Contains(rec.Body.String(), `"dir":".kiro/specs/feat"`) {
				t.Errorf("GET %s body %q, want the feat spec", tc.target, rec.Body.String())
			}
		})
	}
}

func TestHandleSpec_ServesTheOrderedDocs(t *testing.T) {
	h := specMux(specWorkspace(t))
	rec := getSpec(t, h, "/api/specs?dir="+url.QueryEscape(".kiro/specs/feat"), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get(headerETag)
	if !strings.HasPrefix(etag, `W/"`) || !strings.HasSuffix(etag, `"`) || len(etag) != 68 {
		t.Errorf("ETag = %q, want a weak tag over a quoted hex sha256", etag)
	}
	var sp marotte.SpecDir
	if err := json.Unmarshal(rec.Body.Bytes(), &sp); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if sp.Dir != ".kiro/specs/feat" || sp.Name != "feat" {
		t.Errorf("spec = dir %q name %q, want .kiro/specs/feat and feat", sp.Dir, sp.Name)
	}
	if sp.UpdatedAt.IsZero() {
		t.Error("updated_at is zero, want the newest mtime")
	}
	want := []struct {
		file string
		role marotte.SpecDocRole
	}{
		{"bugfix.md", marotte.SpecDocRoleRequirements},
		{"design.md", marotte.SpecDocRoleDesign},
		{"tasks.md", marotte.SpecDocRoleTasks},
		{"analysis.md", marotte.SpecDocRoleOther},
	}
	if len(sp.Docs) != len(want) {
		t.Fatalf("docs = %d, want %d: %+v", len(sp.Docs), len(want), sp.Docs)
	}
	for i, w := range want {
		d := sp.Docs[i]
		if d.File != w.file || d.Role != w.role {
			t.Errorf("docs[%d] = %s/%s, want %s/%s", i, d.File, d.Role, w.file, w.role)
		}
		if d.Hash == "" || d.Content == "" {
			t.Errorf("docs[%d] %s: hash %q content %q, want both present", i, d.File, d.Hash, d.Content)
		}
	}
	tasks := sp.Docs[2]
	if len(tasks.Tasks) != 2 || tasks.Progress == nil {
		t.Errorf("tasks.md: tasks %d progress %v, want 2 tasks and a progress", len(tasks.Tasks), tasks.Progress)
	} else if tasks.Progress.Completed != 1 || tasks.Progress.Total != 2 {
		t.Errorf("tasks.md progress = %+v, want completed 1 of 2", *tasks.Progress)
	}
	if sp.Docs[0].Tasks != nil {
		t.Errorf("bugfix.md carries tasks %v, want none", sp.Docs[0].Tasks)
	}
}

func TestHandleSpec_ResolvesANestedRepoRoot(t *testing.T) {
	h := specMux(specWorkspace(t))
	rec := getSpec(t, h, "/api/specs?dir="+url.QueryEscape("myrepo/.kiro/specs/feat"), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var sp marotte.SpecDir
	if err := json.Unmarshal(rec.Body.Bytes(), &sp); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if sp.Dir != "myrepo/.kiro/specs/feat" || len(sp.Docs) != 1 || sp.Docs[0].File != "requirements.md" {
		t.Errorf("spec = %+v, want the nested repo's one requirements doc", sp)
	}
}

func TestHandleSpec_ETagRoundTripAnswers304(t *testing.T) {
	h := specMux(specWorkspace(t))
	target := "/api/specs?dir=" + url.QueryEscape(".kiro/specs/feat")
	first := getSpec(t, h, target, nil)
	if first.Code != http.StatusOK {
		t.Fatalf("first GET status = %d, want 200", first.Code)
	}
	etag := first.Header().Get(headerETag)

	second := getSpec(t, h, target, http.Header{headerIfNoneMatch: {etag}})
	if second.Code != http.StatusNotModified {
		t.Fatalf("GET with If-None-Match status = %d, want 304", second.Code)
	}
	if second.Body.Len() != 0 {
		t.Errorf("304 body = %q, want empty", second.Body.String())
	}
	if got := second.Header().Get(headerETag); got != etag {
		t.Errorf("304 ETag = %q, want %q", got, etag)
	}

	stale := getSpec(t, h, target, http.Header{headerIfNoneMatch: {`"stale"`}})
	if stale.Code != http.StatusOK {
		t.Errorf("GET with a stale If-None-Match status = %d, want 200", stale.Code)
	}
	if got := stale.Header().Get(headerETag); got != etag {
		t.Errorf("fresh ETag = %q, want %q (unchanged docs)", got, etag)
	}
}

// TestHandleSpec_RevalidatesThroughGzip is the spec view's poll as a browser sends it: the 200
// over 1 KiB comes back gzip-coded, and sending its ETag back answers 304 while nothing changed.
func TestHandleSpec_RevalidatesThroughGzip(t *testing.T) {
	dir := specWorkspace(t)
	writeFile(t, dir, ".kiro/specs/feat/design.md", strings.Repeat("# D\n\nA design line.\n", 100))
	s := &Server{workDir: dir, agent: &fakeEngine{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/specs", s.handleSpec)
	h := apiStack(t, s, mux)
	target := "/api/specs?dir=" + url.QueryEscape(".kiro/specs/feat")

	first := serveStack(h, http.MethodGet, target, "", "Accept-Encoding", "gzip")
	if first.Code != http.StatusOK {
		t.Fatalf("first GET = %d, want 200", first.Code)
	}
	gunzipped(t, first)
	etag := first.Header().Get(headerETag)
	if etag == "" {
		t.Fatal("first GET carries no ETag")
	}

	// One validator names the spec's content in either coding, so an identity cache and a gzip one
	// revalidate alike (RFC 9110 section 8.8.1).
	if got := serveStack(h, http.MethodGet, target, "").Header().Get(headerETag); got != etag {
		t.Errorf("identity GET ETag = %q, want the gzip GET's %q", got, etag)
	}

	again := serveStack(h, http.MethodGet, target, "", "Accept-Encoding", "gzip", headerIfNoneMatch, etag)
	if again.Code != http.StatusNotModified {
		t.Fatalf("GET with If-None-Match %s = %d, want 304", etag, again.Code)
	}
	// RFC 9110 section 15.4.5: a 304 carries the ETag and Vary its 200 would.
	if got := again.Header().Get(headerETag); got != etag {
		t.Errorf("304 ETag = %q, want the 200's %q", got, etag)
	}
	if got := again.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Errorf("304 Vary = %q, want it to name Accept-Encoding as the 200's does", got)
	}

	writeFile(t, dir, ".kiro/specs/feat/design.md", "# D, rewritten\n")
	moved := serveStack(h, http.MethodGet, target, "", "Accept-Encoding", "gzip", headerIfNoneMatch, etag)
	if moved.Code != http.StatusOK {
		t.Errorf("GET with the old ETag after a rewrite = %d, want 200", moved.Code)
	}
}

// TestSpecETag_MovesOnTheDocSetAndNotOnHashesAlone pins a rename and an over-size doc
// arriving or leaving (empty hashes), plus the field separator.
func TestSpecETag_MovesOnTheDocSetAndNotOnHashesAlone(t *testing.T) {
	doc := func(file, hash string) marotte.SpecDoc {
		return marotte.SpecDoc{File: file, Hash: hash}
	}
	tooLarge := func(file string) marotte.SpecDoc {
		return marotte.SpecDoc{File: file, TooLarge: true}
	}

	approved := func(phase, hash string, stale bool) map[string]marotte.SpecApproval {
		return map[string]marotte.SpecApproval{phase: {Hash: hash, Stale: stale}}
	}

	cases := []struct {
		name       string
		a, b       []marotte.SpecDoc
		appA, appB map[string]marotte.SpecApproval
	}{
		{
			name: "a doc renamed",
			a:    []marotte.SpecDoc{doc("design.md", "aa")},
			b:    []marotte.SpecDoc{doc("notes.md", "aa")},
		},
		{
			name: "an over-size doc added",
			a:    []marotte.SpecDoc{doc("design.md", "aa")},
			b:    []marotte.SpecDoc{doc("design.md", "aa"), tooLarge("huge.md")},
		},
		{
			name: "one over-size doc replaced by another",
			a:    []marotte.SpecDoc{tooLarge("huge.md")},
			b:    []marotte.SpecDoc{tooLarge("vast.md")},
		},
		{
			name: "the fields do not run together",
			a:    []marotte.SpecDoc{doc("ab", "cd")},
			b:    []marotte.SpecDoc{doc("a", "bcd")},
		},
		// An approval is part of the answer.
		{
			name: "an approval arrives",
			a:    []marotte.SpecDoc{doc("design.md", "aa")},
			b:    []marotte.SpecDoc{doc("design.md", "aa")},
			appB: approved("design", "aa", false),
		},
		{
			name: "an approval is re-recorded against a new version",
			a:    []marotte.SpecDoc{doc("design.md", "aa")},
			appA: approved("design", "old", true),
			b:    []marotte.SpecDoc{doc("design.md", "aa")},
			appB: approved("design", "aa", false),
		},
		// Stale: a doc disappearing would otherwise cancel its own change.
		{
			name: "the approved document goes away",
			a:    []marotte.SpecDoc{doc("design.md", "aa")},
			appA: approved("design", "aa", false),
			b:    nil,
			appB: approved("design", "aa", true),
		},
		{
			name: "one phase's approval moves to another",
			a:    []marotte.SpecDoc{doc("design.md", "aa")},
			appA: approved("design", "aa", false),
			b:    []marotte.SpecDoc{doc("design.md", "aa")},
			appB: approved("tasks", "aa", true),
		},
		// Re-approving moves only the timestamp.
		{
			name: "the same version is re-approved later",
			a:    []marotte.SpecDoc{doc("design.md", "aa")},
			appA: map[string]marotte.SpecApproval{"design": {Hash: "aa", At: time.Unix(1000, 0)}},
			b:    []marotte.SpecDoc{doc("design.md", "aa")},
			appB: map[string]marotte.SpecApproval{"design": {Hash: "aa", At: time.Unix(2000, 0)}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, other := specETag(tc.a, tc.appA), specETag(tc.b, tc.appB); got == other {
				t.Errorf("specETag agreed on both doc sets (%s), want a different digest", got)
			}
		})
	}

	same := []marotte.SpecDoc{doc("design.md", "aa"), tooLarge("huge.md")}
	sameApp := approved("design", "aa", false)
	if got, other := specETag(same, sameApp), specETag(same, sameApp); got != other {
		t.Errorf("specETag(%v) = %s then %s, want one digest", same, got, other)
	}
	// Several phases make random map order observable.
	several := map[string]marotte.SpecApproval{
		"requirements": {Hash: "r1"},
		"design":       {Hash: "d1"},
		"tasks":        {Hash: "t1", Stale: true},
	}
	first := specETag(same, several)
	for range 20 {
		if got := specETag(same, several); got != first {
			t.Fatalf("specETag over three approvals = %s then %s, want one digest", first, got)
		}
	}
}
