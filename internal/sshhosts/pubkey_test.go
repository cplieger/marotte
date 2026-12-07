package sshhosts

import (
	"encoding/base64"
	"encoding/binary"
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

// sshString is RFC 4251 §5's string: a uint32 length, then the bytes.
func sshString(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = binary.BigEndian.AppendUint32(out, uint32(len(p)))
		out = append(out, p...)
	}
	return out
}

// realBlob is the decoded blob of a public key the real ssh-keygen generates with args.
func realBlob(t *testing.T, args ...string) (typ string, blob []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "k")
	keygen(t, append([]string{"-q", "-N", "", "-C", "c", "-f", path}, args...)...)
	fields := strings.Fields(readFile(t, path+".pub"))
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		t.Fatal(err)
	}
	return fields[0], blob
}

func pubLine(typ string, blob []byte) string {
	return typ + " " + base64.StdEncoding.EncodeToString(blob) + " c"
}

func TestParsePublicKeyStructure(t *testing.T) {
	t.Parallel()
	real := map[string][]byte{}
	for _, args := range [][]string{
		{"-t", "ed25519"},
		{"-t", "ecdsa", "-b", "256"},
		{"-t", "ecdsa", "-b", "384"},
		{"-t", "ecdsa", "-b", "521"},
		{"-t", "rsa", "-b", "2048"},
	} {
		typ, blob := realBlob(t, args...)
		real[typ] = blob
	}
	// PROTOCOL.u2f: the sk- types are the plain key's fields followed by string application.
	ed := real["ssh-ed25519"]
	edKey := ed[4+len("ssh-ed25519")+4:]
	p256 := real["ecdsa-sha2-nistp256"]
	p256Point := p256[4+len("ecdsa-sha2-nistp256")+4+len("nistp256")+4:]
	skEd := sshString([]byte("sk-ssh-ed25519@openssh.com"), edKey, []byte("ssh:"))
	skEC := sshString([]byte("sk-ecdsa-sha2-nistp256@openssh.com"), []byte("nistp256"), p256Point, []byte("ssh:"))

	accepted := map[string][]byte{"sk-ssh-ed25519@openssh.com": skEd, "sk-ecdsa-sha2-nistp256@openssh.com": skEC}
	maps.Copy(accepted, real)
	for typ, blob := range accepted {
		t.Run("accepts "+typ, func(t *testing.T) {
			t.Parallel()
			got, gotBlob, ok := parsePublicKey(pubLine(typ, blob))
			if !ok || got != typ || string(gotBlob) != string(blob) {
				t.Errorf("parsePublicKey = %q, %t; want %q accepted", got, ok, typ)
			}
		})
	}

	refused := map[string]struct {
		typ  string
		blob []byte
	}{
		"type differs from the blob's": {"ssh-rsa", ed},
		"unknown type":                 {"ssh-foo", sshString([]byte("ssh-foo"), edKey)},
		"ed25519 key of 31 bytes":      {"ssh-ed25519", sshString([]byte("ssh-ed25519"), edKey[:31])},
		"ecdsa curve differs":          {"ecdsa-sha2-nistp256", sshString([]byte("ecdsa-sha2-nistp256"), []byte("nistp384"), p256Point)},
		"ecdsa point off the curve":    {"ecdsa-sha2-nistp256", sshString([]byte("ecdsa-sha2-nistp256"), []byte("nistp256"), append([]byte{4}, make([]byte, 64)...))},
		"ecdsa compressed point":       {"ecdsa-sha2-nistp256", sshString([]byte("ecdsa-sha2-nistp256"), []byte("nistp256"), append([]byte{2}, p256Point[1:33]...))},
		"rsa negative modulus":         {"ssh-rsa", sshString([]byte("ssh-rsa"), []byte{1, 0, 1}, []byte{0x80, 1})},
		"rsa zero modulus":             {"ssh-rsa", sshString([]byte("ssh-rsa"), []byte{1, 0, 1}, nil)},
		"rsa padded exponent":          {"ssh-rsa", sshString([]byte("ssh-rsa"), []byte{0, 1, 0, 1}, []byte{0x7f, 1})},
		"sk without application":       {"sk-ssh-ed25519@openssh.com", sshString([]byte("sk-ssh-ed25519@openssh.com"), edKey)},
		"sk application with a NUL":    {"sk-ssh-ed25519@openssh.com", sshString([]byte("sk-ssh-ed25519@openssh.com"), edKey, []byte("ssh:\x00"))},
		"length past the end":          {"ssh-ed25519", append(binary.BigEndian.AppendUint32(nil, 0xffffffff), "ssh-ed25519"...)},
	}
	for typ, blob := range accepted {
		refused[typ+" truncated by one byte"] = struct {
			typ  string
			blob []byte
		}{typ, blob[:len(blob)-1]}
		refused[typ+" with a trailing byte"] = struct {
			typ  string
			blob []byte
		}{typ, append(append([]byte(nil), blob...), 0)}
	}
	for name, c := range refused {
		t.Run("refuses "+name, func(t *testing.T) {
			t.Parallel()
			if _, _, ok := parsePublicKey(pubLine(c.typ, c.blob)); ok {
				t.Errorf("parsePublicKey accepted %s", name)
			}
		})
	}
}

func TestTruncatedPublicKeyNotListed(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	typ, blob := realBlob(t, "-t", "ed25519")
	writeFile(t, filepath.Join(dir, "short"), "private\n", 0o600)
	writeFile(t, filepath.Join(dir, "short.pub"), pubLine(typ, blob[:len(blob)-1])+"\n", 0o644)
	writeFile(t, filepath.Join(dir, "whole"), "private\n", 0o600)
	writeFile(t, filepath.Join(dir, "whole.pub"), pubLine(typ, blob)+"\n", 0o644)
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var names []string
	for _, k := range v.Keys {
		names = append(names, k.Name)
	}
	if strings.Join(names, ",") != "whole" {
		t.Errorf("listed keys = %v, want [whole]", names)
	}
}
