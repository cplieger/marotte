package sshhosts

import (
	"strings"
	"testing"
)

func TestValidAlias(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"web1", "a", "web-1.prod_x", strings.Repeat("a", 63)} {
		if err := validAlias(s); err != nil {
			t.Errorf("validAlias(%q) = %v, want nil", s, err)
		}
	}
	bad := []string{
		"", "Web1", "BORGCUBE", "-web", ".web", "_web", "web 1", "web\n1", "web\r", "we\x00b", "web#", "%h", "web%h",
		"web*", "web?", "!web", "web/1", "..", "web=1", "web\"", "web,1", "wéb", strings.Repeat("a", 64), "none",
	}
	for _, s := range bad {
		if err := validAlias(s); err == nil {
			t.Errorf("validAlias(%q) = nil, want an error", s)
		}
	}
}

func TestParseHostName(t *testing.T) {
	t.Parallel()
	good := map[string]string{
		"10.0.0.5":              "10.0.0.5",
		"::1":                   "::1",
		"2001:DB8::1":           "2001:db8::1",
		"Example.COM":           "example.com",
		"a-b.c":                 "a-b.c",
		"borgcube":              "borgcube",
		"x1.y2.example.org":     "x1.y2.example.org",
		"a.0xg":                 "a.0xg",
		strings.Repeat("a", 63): strings.Repeat("a", 63),
	}
	for in, want := range good {
		got, err := parseHostName(in)
		if err != nil || got != want {
			t.Errorf("parseHostName(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	bad := []string{
		"", "host name", "-host", "host-", "a..b", "a.", ".a", "%h", "h%h", "h\n", "h\r", "h\x00", "h#", "h*", "h?", "!h",
		"fe80::1%eth0", "/etc", "a/b", "..", "user@host", "host:22", "_x", "a_b.c", "hôst", "010.0.0.1", "1.2.3",
		"0x7f000001", "10.0.0.0x5", "10.0.0.0X5",
		strings.Repeat("a", 64), strings.Repeat("a.", 126) + "ab",
	}
	for _, s := range bad {
		if got, err := parseHostName(s); err == nil {
			t.Errorf("parseHostName(%q) = %q, nil; want an error", s, got)
		}
	}
}

func TestParseHostNameLengthLimit(t *testing.T) {
	t.Parallel()
	label := strings.Repeat("a", 61)
	name253 := label + "." + label + "." + label + "." + label + ".abcde"
	if len(name253) != 253 {
		t.Fatalf("fixture length %d, want 253", len(name253))
	}
	if _, err := parseHostName(name253); err != nil {
		t.Errorf("parseHostName(253 bytes) = %v, want nil", err)
	}
	if _, err := parseHostName(name253 + "h"); err == nil {
		t.Error("parseHostName(254 bytes) = nil, want an error")
	}
}

func TestValidUser(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"root", "deploy", "_svc", "a.b-c", "A1", strings.Repeat("u", 32)} {
		if err := validUser(s); err != nil {
			t.Errorf("validUser(%q) = %v, want nil", s, err)
		}
	}
	bad := []string{
		"", "-root", ".root", "ro ot", "root\n", "root\r", "ro\x00ot", "root@x", "ro:ot", "%u", "röot", "root#", "ro/ot",
		strings.Repeat("u", 33),
	}
	for _, s := range bad {
		if err := validUser(s); err == nil {
			t.Errorf("validUser(%q) = nil, want an error", s)
		}
	}
}

func TestValidPort(t *testing.T) {
	t.Parallel()
	for _, p := range []int{1, 22, 2222, 65535} {
		if err := validPort(p); err != nil {
			t.Errorf("validPort(%d) = %v, want nil", p, err)
		}
	}
	for _, p := range []int{0, -1, 65536, 1 << 20} {
		if err := validPort(p); err == nil {
			t.Errorf("validPort(%d) = nil, want an error", p)
		}
	}
}

func TestValidKeyName(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"web1_ed25519", "id_ed25519", "A.b-c", "k", strings.Repeat("k", 64)} {
		if err := validKeyName(s); err != nil {
			t.Errorf("validKeyName(%q) = %v, want nil", s, err)
		}
	}
	bad := []string{
		"", "id.pub", "k.pub", "-k", ".k", "_k", "k/x", "..", "k k", "k\n", "k\x00", "k%h", "k#", "k*", "~k",
		"config", "config.d", "known_hosts", "known_hosts2", "known_hosts.old", "authorized_keys", "authorized_keys2",
		"allowed_signers", "environment", "rc", strings.Repeat("k", 65),
	}
	for _, s := range bad {
		if err := validKeyName(s); err == nil {
			t.Errorf("validKeyName(%q) = nil, want an error", s)
		}
	}
}

func TestValidNote(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "Staging box", "naïve café", strings.Repeat("é", 200)} {
		if err := validNote(s); err != nil {
			t.Errorf("validNote(%q) = %v, want nil", s, err)
		}
	}
	bad := []string{"a\nb", "a\rb", "a\tb", "a\x00b", "a\u202eb", "a\u200bb", "a\u2066b", "\xff", strings.Repeat("é", 201)}
	for _, s := range bad {
		if err := validNote(s); err == nil {
			t.Errorf("validNote(%q) = nil, want an error", s)
		}
	}
}

func TestValidFingerprint(t *testing.T) {
	t.Parallel()
	ok := "SHA256:" + strings.Repeat("A", 42) + "+"
	if err := validFingerprint(ok); err != nil {
		t.Errorf("validFingerprint(%q) = %v, want nil", ok, err)
	}
	bad := []string{
		"", "SHA256:" + strings.Repeat("A", 42), "SHA256:" + strings.Repeat("A", 44), "SHA256:" + strings.Repeat("A", 42) + "=",
		"SHA256:" + strings.Repeat("A", 42) + "-", "MD5:" + strings.Repeat("A", 43), "sha256:" + strings.Repeat("A", 43),
		"SHA256:" + strings.Repeat("A", 42) + "\n",
	}
	for _, s := range bad {
		if err := validFingerprint(s); err == nil {
			t.Errorf("validFingerprint(%q) = nil, want an error", s)
		}
	}
}
