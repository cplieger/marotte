package sshhosts

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestPublishManagedThroughTx pins Save step 3: marotte.conf is staged and synced in tx/<id>, published with one
// rename into config.d, then config.d is synced; config.d made by the first Save is synced into Dir before the
// rename, and no tx entry is left.
func TestPublishManagedThroughTx(t *testing.T) {
	t.Parallel()
	fs := &orderFS{t: t}
	s, dir := newTestService(t, Config{fs: fs})
	plantKeyFiles(t, dir, "web1_ed25519")
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, alias := range []string{"web1", "web2"} {
		fs.log = nil
		in := web1()
		in.Alias = alias
		if _, err := s.SaveHost(t.Context(), in); err != nil {
			t.Fatalf("SaveHost %s: %v", alias, err)
		}
		rename := -1
		var staged string
		for j, e := range fs.log {
			if p, ok := strings.CutPrefix(e, "rename "); ok && strings.HasSuffix(p, "/"+txManagedNew) {
				rename, staged = j, p
			}
		}
		if rename < 0 || !strings.HasPrefix(staged, filepath.Join(real, privDirName, privTx)+"/") {
			t.Fatalf("save %d: no rename of a tx/<id>/%s; log %q", i, txManagedNew, fs.log)
		}
		if at := indexOf(fs.log, "fsync "+staged); at < 0 || at > rename {
			t.Errorf("save %d: staged file synced at %d, renamed at %d; log %q", i, at, rename, fs.log)
		}
		if at := indexOf(fs.log[rename:], "fsync "+filepath.Join(real, confDirName)); at < 0 {
			t.Errorf("save %d: config.d not synced after the rename; log %q", i, fs.log)
		}
		if i == 0 {
			if at := indexOf(fs.log, "fsync "+real); at < 0 || at > rename {
				t.Errorf("first save: Dir synced at %d after creating config.d, rename at %d; log %q", at, rename, fs.log)
			}
		}
		ents, err := os.ReadDir(filepath.Join(dir, privDirName, privTx))
		if err != nil {
			t.Fatal(err)
		}
		if len(ents) != 0 {
			t.Errorf("save %d: tx/ holds %d entries, want none", i, len(ents))
		}
	}
	if !strings.Contains(readFile(t, filepath.Join(dir, managedName)), "Host web2\n") {
		t.Errorf("marotte.conf lacks web2:\n%s", readFile(t, filepath.Join(dir, managedName)))
	}
}

// managedOf is n hosts that pass parseManaged, with fixed-width aliases so each block has one size.
func managedOf(dir string, n, noteLen int) []Host {
	hosts := make([]Host, n)
	for i := range hosts {
		hosts[i] = Host{
			Alias: fmt.Sprintf("h%05d", i), HostName: "10.0.0.1", User: "deploy", Port: 22, Key: "web1_ed25519",
			IdentityFile: dir + "/web1_ed25519", Note: strings.Repeat("n", noteLen),
		}
	}
	return hosts
}

func renderLen(t *testing.T, hosts []Host) int {
	t.Helper()
	out, err := renderManaged(hosts)
	if err != nil {
		t.Fatal(err)
	}
	return len(out)
}

