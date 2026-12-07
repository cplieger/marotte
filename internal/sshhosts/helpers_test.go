package sshhosts

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// newTestDir returns a fresh 0700 .ssh directory under t.TempDir().
func newTestDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ".ssh")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// newTestService builds a Service on a fresh temp .ssh directory with cfg's other fields.
func newTestService(t *testing.T, cfg Config) (*Service, string) {
	t.Helper()
	dir := newTestDir(t)
	assertUnderTemp(t, dir)
	cfg.Dir = openTestDir(t, dir)
	if cfg.system == "" {
		// A fixture system file under the test's temp tree, absent unless the test writes it.
		cfg.system = filepath.Join(filepath.Dir(dir), "etc-ssh", "ssh_config")
	}
	s, err := New(&cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

// assertUnderTemp fails unless dir is inside the test's temp tree, so no test touches a real ~/.ssh.
func assertUnderTemp(t *testing.T, dir string) {
	t.Helper()
	tmp := os.TempDir()
	if !strings.HasPrefix(dir, tmp+string(filepath.Separator)) {
		t.Fatalf("test .ssh directory %s is not under %s", dir, tmp)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(dir, filepath.Join(home, ".ssh")) {
		t.Fatalf("test .ssh directory %s is the real home's", dir)
	}
}

// plantKeyFiles writes a usable legacy pair <name> and <name>.pub with the real ssh-keygen.
func plantKeyFiles(t *testing.T, dir, name string) {
	t.Helper()
	assertUnderTemp(t, dir)
	out, err := exec.CommandContext(t.Context(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", name, "-f", filepath.Join(dir, name)).CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-keygen %s: %v\n%s", name, err, out)
	}
}

// testPubLine is an ssh-ed25519 .pub line in the RFC 4253 §6.6 wire form, its 32 key bytes derived from name.
func testPubLine(name string) string {
	key := sha256.Sum256([]byte(name))
	var blob []byte
	for _, part := range [][]byte{[]byte("ssh-ed25519"), key[:]} {
		blob = binary.BigEndian.AppendUint32(blob, uint32(len(part)))
		blob = append(blob, part...)
	}
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " " + name + "\n"
}

func writeFile(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func aliases(hosts []Host) []string {
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, h.Alias)
	}
	return out
}

func findHost(t *testing.T, v View, alias string) Host {
	t.Helper()
	i := slices.IndexFunc(v.Hosts, func(h Host) bool { return h.Alias == alias })
	if i < 0 {
		t.Fatalf("host %q not in %v", alias, aliases(v.Hosts))
	}
	return v.Hosts[i]
}

// fieldsOf returns the refused field names of an *invalidError, or fails the test.
func fieldsOf(t *testing.T, err error) map[string]string {
	t.Helper()
	var inv *invalidError
	if !errors.As(err, &inv) {
		t.Fatalf("err = %v, want *invalidError", err)
	}
	out := map[string]string{}
	for _, f := range inv.Fields {
		out[f.Field] = f.Error
	}
	return out
}

// revisionOf is the stored revision of the managed host alias, which a replacing Save or a Remove names.
func revisionOf(t *testing.T, s *Service, alias string) string {
	t.Helper()
	hosts, err := s.Hosts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range hosts {
		if hosts[i].Alias == alias && !hosts[i].HandWritten {
			return hosts[i].Revision
		}
	}
	return ""
}

// anyRevision is a well-formed revision no stored block has, for requests refused before revisions compare.
const anyRevision = "0123456789abcdef"
