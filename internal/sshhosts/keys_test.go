package sshhosts

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newKeyService builds a Service whose Runner is a fakeRunner confined to the temp .ssh directory and extra.
func newKeyService(t *testing.T, cfg Config, extra ...string) (*Service, string, *fakeRunner) {
	t.Helper()
	cfg.Dir = newTestDir(t)
	fake := newFakeRunner(t, append([]string{cfg.Dir}, extra...)...)
	cfg.Runner = fake
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s, cfg.Dir, fake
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
	priv, pub := filepath.Join(dir, "web1_ed25519"), filepath.Join(dir, "web1_ed25519.pub")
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
	if k.Name != "web1_ed25519" || k.Type != "ssh-ed25519" || len(k.UsedBy) != 0 || k.UsedBy == nil {
		t.Errorf("key = %+v, want name web1_ed25519, type ssh-ed25519, used_by []", k)
	}
	if want := strings.TrimSpace(readFile(t, pub)); k.PublicKey != want {
		t.Errorf("public_key = %q, want the .pub line %q", k.PublicKey, want)
	}
	if !strings.HasSuffix(k.PublicKey, " web1_ed25519") {
		t.Errorf("public_key %q does not carry the name as its comment", k.PublicKey)
	}
	assertNoPrivate(t, "the generated Key", keyText(k), priv)
	if got := leftovers(t, dir, ".gen-"); len(got) != 0 {
		t.Errorf("temp entries left: %v", got)
	}
	if notified != 1 {
		t.Errorf("OnChange calls = %d, want 1", notified)
	}
	calls := fake.callsOf(binKeygen)
	if len(calls) != 1 || !containsSeq(calls[0], "-t", "ed25519") || !containsSeq(calls[0], "-N", "") {
		t.Errorf("ssh-keygen calls = %q, want one -t ed25519 -N '' call", calls)
	}

	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(v.Keys) != 1 || v.Keys[0].Fingerprint != k.Fingerprint || v.Keys[0].PublicKey != k.PublicKey {
		t.Errorf("listed keys = %+v, want the generated key", v.Keys)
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
	priv, pub := filepath.Join(dir, "imported"), filepath.Join(dir, "imported.pub")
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
	assertNoPrivate(t, "the imported Key", keyText(k), priv)
	if got := leftovers(t, dir, ".import-"); len(got) != 0 {
		t.Errorf("temp entries left: %v", got)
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
			if got := leftovers(t, dir, ""); len(got) != 0 {
				t.Errorf("entries left after a refused import: %v", got)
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
	for _, existing := range []string{"web1", "web1.pub"} {
		t.Run(existing, func(t *testing.T) {
			t.Parallel()
			s, dir, _ := newKeyService(t, Config{})
			writeFile(t, filepath.Join(dir, existing), "mine\n", 0o600)

			if _, err := s.GenerateKey(t.Context(), "web1"); !errors.Is(err, ErrKeyExists) {
				t.Errorf("GenerateKey err = %v, want ErrKeyExists", err)
			}
			src := fixtureKey(t, "")
			if _, err := s.importKey(t.Context(), "web1", []byte(readFile(t, src))); !errors.Is(err, ErrKeyExists) {
				t.Errorf("importKey err = %v, want ErrKeyExists", err)
			}
			if got := readFile(t, filepath.Join(dir, existing)); got != "mine\n" {
				t.Errorf("%s was overwritten: %q", existing, got)
			}
			if got := leftovers(t, dir, ""); len(got) != 1 {
				t.Errorf("entries = %v, want only %s", got, existing)
			}
		})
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
	if got := leftovers(t, dir, ""); len(got) != 0 {
		t.Errorf("entries left: %v", got)
	}
}

type unavailableRunner struct{}

func (unavailableRunner) Run(context.Context, Bin, []string) (Output, error) {
	return Output{}, errSSHUnavailable
}

func TestKeygenUnavailable(t *testing.T) {
	t.Parallel()
	dir := newTestDir(t)
	s, err := New(Config{Dir: dir, Runner: unavailableRunner{}})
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
	writeFile(t, filepath.Join(dir, "config"), "Host borgcube\n  IdentityFile ~/.ssh/used\n", 0o600)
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
	if got := strings.Join(v.Keys[1].UsedBy, ","); got != "web1,borgcube" {
		t.Errorf("used's used_by = %q, want web1,borgcube", got)
	}
	if v.Keys[0].UsedBy == nil || len(v.Keys[0].UsedBy) != 0 {
		t.Errorf("spare's used_by = %#v, want empty", v.Keys[0].UsedBy)
	}
	blob, _ := base64.StdEncoding.DecodeString(strings.Fields(testPubLine("spare"))[1])
	if want := fingerprint(blob); v.Keys[0].Fingerprint != want {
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

func TestDeleteKey(t *testing.T) {
	t.Parallel()
	notified := 0
	s, dir := newTestService(t, Config{OnChange: func(context.Context) { notified++ }})
	plantKeyFiles(t, dir, "used")
	plantKeyFiles(t, dir, "spare")
	if _, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "used"}); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	notified = 0

	var inUse *inUseError
	if err := s.deleteKey(t.Context(), "used"); !errors.As(err, &inUse) || !errors.Is(err, errKeyInUse) || strings.Join(inUse.UsedBy, ",") != "web1" {
		t.Errorf("deleteKey(used) err = %v, want errKeyInUse used by web1", err)
	}
	for _, name := range []string{"ghost", "../etc", "config"} {
		if err := s.deleteKey(t.Context(), name); !errors.Is(err, errUnknownKey) {
			t.Errorf("deleteKey(%q) err = %v, want errUnknownKey", name, err)
		}
	}
	if err := s.deleteKey(t.Context(), "spare"); err != nil {
		t.Fatalf("deleteKey(spare): %v", err)
	}
	for _, name := range []string{"spare", "spare.pub"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still present: %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "used")); err != nil {
		t.Errorf("used was removed: %v", err)
	}
	if notified != 1 {
		t.Errorf("OnChange calls = %d, want 1", notified)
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
