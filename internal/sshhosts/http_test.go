package sshhosts

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func newHTTPFixture(t *testing.T) (*http.ServeMux, *Service, string, *fakeRunner) {
	t.Helper()
	s, dir, fake := newScanService(t)
	mux := http.NewServeMux()
	NewHTTPHandler(s).RegisterRoutes(mux)
	return mux, s, dir, fake
}

func serve(t *testing.T, mux http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func decodeAs[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T from %q: %v", v, rec.Body.String(), err)
	}
	return v
}

// privateLines are the base64 body lines of a PEM-armoured private key file.
func privateLines(t *testing.T, path string) []string {
	t.Helper()
	var out []string
	for line := range strings.SplitSeq(readFile(t, path), "\n") {
		if line != "" && !strings.HasPrefix(line, "-----") {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s holds no key body", path)
	}
	return out
}

func TestNoAnswerCarriesPrivateKey(t *testing.T) {
	t.Parallel()
	mux, _, dir, fake := newHTTPFixture(t)
	fixture := fixtureKey(t, "")
	hostKey := newHostKey(t, "ed25519")
	scriptSSH(fake, resolvedAs("192.0.2.77", "22"), func([]string) (Output, error) { return Output{}, nil })
	scriptKeyscan(fake, "192.0.2.77", hostKey)

	secrets := privateLines(t, fixture)
	var answers []*httptest.ResponseRecorder
	step := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := serve(t, mux, method, path, body)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body.String(), want)
		}
		answers = append(answers, rec)
		return rec
	}

	gen := decodeAs[Key](t, step(http.MethodPost, "/api/ssh/keys", `{"name":"web1_ed25519"}`, http.StatusCreated))
	genDir := filepath.Join(dir, keysDirName, "web1_ed25519")
	if want := keygenFingerprint(t, filepath.Join(genDir, "id.pub")); gen.Name != "web1_ed25519" || gen.Ref != managedKeyRef("web1_ed25519") || gen.Fingerprint != want {
		t.Errorf("generated key = %+v, want web1_ed25519 with %s", gen, want)
	}
	if want := strings.TrimSpace(readFile(t, filepath.Join(genDir, "id.pub"))); gen.PublicKey != want {
		t.Errorf("public_key = %q, want the .pub line %q", gen.PublicKey, want)
	}
	secrets = append(secrets, privateLines(t, filepath.Join(genDir, "id"))...)

	imp := decodeAs[Key](t, step(http.MethodPost, "/api/ssh/keys",
		jsonBody(t, map[string]string{"name": "imported", "private_key": readFile(t, fixture)}), http.StatusCreated))
	if want := keygenFingerprint(t, fixture+".pub"); imp.Fingerprint != want {
		t.Errorf("imported fingerprint = %s, want %s", imp.Fingerprint, want)
	}
	if got, want := readFile(t, filepath.Join(dir, keysDirName, "imported", "id")), readFile(t, fixture); got != want {
		t.Error("the imported private key on disk differs from the one sent")
	}

	view := decodeAs[View](t, step(http.MethodGet, "/api/ssh", "", http.StatusOK))
	if len(view.Keys) != 2 || findHost(t, view, "atticbox").HandWritten != true {
		t.Errorf("view = %+v, want two keys and the hand-written atticbox", view)
	}

	saved := decodeAs[Save](t, step(http.MethodPost, "/api/ssh/hosts", jsonBody(t, HostInput{
		Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: managedKeyRef("web1_ed25519"), ProxyJump: "atticbox", Note: "Staging",
	}), http.StatusOK))
	if saved.Verification.State != VerificationVerified {
		t.Errorf("saved verification = %+v, want verified", saved.Verification)
	}
	if h := findHost(t, saved.View, "web1"); h.IdentityFile != dir+"/"+managedKeyRef("web1_ed25519") || h.KeyStatus != KeyUsable || h.ProxyJump != "atticbox" {
		t.Errorf("saved web1 = %+v", h)
	}

	scan := decodeAs[Scan](t, step(http.MethodPost, "/api/ssh/hosts/atticbox/scan", "", http.StatusOK))
	if scan.State != ScanNew || !slices.Equal(scan.Keys, []HostKey{hostKey.hostKey()}) {
		t.Fatalf("scan = %+v, want new with %s", scan, hostKey.fp)
	}
	pinned := decodeAs[Scan](t, step(http.MethodPost, "/api/ssh/hosts/atticbox/trust",
		jsonBody(t, map[string]any{"host_pattern": scan.HostPattern, "fingerprints": []string{hostKey.fp}}), http.StatusOK))
	if pinned.State != ScanPinned {
		t.Errorf("trust state = %q, want pinned", pinned.State)
	}
	if check := decodeAs[CheckResult](t, step(http.MethodPost, "/api/ssh/hosts/atticbox/check", jsonBody(t, map[string]string{"host_pattern": pinned.HostPattern}), http.StatusOK)); check.Code != CheckOK {
		t.Errorf("check = %+v, want ok", check)
	}

	step(http.MethodDelete, "/api/ssh/hosts/web1?revision="+findHost(t, saved.View, "web1").Revision, "", http.StatusNoContent)

	for i, rec := range answers {
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("answer %d Cache-Control = %q, want no-store", i, got)
		}
		body := rec.Body.String()
		if strings.Contains(body, "PRIVATE KEY") {
			t.Errorf("answer %d carries private key armour: %s", i, body)
		}
		for _, line := range secrets {
			if strings.Contains(body, line) {
				t.Errorf("answer %d carries a private key line", i)
			}
		}
	}
}

