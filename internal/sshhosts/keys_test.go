package sshhosts

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// newKeyService builds a Service whose Runner is a fakeRunner confined to the temp .ssh directory and extra.
func newKeyService(t *testing.T, cfg Config, extra ...string) (*Service, string, *fakeRunner) {
	t.Helper()
	dir := newTestDir(t)
	fake := newFakeRunner(t, append([]string{dir}, extra...)...)
	cfg.Runner = fake
	cfg.Dir = openTestDir(t, dir)
	s, err := New(&cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir, fake
}

// keygen runs the real ssh-keygen for a fixture, inside a temp directory.
func keygen(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "ssh-keygen", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-keygen %q: %v\n%s", args, err, out)
	}
	return string(out)
}

// keygenFingerprint is ssh-keygen -l's SHA256 fingerprint of a .pub file, the oracle for Key.Fingerprint.
func keygenFingerprint(t *testing.T, pub string) string {
	t.Helper()
	fields := strings.Fields(keygen(t, "-l", "-E", "sha256", "-f", pub))
	if len(fields) < 2 {
		t.Fatalf("ssh-keygen -l output %q", fields)
	}
	return fields[1]
}

// fixtureKey generates an ed25519 pair outside the service's directory and returns the private key path.
func fixtureKey(t *testing.T, passphrase string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture")
	keygen(t, "-q", "-t", "ed25519", "-N", passphrase, "-C", "fixture", "-f", path)
	return path
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// leftovers lists the directory entries starting with prefix.
func leftovers(t *testing.T, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

// assertNoPrivate fails when s holds a private key's armour or any base64 line of the private key file at path.
func assertNoPrivate(t *testing.T, what, s, path string) {
	t.Helper()
	if strings.Contains(s, "PRIVATE KEY") {
		t.Errorf("%s carries a PRIVATE KEY armour", what)
	}
	for line := range strings.SplitSeq(readFile(t, path), "\n") {
		if len(line) >= 16 && !strings.HasPrefix(line, "-----") && strings.Contains(s, line) {
			t.Errorf("%s carries a line of the private key", what)
		}
	}
}

func keyText(k Key) string {
	return strings.Join([]string{k.Name, k.Type, k.Fingerprint, k.PublicKey, strings.Join(k.UsedBy, ",")}, "\n")
}

func TestGenerateKey(t *testing.T) {
	t.Parallel()
	notified := 0
	s, dir, fake := newKeyService(t, Config{OnChange: func(context.Context) { notified++ }})

	k, err := s.GenerateKey(t.Context(), "web1_ed25519")
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	keyDir := filepath.Join(dir, keysDirName, "web1_ed25519")
	priv, pub := filepath.Join(keyDir, "id"), filepath.Join(keyDir, "id.pub")
	if m := mode(t, keyDir); m != 0o700 {
		t.Errorf("key directory mode = %o, want 700", m)
	}
	if m := mode(t, priv); m != 0o600 {
		t.Errorf("private key mode = %o, want 600", m)
	}
	if m := mode(t, pub); m != 0o644 {
		t.Errorf("public key mode = %o, want 644", m)
	}
	if !strings.Contains(readFile(t, priv), "BEGIN OPENSSH PRIVATE KEY") {
		t.Error("private key file is not an OpenSSH private key")
	}
	if want := keygenFingerprint(t, pub); k.Fingerprint != want {
		t.Errorf("fingerprint = %q, want ssh-keygen's %q", k.Fingerprint, want)
	}
	if k.Name != "web1_ed25519" || k.Type != "ecdsa-sha2-nistp384" || len(k.UsedBy) != 0 || k.UsedBy == nil {
		t.Errorf("key = %+v, want name web1_ed25519, type ecdsa-sha2-nistp384, used_by []", k)
	}
	if want := strings.TrimSpace(readFile(t, pub)); k.PublicKey != want {
		t.Errorf("public_key = %q, want the .pub line %q", k.PublicKey, want)
	}
	if !strings.HasSuffix(k.PublicKey, " web1_ed25519") {
		t.Errorf("public_key %q does not carry the name as its comment", k.PublicKey)
	}
	assertNoPrivate(t, "the generated Key", keyText(k), priv)
	if got := leftovers(t, dir, ""); !slices.Equal(got, []string{privDirName, keysDirName}) {
		t.Errorf("~/.ssh holds %v, want only .marotte and marotte-keys", got)
	}
	if got := txEntries(t, dir); len(got) != 0 {
		t.Errorf("tx/ holds %v after a publish", got)
	}
	if notified != 1 {
		t.Errorf("OnChange calls = %d, want 1", notified)
	}
	calls := fake.callsOf(binKeygen)
	if len(calls) != 2 || !containsSeq(calls[0], "-t", "ecdsa", "-b", "384") || !containsSeq(calls[0], "-N", "") || !containsSeq(calls[1], "-y", "-P", "") {
		t.Errorf("ssh-keygen calls = %q, want a -t ecdsa -b 384 -N '' call then the -y -P '' derivation", calls)
	}
}

func containsSeq(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j := range seq {
			match = match && args[i+j] == seq[j]
		}
		if match {
			return true
		}
	}
	return false
}

func TestImportKey(t *testing.T) {
	t.Parallel()
	src := fixtureKey(t, "")
	s, dir, _ := newKeyService(t, Config{}, filepath.Dir(src))
	body := []byte(strings.TrimSuffix(readFile(t, src), "\n"))

	k, err := s.importKey(t.Context(), "imported", body)
	if err != nil {
		t.Fatalf("importKey: %v", err)
	}
	priv, pub := filepath.Join(dir, keysDirName, "imported", "id"), filepath.Join(dir, keysDirName, "imported", "id.pub")
	if got := readFile(t, priv); got != readFile(t, src) {
		t.Error("imported private key bytes differ from the source plus its final newline")
	}
	if m := mode(t, priv); m != 0o600 {
		t.Errorf("private key mode = %o, want 600", m)
	}
	if m := mode(t, pub); m != 0o644 {
		t.Errorf("public key mode = %o, want 644", m)
	}
	if want := keygenFingerprint(t, src+".pub"); k.Fingerprint != want {
		t.Errorf("fingerprint = %q, want the source key's %q", k.Fingerprint, want)
	}
	if want := strings.Fields(readFile(t, src+".pub"))[1]; strings.Fields(k.PublicKey)[1] != want {
		t.Errorf("public_key blob differs from the source .pub")
	}
	if !strings.HasSuffix(strings.TrimSpace(readFile(t, pub)), " fixture") {
		t.Errorf("id.pub %q lost the derived comment", readFile(t, pub))
	}
	assertNoPrivate(t, "the imported Key", keyText(k), priv)
	if got := txEntries(t, dir); len(got) != 0 {
		t.Errorf("tx/ holds %v after a publish", got)
	}
}

func TestImportAddsTheNameAsComment(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "bare")
	keygen(t, "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", path)
	s, dir, _ := newKeyService(t, Config{}, filepath.Dir(path))
	k, err := s.importKey(t.Context(), "bare", []byte(readFile(t, path)))
	if err != nil {
		t.Fatalf("importKey: %v", err)
	}
	line := strings.TrimSpace(readFile(t, filepath.Join(dir, keysDirName, "bare", "id.pub")))
	if !strings.HasSuffix(line, " bare") || k.PublicKey != line {
		t.Errorf("id.pub %q, public_key %q; want the name as the comment", line, k.PublicKey)
	}
}

