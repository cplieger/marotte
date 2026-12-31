package filebrowse

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/filesafe/filesafetest"
	"github.com/cplieger/marotte/internal/marotte"
)

func uploadsHandler(t *testing.T) (*Handler, string) {
	t.Helper()
	backingDir := t.TempDir()
	backing, err := os.OpenRoot(backingDir)
	if err != nil {
		t.Fatal(err)
	}
	claim := filepath.Clean("/" + marotte.DefaultUploadDir)
	return &Handler{mounts: []mount{{
		root: backing,
		dir:  claim,
		name: strings.TrimPrefix(claim, "/"),
	}}}, backingDir
}

// uploadOrdered is multipartUpload with a guaranteed part ORDER, which the
// map-keyed helper cannot give. Partial-batch behaviour is only observable
// when the test controls which file fails second.
func uploadOrdered(t *testing.T, targetDir string, names []string, contents [][]byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("dir", targetDir); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		fw, err := w.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(contents[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/file/upload", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func serveUpload(t *testing.T, h *Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func uploadBody(t *testing.T, rec *httptest.ResponseRecorder) (errMsg string, uploaded []string) {
	t.Helper()
	var body struct {
		Error    string   `json:"error"`
		Uploaded []string `json:"uploaded"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return body.Error, body.Uploaded
}

// TestHandleUpload_DefaultDirIsTheUploadsMount: an upload with no "dir" lands at the uploads
// mount's root.
func TestHandleUpload_DefaultDirIsTheUploadsMount(t *testing.T) {
	h, backing := uploadsHandler(t)

	rec := serveUpload(t, h, uploadOrdered(t, "", []string{"note.txt"}, [][]byte{[]byte("hi")}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %q (a 403 points at path resolution for %q, not at the default)",
			rec.Code, rec.Body.String(), marotte.DefaultUploadDir)
	}
	got, err := os.ReadFile(filepath.Join(backing, "note.txt"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if string(got) != "hi" {
		t.Errorf("content = %q, want %q", got, "hi")
	}
}

// An explicit dir still wins: the file browser and the upload picker upload
// where the user is looking, and only the composer takes the default.
func TestHandleUpload_ExplicitDirStillWins(t *testing.T) {
	h, dir, prefix := testDir(t)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := serveUpload(t, h,
		uploadOrdered(t, prefix+"/sub", []string{"x.txt"}, [][]byte{[]byte("x")}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %q", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "sub", "x.txt")); err != nil {
		t.Errorf("explicit target not honored: %v", err)
	}
}

// TestHandleUpload_DotDirIsRefused: a "." dir, as drop and paste send it, must not resolve to the
// workspace root.
func TestHandleUpload_DotDirIsRefused(t *testing.T) {
	for _, dir := range []string{".", "/", "./", "/."} {
		t.Run(dir, func(t *testing.T) {
			h, _, _ := testDir(t)
			rec := serveUpload(t, h,
				uploadOrdered(t, dir, []string{"x.txt"}, [][]byte{[]byte("x")}))
			if rec.Code != http.StatusForbidden {
				t.Errorf("dir %q: status = %d, want 403", dir, rec.Code)
			}
		})
	}
}

// A batch that fails partway is NOT rolled back, and the response says so: the
// names that landed ride the error body so the client can report "3 of 5
// uploaded, then X failed" and still attach the three.
func TestHandleUpload_PartialBatchReportsWhatLanded(t *testing.T) {
	h, dir, prefix := testDir(t)
	rec := serveUpload(t, h, uploadOrdered(t, prefix,
		[]string{"first.txt", "..", "never.txt"},
		[][]byte{[]byte("one"), []byte("two"), []byte("three")}))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %q", rec.Code, rec.Body.String())
	}
	errMsg, uploaded := uploadBody(t, rec)
	if errMsg == "" {
		t.Error("error message is empty; the client renders it verbatim")
	}
	if len(uploaded) != 1 || uploaded[0] != "first.txt" {
		t.Errorf("uploaded = %v, want [first.txt]", uploaded)
	}
	if _, err := os.Stat(filepath.Join(dir, "first.txt")); err != nil {
		t.Errorf("first.txt should remain on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "never.txt")); !os.IsNotExist(err) {
		t.Errorf("never.txt should not exist, stat err = %v", err)
	}
}

// The uploaded key is present on a failure that wrote nothing, encoded as an
// empty array rather than null, so the client needs no null branch.
func TestHandleUpload_ErrorBodyCarriesEmptyUploadedArray(t *testing.T) {
	h, _, prefix := testDir(t)
	rec := serveUpload(t, h,
		uploadOrdered(t, prefix, []string{".."}, [][]byte{[]byte("x")}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"uploaded":[]`)) {
		t.Errorf("body = %q, want an empty uploaded array", rec.Body.String())
	}
	_, uploaded := uploadBody(t, rec)
	if uploaded == nil || len(uploaded) != 0 {
		t.Errorf("uploaded = %v, want an empty non-nil slice", uploaded)
	}
}

// A whole-batch success keeps its existing shape: the client's fallback to its
// own filenames only fires when the array is missing.
func TestHandleUpload_SuccessBodyListsEveryName(t *testing.T) {
	h, _, prefix := testDir(t)
	rec := serveUpload(t, h, uploadOrdered(t, prefix,
		[]string{"a.txt", "b.txt"}, [][]byte{[]byte("a"), []byte("b")}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %q", rec.Code, rec.Body.String())
	}
	_, uploaded := uploadBody(t, rec)
	if len(uploaded) != 2 || uploaded[0] != "a.txt" || uploaded[1] != "b.txt" {
		t.Errorf("uploaded = %v, want [a.txt b.txt]", uploaded)
	}
}

// respondUploadError is the upload path's whole mapping, and a full volume must
// reach 507 rather than the generic 500 while still reporting which files did
// land. ENOSPC cannot be induced without mounting a filesystem, so the errno is
// handed over in the shape filesafe produces (see
// TestIsOutOfSpace_MatchesThroughAtomicfileWrapping for that chain).
func TestRespondUploadError_Statuses(t *testing.T) {
	enospc := filesafetest.WriteError(filesafe.PhaseTempWrite,
		&os.PathError{Op: "write", Path: "/uploads/.atomicfile-1.tmp", Err: syscall.ENOSPC})
	edquot := filesafetest.WriteError(filesafe.PhaseTempWrite,
		&os.PathError{Op: "write", Path: "/uploads/.atomicfile-1.tmp", Err: syscall.EDQUOT})
	cases := []struct {
		name      string
		err       error
		wantCode  int
		wantError string
	}{
		{"invalid filename", errInvalidFilename, http.StatusBadRequest, "invalid filename"},
		{"per-file cap", filesafe.ErrFileTooLarge, http.StatusRequestEntityTooLarge, "upload too large"},
		{"volume full", enospc, http.StatusInsufficientStorage, errNoSpaceLeft},
		{"quota exhausted", edquot, http.StatusInsufficientStorage, errNoSpaceLeft},
		{"anything else", errors.New("disk on fire"), http.StatusInternalServerError, "upload failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			respondUploadError(rec, "/uploads", []string{"landed.txt"}, tc.err)
			if rec.Code != tc.wantCode {
				t.Errorf("respondUploadError(%v) status = %d, want %d", tc.err, rec.Code, tc.wantCode)
			}
			var body struct {
				Error    string   `json:"error"`
				Uploaded []string `json:"uploaded"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal %s: %v", rec.Body.String(), err)
			}
			if !strings.Contains(body.Error, tc.wantError) {
				t.Errorf("error = %q, want it to contain %q", body.Error, tc.wantError)
			}
			if !slices.Equal(body.Uploaded, []string{"landed.txt"}) {
				t.Errorf("uploaded = %v, want [landed.txt] (a partial batch is not rolled back)", body.Uploaded)
			}
		})
	}
}

// The upload precheck refuses the WHOLE batch, which is the property it exists
// for: the batch is not atomic, so without it a full volume leaves the earlier
// files on disk and answers "3 of 5 uploaded".
func TestHandleUpload_NoSpaceRefusesTheWholeBatchBeforeWriting(t *testing.T) {
	h, dir, prefix := testDir(t)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	stubAvailableBytes(t, 4, nil)

	req := multipartUpload(t, prefix, map[string][]byte{
		"a.txt": []byte("aaaaaaaa"),
		"b.txt": []byte("bbbbbbbb"),
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusInsufficientStorage {
		t.Fatalf("status = %d, want 507; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Error    string   `json:"error"`
		Uploaded []string `json:"uploaded"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal %s: %v", rec.Body.String(), err)
	}
	if !strings.Contains(body.Error, errNoSpaceLeft) {
		t.Errorf("error = %q, want it to contain %q", body.Error, errNoSpaceLeft)
	}
	if len(body.Uploaded) != 0 {
		t.Errorf("uploaded = %v, want none: the refusal precedes every write", body.Uploaded)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists (stat err = %v), want it absent: no file may land before the refusal", name, err)
		}
	}
}

// An unanswerable free-space probe must NOT refuse an upload that would have
// worked; the write path stays authoritative. Mirrors the copy path's posture.
func TestHandleUpload_UnknownFreeSpaceStillUploads(t *testing.T) {
	h, dir, prefix := testDir(t)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	stubAvailableBytes(t, 0, syscall.ENOSYS)

	req := multipartUpload(t, prefix, map[string][]byte{"a.txt": []byte("hi")})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if string(got) != "hi" {
		t.Errorf("content = %q, want %q", got, "hi")
	}
}

// An upload is the user's own file in their tree, so it takes the permissions an
// ordinary file created in that directory takes rather than an owner-only mode.
func TestHandleUpload_FileTakesTheDirectoryDefaults(t *testing.T) {
	h, backing := uploadsHandler(t)
	ref, err := os.Create(filepath.Join(backing, "ref.txt"))
	if err != nil {
		t.Fatal(err)
	}
	refInfo, err := ref.Stat()
	_ = ref.Close()
	if err != nil {
		t.Fatal(err)
	}
	if refInfo.Mode().Perm()&0o044 == 0 {
		t.Skipf("umask makes an ordinary file %#o; nothing distinguishes an owner-only upload", refInfo.Mode().Perm())
	}

	rec := serveUpload(t, h, uploadOrdered(t, "", []string{"note.txt"}, [][]byte{[]byte("hi")}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %q", rec.Code, rec.Body.String())
	}
	info, err := os.Stat(filepath.Join(backing, "note.txt"))
	if err != nil {
		t.Fatalf("stat uploaded file: %v", err)
	}
	if got := info.Mode().Perm(); got&0o044 == 0 {
		t.Errorf("uploaded file mode = %#o, want the group/other read bits an ordinary file here gets (%#o)", got, refInfo.Mode().Perm())
	}
}

// uploadOver sends an upload of one file "a.txt" over a real connection, its content in the pieces given with a pause
// before each, and answers the status line, "" when the server only hung up. More is announced than is sent when cut.
func uploadOver(t *testing.T, h http.HandlerFunc, pause time.Duration, cut bool, pieces ...string) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	const head = "--b\r\nContent-Disposition: form-data; name=\"files\"; filename=\"a.txt\"\r\n\r\n"
	const tail = "\r\n--b--\r\n"
	size := len(head) + len(strings.Join(pieces, "")) + len(tail)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	send := func(s string) {
		if _, err := io.WriteString(conn, s); err != nil {
			t.Fatal(err)
		}
	}
	send(fmt.Sprintf("POST / HTTP/1.1\r\nHost: x\r\nContent-Type: multipart/form-data; boundary=b\r\nContent-Length: %d\r\n\r\n%s", size, head))
	for _, p := range pieces {
		time.Sleep(pause)
		send(p)
	}
	if !cut {
		send(tail)
	}
	line, _ := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(line)
}

func TestHandleUpload_EndsOnSilenceAlone(t *testing.T) {
	t.Cleanup(func(d time.Duration) func() { return func() { uploadStall = d } }(uploadStall))
	uploadStall = 300 * time.Millisecond

	h, dir := uploadsHandler(t)
	if got := uploadOver(t, h.handleUpload, 0, true, "half"); got != "HTTP/1.1 408 Request Timeout" {
		t.Errorf("a silent upload: %q, want 408", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a silent upload left a file: %v", err)
	}

	// Four pauses of 100 ms are longer than the limit together.
	if got := uploadOver(t, h.handleUpload, 100*time.Millisecond, false, "a", "b", "c", "d"); got != "HTTP/1.1 200 OK" {
		t.Errorf("a slow upload: %q, want 200", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "abcd" {
		t.Errorf("a.txt = %q, want abcd", b)
	}
}