// fieldNames reads a 400 fields envelope, failing unless the answer is one.
func fieldNames(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d %s, want 400", rec.Code, rec.Body.String())
	}
	body := decodeAs[struct {
		Error  string `json:"error"`
		Fields []struct {
			Field string `json:"field"`
			Error string `json:"error"`
		} `json:"fields"`
	}](t, rec)
	out := map[string]string{}
	for _, f := range body.Fields {
		out[f.Field] = f.Error
	}
	if body.Error == "" || len(out) == 0 {
		t.Fatalf("body %s is not a fields envelope", rec.Body.String())
	}
	return out
}

func TestHTTPFieldErrors(t *testing.T) {
	t.Parallel()
	mux, _, _, fake := newHTTPFixture(t)

	t.Run("host", func(t *testing.T) {
		t.Parallel()
		rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts", jsonBody(t, HostInput{
			Alias: "Bad Alias", HostName: "a b", User: "-x", Port: 0, Key: "nope", ProxyJump: "ghost", Note: "x\u202e",
		}))
		got := fieldNames(t, rec)
		for _, field := range []string{"alias", "hostname", "user", "port", "key", "proxy_jump", "note"} {
			if _, ok := got[field]; !ok {
				t.Errorf("fields %v lack %s", got, field)
			}
		}
		if strings.Contains(rec.Body.String(), "Bad Alias") {
			t.Errorf("refusal echoes the refused alias: %s", rec.Body.String())
		}
	})
	t.Run("key name", func(t *testing.T) {
		t.Parallel()
		if got := fieldNames(t, serve(t, mux, http.MethodPost, "/api/ssh/keys", `{"name":"../x"}`)); got["name"] == "" {
			t.Errorf("fields = %v, want name", got)
		}
	})
	t.Run("garbage private key", func(t *testing.T) {
		t.Parallel()
		got := fieldNames(t, serve(t, mux, http.MethodPost, "/api/ssh/keys", `{"name":"junk","private_key":"not a key"}`))
		if got[fieldPrivateKey] != errPrivateKeyShape {
			t.Errorf("fields = %v, want private_key %q", got, errPrivateKeyShape)
		}
	})
	t.Run("empty private key is an import", func(t *testing.T) {
		t.Parallel()
		got := fieldNames(t, serve(t, mux, http.MethodPost, "/api/ssh/keys", `{"name":"empty","private_key":""}`))
		if got[fieldPrivateKey] == "" {
			t.Errorf("fields = %v, want private_key", got)
		}
	})
	t.Run("private key over 16 KiB", func(t *testing.T) {
		t.Parallel()
		body := jsonBody(t, map[string]string{"name": "big", "private_key": strings.Repeat("A", 20<<10)})
		if got := fieldNames(t, serve(t, mux, http.MethodPost, "/api/ssh/keys", body)); got[fieldPrivateKey] == "" {
			t.Errorf("fields = %v, want private_key", got)
		}
	})
	t.Run("fingerprints", func(t *testing.T) {
		t.Parallel()
		rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/atticbox/trust", `{"fingerprints":["SHA256:short"]}`)
		if got := fieldNames(t, rec); got["fingerprints"] == "" {
			t.Errorf("fields = %v, want fingerprints", got)
		}
	})
	if calls := fake.callsOf(binSSH); len(calls) != 0 {
		t.Errorf("a refused request ran ssh: %q", calls)
	}
}