func TestImportRefusesEncryptedAndGarbage(t *testing.T) {
	t.Parallel()
	enc := fixtureKey(t, "correct horse")
	ppk := "PuTTY-User-Key-File-3: ssh-ed25519\nEncryption: none\nComment: x\nPublic-Lines: 2\nAAAA\nAAAA\n"
	cases := map[string][]byte{
		"encrypted": []byte(readFile(t, enc)),
		"garbage":   []byte("not a key at all\n"),
		"putty":     []byte(ppk),
		"public":    []byte(readFile(t, enc+".pub")),
		"empty":     {},
		"oversize":  bytes.Repeat([]byte("A"), 16<<10+1),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir, _ := newKeyService(t, Config{})
			_, err := s.importKey(t.Context(), "imported", body)
			if f := fieldsOf(t, err); f["private_key"] == "" {
				t.Errorf("fields = %v, want a private_key error", f)
			}
			if got := leftovers(t, dir, ""); !slices.Equal(got, []string{privDirName}) {
				t.Errorf("~/.ssh holds %v after a refused import, want only .marotte", got)
			}
			if got := txEntries(t, dir); len(got) != 0 {
				t.Errorf("tx/ holds %v after a refused import", got)
			}
		})
	}
}

func TestImportRefusalNamesTheKeyShape(t *testing.T) {
	t.Parallel()
	enc := fixtureKey(t, "correct horse")
	s, _, _ := newKeyService(t, Config{}, filepath.Dir(enc))
	_, err := s.importKey(t.Context(), "imported", []byte(readFile(t, enc)))
	want := "not an unencrypted OpenSSH or PEM private key; remove its passphrase first"
	if got := fieldsOf(t, err)["private_key"]; got != want {
		t.Errorf("private_key error = %q, want %q", got, want)
	}
}