// TestSizePreflight pins Save step 1: a marotte.conf or config of exactly 256 KiB is written and read back, and one
// byte over answers config_too_large naming the file, with both files unchanged.
func TestSizePreflight(t *testing.T) {
	t.Parallel()
	t.Run("marotte.conf at the limit and one byte over", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		plantKeyFiles(t, dir, "web1_ed25519")
		writeFile(t, filepath.Join(dir, configName), includeLine+"\n", 0o600)
		in := web1()
		newHost := func(n int) []Host {
			return append(managedOf(dir, n, 0), Host{
				Alias: in.Alias, HostName: in.HostName, User: in.User, Port: in.Port, Key: in.Key, IdentityFile: dir + "/" + in.Key,
			})
		}
		l0, block := renderLen(t, newHost(0)), renderLen(t, newHost(1))-renderLen(t, newHost(0))
		// The new host's note line adds len(notePrefix)+3 bytes plus its runes; pad it to land exactly on the limit.
		n := (maxConfigBytes - l0 - len(notePrefix) - 4) / block
		base := managedOf(dir, n, 0)
		// The remainder below one block depends on the temp path's length; a note on the first stored host takes
		// what the new host's note cannot.
		if pad := maxConfigBytes - renderLen(t, newHost(n)) - len(notePrefix) - 3; pad > maxNoteRunes {
			base[0].Note = strings.Repeat("n", pad-maxNoteRunes/2-len(notePrefix)-3)
		}
		data, err := renderManaged(base)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, managedName), string(data), 0o600)
		pad := maxConfigBytes - renderLen(t, append(slices.Clone(base), newHost(0)...)) - len(notePrefix) - 3
		if pad < 1 || pad > maxNoteRunes {
			t.Fatalf("fixture: pad %d out of range (block %d bytes)", pad, block)
		}
		in.Note = strings.Repeat("x", pad)
		if _, err := s.SaveHost(t.Context(), in); err != nil {
			t.Fatalf("SaveHost at the limit: %v", err)
		}
		got := readFile(t, filepath.Join(dir, managedName))
		if len(got) != maxConfigBytes {
			t.Fatalf("marotte.conf is %d bytes, want %d", len(got), maxConfigBytes)
		}
		hosts, err := s.Hosts(t.Context())
		if err != nil || len(hosts) != len(base)+1 {
			t.Fatalf("Hosts after the limit save: %d hosts, %v", len(hosts), err)
		}

		before := readFile(t, filepath.Join(dir, managedName))
		over := &HostInput{Alias: "web1", HostName: in.HostName + "5", User: in.User, Port: in.Port, Key: in.Key, Note: in.Note, Replace: true, Revision: revisionOf(t, s, "web1")}
		_, err = s.SaveHost(t.Context(), over)
		var big *configTooLargeError
		if !errors.As(err, &big) || big.File != managedName {
			t.Fatalf("SaveHost one byte over: %v, want config_too_large for %s", err, managedName)
		}
		if readFile(t, filepath.Join(dir, managedName)) != before {
			t.Error("marotte.conf changed by a refused save")
		}
		if readFile(t, filepath.Join(dir, configName)) != includeLine+"\n" {
			t.Error("config changed by a refused save")
		}
	})
	t.Run("config with the Include one byte over", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		plantKeyFiles(t, dir, "web1_ed25519")
		head := "Host borgcube\n  HostName 192.168.1.77\n#"
		// T is the Include line, a blank line, then the original bytes.
		fill := maxConfigBytes - len(includeLine) - 2 - len(head) - 1
		orig := head + strings.Repeat("c", fill) + "\n"
		writeFile(t, filepath.Join(dir, configName), orig, 0o600)
		if _, err := s.SaveHost(t.Context(), web1()); err != nil {
			t.Fatalf("SaveHost with T at the limit: %v", err)
		}
		if got := readFile(t, filepath.Join(dir, configName)); len(got) != maxConfigBytes || !strings.HasSuffix(got, orig) {
			t.Fatalf("config is %d bytes, want %d ending with the original", len(got), maxConfigBytes)
		}

		s2, dir2 := newTestService(t, Config{})
		plantKeyFiles(t, dir2, "web1_ed25519")
		orig2 := head + strings.Repeat("c", fill+1) + "\n"
		writeFile(t, filepath.Join(dir2, configName), orig2, 0o600)
		_, err := s2.SaveHost(t.Context(), web1())
		var big *configTooLargeError
		if !errors.As(err, &big) || big.File != configName {
			t.Fatalf("SaveHost with T one byte over: %v, want config_too_large for %s", err, configName)
		}
		if readFile(t, filepath.Join(dir2, configName)) != orig2 {
			t.Error("config changed by a refused save")
		}
		if _, err := os.Lstat(filepath.Join(dir2, managedName)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("marotte.conf published by a refused save: %v", err)
		}
	})
	t.Run("answer", func(t *testing.T) {
		t.Parallel()
		s, _ := newTestService(t, Config{})
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/ssh/hosts", http.NoBody)
		NewHTTPHandler(s).writeError(w, r, &configTooLargeError{File: managedName})
		if w.Code != http.StatusConflict {
			t.Errorf("status %d, want 409", w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, `"code":"config_too_large"`) || !strings.Contains(body, `"file":"config.d/marotte.conf"`) {
			t.Errorf("body %s", body)
		}
	})
}

// TestRenderStopsAtTheCap pins P5-19: rendering stops once the output passes the cap instead of building the
// whole file.
func TestRenderStopsAtTheCap(t *testing.T) {
	t.Parallel()
	hosts := managedOf("/h/.ssh", 20000, 200)
	out, err := renderManaged(hosts)
	var big *configTooLargeError
	if !errors.As(err, &big) || out != nil {
		t.Fatalf("renderManaged of %d hosts: %d bytes, %v; want config_too_large", len(hosts), len(out), err)
	}
}