func TestHTTPBodyRefusals(t *testing.T) {
	t.Parallel()
	mux, _, _, _ := newHTTPFixture(t)
	cases := []struct {
		name, path, body, contentType string
		want                          int
	}{
		{"keys body over 32 KiB", "/api/ssh/keys", jsonBody(t, map[string]string{"name": "big", "private_key": strings.Repeat("A", 40<<10)}), "application/json", http.StatusRequestEntityTooLarge},
		{"malformed json", "/api/ssh/hosts", `{`, "application/json", http.StatusBadRequest},
		{"trailing data", "/api/ssh/keys", `{"name":"a"}{"name":"b"}`, "application/json", http.StatusBadRequest},
		{"not json", "/api/ssh/hosts", `{}`, "text/plain", http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, c.path, strings.NewReader(c.body))
			req.Header.Set("Content-Type", c.contentType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Errorf("status = %d %s, want %d", rec.Code, rec.Body.String(), c.want)
			}
		})
	}
}

// newRefusalFixture holds the hand-written atticbox, the key k1, web1 on k1 jumping through atticbox, and web2 on
// k1 jumping through web1.
func newRefusalFixture(t *testing.T) http.Handler {
	t.Helper()
	mux, s, dir, _ := newHTTPFixture(t)
	plantKeyFiles(t, dir, "k1")
	for _, in := range []HostInput{
		{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "k1", ProxyJump: "atticbox"},
		{Alias: "web2", HostName: "10.0.0.6", User: "deploy", Port: 22, Key: "k1", ProxyJump: "web1"},
	} {
		if _, err := s.SaveHost(t.Context(), &in); err != nil {
			t.Fatalf("SaveHost %s: %v", in.Alias, err)
		}
	}
	return mux
}