func TestCreateKeyRefusesExisting(t *testing.T) {
	t.Parallel()
	occupy := map[string]func(t *testing.T, dir string){
		"flat private": func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, "web1"), "mine\n", 0o600) },
		"empty managed directory": func(t *testing.T, dir string) {
			mustMkdir(t, filepath.Join(dir, keysDirName), 0o700)
			mustMkdir(t, filepath.Join(dir, keysDirName, "web1"), 0o700)
		},
		"managed file": func(t *testing.T, dir string) {
			mustMkdir(t, filepath.Join(dir, keysDirName), 0o700)
			writeFile(t, filepath.Join(dir, keysDirName, "web1"), "mine\n", 0o600)
		},
	}
	for name, plant := range occupy {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := fixtureKey(t, "")
			s, dir, fake := newKeyService(t, Config{}, filepath.Dir(src))
			plant(t, dir)
			before := relTree(t, dir)
			if _, err := s.GenerateKey(t.Context(), "web1"); !errors.Is(err, ErrKeyExists) {
				t.Errorf("GenerateKey err = %v, want key_exists", err)
			}
			if _, err := s.importKey(t.Context(), "web1", []byte(readFile(t, src))); !errors.Is(err, ErrKeyExists) {
				t.Errorf("importKey err = %v, want key_exists", err)
			}
			if calls := fake.callsOf(binKeygen); len(calls) != 0 {
				t.Errorf("ssh-keygen ran %q before the name was refused", calls)
			}
			if after := relTree(t, dir); !maps.Equal(before, after) {
				t.Errorf("tree changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
	t.Run("taken between sync and publish", func(t *testing.T) {
		t.Parallel()
		fs := &hookFS{t: t}
		s, dir, _ := newKeyService(t, Config{fs: fs})
		var seam string
		fs.rename = func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
			seam = filepath.Join(dir, keysDirName, newname)
			if err := os.Mkdir(seam, 0o700); err != nil {
				t.Errorf("seam mkdir: %v", err)
			}
			writeFile(t, filepath.Join(seam, "theirs"), "theirs\n", 0o600)
			return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
		}
		if _, err := s.GenerateKey(t.Context(), "web1"); !errors.Is(err, ErrKeyExists) {
			t.Fatalf("GenerateKey err = %v, want key_exists", err)
		}
		entries, err := os.ReadDir(seam)
		if err != nil || len(entries) != 1 || readFile(t, filepath.Join(seam, "theirs")) != "theirs\n" {
			t.Errorf("the occupying directory changed: %v %v", entries, err)
		}
		if got := txEntries(t, dir); len(got) != 0 {
			t.Errorf("tx/ holds %v after a refused publish", got)
		}
		for rel := range relTree(t, dir) {
			if filepath.Base(rel) == txKeyPrivate || filepath.Base(rel) == txKeyPublic {
				t.Errorf("marotte's key half %s is left under ~/.ssh", rel)
			}
		}
	})
}

func TestKeyStorageUnsupportedDisablesCreate(t *testing.T) {
	t.Parallel()
	// Storage without RENAME_NOREPLACE still renames plainly, as marotte.conf's publication does.
	fs := &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
		if flags&unix.RENAME_NOREPLACE != 0 {
			return unix.ENOSYS
		}
		return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
	}}
	s, dir, fake := newKeyService(t, Config{fs: fs})
	plantKeyFiles(t, dir, "legacy")
	// The Include is already in place, so the Save below needs no RENAME_NOREPLACE.
	writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n", 0o600)
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !slices.ContainsFunc(v.Problems, func(p Problem) bool { return p.Code == problemKeyStorageUnsupported }) {
		t.Errorf("problems = %+v, want key_storage_unsupported from the start-up probe", v.Problems)
	}
	var pe *keyPublishError
	if _, err := s.GenerateKey(t.Context(), "web1"); !errors.As(err, &pe) || pe.Code != reasonKeyStorageUnsupported {
		t.Errorf("GenerateKey err = %v, want key_storage_unsupported", err)
	}
	if _, err := s.importKey(t.Context(), "web1", []byte("x\n")); !errors.As(err, &pe) || pe.Code != reasonKeyStorageUnsupported {
		t.Errorf("importKey err = %v, want key_storage_unsupported", err)
	}
	for _, c := range fake.callsOf(binKeygen) {
		if slices.Contains(c, "-t") || slices.Contains(c, stagedPrivate) {
			t.Errorf("ssh-keygen ran %q with key storage unsupported", c)
		}
	}
	if _, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "legacy"}); err != nil {
		t.Errorf("SaveHost with an existing pair: %v", err)
	}
}

func TestRecoveryProblemReportedUntilMoved(t *testing.T) {
	t.Parallel()
	dir := newTestDir(t)
	d := openTestDir(t, dir)
	first, err := New(&Config{Dir: d, Runner: newFakeRunner(t, dir)})
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	stray := filepath.Join(dir, privDirName, privTx, "0123456789abcdef")
	mustMkdir(t, stray, 0o700)
	writeFile(t, filepath.Join(stray, "stray"), "kept\n", 0o600)
	s, err := New(&Config{Dir: d, Runner: newFakeRunner(t, dir)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	want := Problem{Code: problemRecoveryNeeded, Subject: privDirName + "/" + privRecovered + "/0123456789abcdef", Detail: detailUnknown}
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(v.Problems, want) {
		t.Fatalf("problems = %+v, want %+v", v.Problems, want)
	}
	if err := os.RemoveAll(filepath.Join(dir, want.Subject)); err != nil {
		t.Fatal(err)
	}
	if v, _ = s.list(t.Context()); slices.Contains(v.Problems, want) {
		t.Errorf("problems = %+v after the kept data was moved away", v.Problems)
	}
}

func TestCreateKeyRefusesBadName(t *testing.T) {
	t.Parallel()
	s, _, _ := newKeyService(t, Config{})
	for _, name := range []string{"", "-x", "../x", "config", "a.pub", "a b"} {
		if _, err := s.GenerateKey(t.Context(), name); fieldsOf(t, err)["name"] == "" {
			t.Errorf("GenerateKey(%q): want a name error", name)
		}
		if _, err := s.importKey(t.Context(), name, []byte("x")); fieldsOf(t, err)["name"] == "" {
			t.Errorf("importKey(%q): want a name error", name)
		}
	}
}

func TestGenerateKeygenFailure(t *testing.T) {
	t.Parallel()
	s, dir, fake := newKeyService(t, Config{})
	fake.script[binKeygen] = func([]string) (Output, error) { return Output{Exit: 1, Stderr: []byte("boom\n")}, nil }
	if _, err := s.GenerateKey(t.Context(), "web1"); err == nil || errors.Is(err, ErrKeyExists) {
		t.Errorf("err = %v, want a generate failure", err)
	}
	if got := txEntries(t, dir); len(got) != 0 {
		t.Errorf("tx/ holds %v after a failed generate", got)
	}
	if exists(filepath.Join(dir, keysDirName, "web1")) {
		t.Error("marotte-keys/web1 exists after a failed generate")
	}
}

type unavailableRunner struct{}

func (unavailableRunner) Run(context.Context, *Cmd) (Output, error) {
	return Output{}, errSSHUnavailable
}

func TestKeygenUnavailable(t *testing.T) {
	t.Parallel()
	dir := newTestDir(t)
	s, err := New(&Config{Dir: openTestDir(t, dir), Runner: unavailableRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GenerateKey(t.Context(), "web1"); !errors.Is(err, errSSHUnavailable) {
		t.Errorf("GenerateKey err = %v, want errSSHUnavailable", err)
	}
	if _, err := s.importKey(t.Context(), "web1", []byte("x")); !errors.Is(err, errSSHUnavailable) {
		t.Errorf("importKey err = %v, want errSSHUnavailable", err)
	}
}

func TestListKeys(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "used")
	plantKeyFiles(t, dir, "spare")
	plantKeyFiles(t, dir, "linked")
	writeFile(t, filepath.Join(dir, "orphan.pub"), testPubLine("orphan"), 0o644)
	writeFile(t, filepath.Join(dir, "broken"), "private\n", 0o600)
	writeFile(t, filepath.Join(dir, "broken.pub"), "ssh-ed25519 notbase64!! broken\n", 0o644)
	writeFile(t, filepath.Join(dir, "armour"), "private\n", 0o600)
	writeFile(t, filepath.Join(dir, "armour.pub"), "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjE=\n", 0o644)
	if err := os.Remove(filepath.Join(dir, "linked.pub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "spare.pub"), filepath.Join(dir, "linked.pub")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "config"), "Host atticbox\n  IdentityFile ~/.ssh/used\n", 0o600)
	if _, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "used"}); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var names []string
	for _, k := range v.Keys {
		names = append(names, k.Name)
	}
	if strings.Join(names, ",") != "spare,used" {
		t.Fatalf("listed keys = %v, want [spare used]", names)
	}
	if got := strings.Join(v.Keys[1].UsedBy, ","); got != "web1,atticbox" {
		t.Errorf("used's used_by = %q, want web1,atticbox", got)
	}
	if v.Keys[0].UsedBy == nil || len(v.Keys[0].UsedBy) != 0 {
		t.Errorf("spare's used_by = %#v, want empty", v.Keys[0].UsedBy)
	}
	if want := keygenFingerprint(t, filepath.Join(dir, "spare.pub")); v.Keys[0].Fingerprint != want {
		t.Errorf("spare fingerprint = %q, want %q", v.Keys[0].Fingerprint, want)
	}
}

func TestFingerprintMatchesKeygen(t *testing.T) {
	t.Parallel()
	src := fixtureKey(t, "")
	blob, err := base64.StdEncoding.DecodeString(strings.Fields(readFile(t, src+".pub"))[1])
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fingerprint(blob), keygenFingerprint(t, src+".pub"); got != want {
		t.Errorf("fingerprint = %q, want ssh-keygen's %q", got, want)
	}
}

func TestSaveRefusesUnlistedKey(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	writeFile(t, filepath.Join(dir, "broken"), "private\n", 0o600)
	writeFile(t, filepath.Join(dir, "broken.pub"), "ssh-ed25519 notbase64!! broken\n", 0o644)
	_, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "broken"})
	if f := fieldsOf(t, err); f["key"] == "" {
		t.Errorf("fields = %v, want a key error for a key the list leaves out", f)
	}
}