func TestHTTPRefusals(t *testing.T) {
	t.Parallel()
	mux := newRefusalFixture(t)
	host := func(alias string, replace bool) string {
		in := HostInput{Alias: alias, HostName: "10.0.0.9", User: "deploy", Port: 22, Key: "k1", Replace: replace}
		if replace {
			in.Revision = anyRevision
		}
		return jsonBody(t, in)
	}
	web1Rev := findHost(t, decodeAs[View](t, serve(t, mux, http.MethodGet, "/api/ssh", "")), "web1").Revision
	cases := []struct {
		name, method, path, body string
		status                   int
		code                     Reason
		usedBy                   []string
	}{
		{"alias taken", http.MethodPost, "/api/ssh/hosts", host("web1", false), http.StatusConflict, ReasonAliasTaken, nil},
		{"hand-written alias taken", http.MethodPost, "/api/ssh/hosts", host("atticbox", false), http.StatusConflict, ReasonAliasTaken, nil},
		{"replace hand-written", http.MethodPost, "/api/ssh/hosts", host("atticbox", true), http.StatusConflict, ReasonHandWritten, nil},
		{"replace unknown", http.MethodPost, "/api/ssh/hosts", host("ghost", true), http.StatusNotFound, ReasonUnknownAlias, nil},
		{"remove hand-written", http.MethodDelete, "/api/ssh/hosts/atticbox?revision=" + anyRevision, "", http.StatusConflict, ReasonHandWritten, nil},
		{"remove unknown", http.MethodDelete, "/api/ssh/hosts/ghost?revision=" + anyRevision, "", http.StatusNotFound, ReasonUnknownAlias, nil},
		{"remove jump in use", http.MethodDelete, "/api/ssh/hosts/web1?revision=" + web1Rev, "", http.StatusConflict, ReasonJumpInUse, []string{"web2"}},
		{"key exists", http.MethodPost, "/api/ssh/keys", `{"name":"k1"}`, http.StatusConflict, ReasonKeyExists, nil},
		{"scan unknown alias", http.MethodPost, "/api/ssh/hosts/ghost/scan", "", http.StatusNotFound, ReasonUnknownAlias, nil},
		{"check unknown alias", http.MethodPost, "/api/ssh/hosts/ghost/check", `{"host_pattern":"192.0.2.77"}`, http.StatusNotFound, ReasonUnknownAlias, nil},
		{"trust unknown alias", http.MethodPost, "/api/ssh/hosts/ghost/trust", `{"host_pattern":"192.0.2.77","fingerprints":["SHA256:` + strings.Repeat("A", 43) + `"]}`, http.StatusNotFound, ReasonUnknownAlias, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rec := serve(t, mux, c.method, c.path, c.body)
			if rec.Code != c.status {
				t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
			got := decodeAs[Refusal](t, rec)
			if got.Code != c.code || got.Error == "" || !slices.Equal(got.UsedBy, c.usedBy) {
				t.Errorf("refusal = %+v, want code %s used_by %v", got, c.code, c.usedBy)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", cc)
			}
		})
	}
}

func TestHTTPRouting(t *testing.T) {
	t.Parallel()
	mux := newRefusalFixture(t)
	cases := []struct {
		name, method, path string
		status             int
		allow              string
	}{
		{"view method", http.MethodPut, "/api/ssh", http.StatusMethodNotAllowed, "GET"},
		{"keys method", http.MethodGet, "/api/ssh/keys", http.StatusMethodNotAllowed, "POST"},
		{"hosts method", http.MethodGet, "/api/ssh/hosts", http.StatusMethodNotAllowed, "POST"},
		{"host method", http.MethodGet, "/api/ssh/hosts/web1", http.StatusMethodNotAllowed, "DELETE"},
		{"op method", http.MethodGet, "/api/ssh/hosts/web1/scan", http.StatusMethodNotAllowed, "POST"},
		{"unknown op", http.MethodPost, "/api/ssh/hosts/web1/exec", http.StatusNotFound, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rec := serve(t, mux, c.method, c.path, "")
			if rec.Code != c.status || rec.Header().Get("Allow") != c.allow {
				t.Errorf("%s %s = %d Allow %q, want %d Allow %q", c.method, c.path, rec.Code, rec.Header().Get("Allow"), c.status, c.allow)
			}
		})
	}
}

func TestHTTPHostKeyRefusals(t *testing.T) {
	t.Parallel()
	k := newHostKey(t, "ed25519")
	trust := func(fp string) string {
		return jsonBody(t, map[string]any{"host_pattern": "192.0.2.77", "fingerprints": []string{fp}})
	}

	t.Run("state moved", func(t *testing.T) {
		t.Parallel()
		mux, _, dir, fake := newHTTPFixture(t)
		writeFile(t, knownHostsPath(dir), "192.0.2.77 "+k.line+"\n", 0o600)
		scriptSSH(fake, resolvedAs("192.0.2.77", "22"), nil)
		scriptKeyscan(fake, "192.0.2.77", k)
		rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/atticbox/trust", trust(k.fp))
		got := decodeAs[Refusal](t, rec)
		if rec.Code != http.StatusConflict || got.Code != ReasonStateMoved || got.Scan == nil || got.Scan.State != ScanPinned {
			t.Errorf("trust = %d %s, want 409 state_moved with the pinned scan", rec.Code, rec.Body.String())
		}
	})
	t.Run("key moved", func(t *testing.T) {
		t.Parallel()
		mux, _, dir, fake := newHTTPFixture(t)
		scriptSSH(fake, resolvedAs("192.0.2.77", "22"), nil)
		scriptKeyscan(fake, "192.0.2.77", k)
		rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/atticbox/trust", trust(newHostKey(t, "ed25519").fp))
		if got := decodeAs[Refusal](t, rec); rec.Code != http.StatusConflict || got.Code != ReasonKeyMoved {
			t.Errorf("trust = %d %s, want 409 key_moved", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(knownHostsPath(dir)); !os.IsNotExist(err) {
			t.Errorf("a refused trust wrote known_hosts: %v", err)
		}
	})
	t.Run("ssh unavailable", func(t *testing.T) {
		t.Parallel()
		mux, _, _, fake := newHTTPFixture(t)
		fake.script[binSSH] = func([]string) (Output, error) { return Output{}, errSSHUnavailable }
		rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/atticbox/check", `{"host_pattern":"192.0.2.77"}`)
		if got := decodeAs[Refusal](t, rec); rec.Code != http.StatusServiceUnavailable || got.Code != ReasonSSHUnavailable {
			t.Errorf("check = %d %s, want 503 ssh_unavailable", rec.Code, rec.Body.String())
		}
	})
	t.Run("resolve failed", func(t *testing.T) {
		t.Parallel()
		mux, _, _, fake := newHTTPFixture(t)
		fake.script[binSSH] = func([]string) (Output, error) { return Output{Exit: 255, Stderr: []byte("bad config\n")}, nil }
		rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/atticbox/scan", "")
		if got := decodeAs[Refusal](t, rec); rec.Code != http.StatusBadGateway || got.Code != ReasonResolveFailed {
			t.Errorf("scan = %d %s, want 502 resolve_failed", rec.Code, rec.Body.String())
		}
	})
}

func TestHTTPConfigUnreadableAndFailure(t *testing.T) {
	t.Parallel()
	in := jsonBody(t, HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "k1"})

	t.Run("config unreadable", func(t *testing.T) {
		t.Parallel()
		mux, _, dir, _ := newHTTPFixture(t)
		plantKeyFiles(t, dir, "k1")
		real := filepath.Join(t.TempDir(), "real-config")
		writeFile(t, real, handConfig, 0o600)
		if err := os.Remove(filepath.Join(dir, "config")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(dir, "config")); err != nil {
			t.Fatal(err)
		}
		rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts", in)
		if got := decodeAs[Refusal](t, rec); rec.Code != http.StatusConflict || got.Code != ReasonConfigUnreadable {
			t.Errorf("save = %d %s, want 409 config_unreadable", rec.Code, rec.Body.String())
		}
	})
	t.Run("keygen failure", func(t *testing.T) {
		t.Parallel()
		mux, _, dir, fake := newHTTPFixture(t)
		fake.script[binKeygen] = func([]string) (Output, error) {
			return Output{Exit: 1, Stderr: []byte("Saving key \"" + dir + "/.gen-x/k\" failed\n")}, nil
		}
		rec := serve(t, mux, http.MethodPost, "/api/ssh/keys", `{"name":"web1"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("generate = %d %s, want 500", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), dir) || strings.Contains(rec.Body.String(), "exited") {
			t.Errorf("500 body leaks the cause: %s", rec.Body.String())
		}
	})
}

func TestNoKeyDeleteRoute(t *testing.T) {
	t.Parallel()
	mux, _, dir, _ := newHTTPFixture(t)
	plantKeyFiles(t, dir, "x")
	managed := filepath.Join(dir, "marotte-keys", "y")
	if err := os.MkdirAll(managed, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(managed, "id"), "placeholder private key\n", 0o600)
	writeFile(t, filepath.Join(managed, "id.pub"), testPubLine("y"), 0o644)
	for _, name := range []string{"x", "y"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if rec := serve(t, mux, http.MethodDelete, "/api/ssh/keys/"+name, ""); rec.Code != http.StatusNotFound {
				t.Errorf("DELETE /api/ssh/keys/%s = %d, want 404", name, rec.Code)
			}
		})
	}
	t.Cleanup(func() {
		for _, p := range []string{filepath.Join(dir, "x"), filepath.Join(dir, "x.pub"), filepath.Join(managed, "id"), filepath.Join(managed, "id.pub")} {
			if _, err := os.Lstat(p); err != nil {
				t.Errorf("%s after DELETE: %v", p, err)
			}
		}
	})
}

func TestHTTPKeyPublishRefusals(t *testing.T) {
	t.Parallel()
	renameDone := func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
		if err := unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags); err != nil {
			return err
		}
		return unix.EIO
	}
	cases := []struct {
		name    string
		rename  func(int, string, int, string, uint) error
		status  int
		code    Reason
		visible string
	}{
		{"storage unsupported", func(int, string, int, string, uint) error { return unix.EXDEV }, http.StatusConflict, ReasonKeyStorageUnsupported, ""},
		{"write failed", func(int, string, int, string, uint) error { return unix.EIO }, http.StatusInternalServerError, ReasonKeyWriteFailed, ""},
		{"write uncertain", renameDone, http.StatusInternalServerError, ReasonKeyWriteUncertain, visiblePublished},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			fs := &hookFS{t: t}
			s, _, _ := newKeyService(t, Config{fs: fs})
			// Set after New so the start-up probe passes and the request reaches the publish rename.
			fs.rename = c.rename
			mux := http.NewServeMux()
			NewHTTPHandler(s).RegisterRoutes(mux)
			rec := serve(t, mux, http.MethodPost, "/api/ssh/keys", `{"name":"web1"}`)
			if rec.Code != c.status {
				t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
			got := decodeAs[Refusal](t, rec)
			if got.Code != c.code || got.Visible != c.visible || got.Error == "" {
				t.Errorf("refusal = %+v, want code %s visible %q", got, c.code, c.visible)
			}
			if strings.Contains(rec.Body.String(), "/") && c.code != ReasonKeyStorageUnsupported {
				t.Errorf("refusal %s names a path", rec.Body.String())
			}
		})
	}
}

func TestOff_EveryRouteSaysWhy(t *testing.T) {
	mux := http.NewServeMux()
	Off{Err: &dirError{Reason: ReasonDirRemote, Detail: "~/.ssh is on a network filesystem (nfs)"}}.RegisterRoutes(mux)
	for _, target := range []string{"GET /api/ssh", "POST /api/ssh/keys", "POST /api/ssh/hosts", "DELETE /api/ssh/hosts/web1", "POST /api/ssh/hosts/web1/scan"} {
		method, path, _ := strings.Cut(target, " ")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, http.NoBody))
		want := Refusal{Code: "ssh_off", Error: "SSH hosts are off: ~/.ssh is on a network filesystem (nfs). marotte looks again when it starts."}
		if got := decodeAs[Refusal](t, rec); rec.Code != http.StatusServiceUnavailable || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %d %+v, want 503 %+v", target, rec.Code, got, want)
		}
	}
}
