package sshhosts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func web1() *HostInput {
	return &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "web1_ed25519", Note: "Staging box"}
}

func TestSaveWritesManagedFile(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Host borgcube\n  HostName 192.0.2.77\n  User root\n", 0o600)

	in := web1()
	in.Port = 2222
	in.ProxyJump = "borgcube"
	if _, err := s.SaveHost(t.Context(), in); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	managed := filepath.Join(dir, "config.d", "marotte.conf")
	want := "# Written by marotte (Settings > Integrations > SSH hosts). marotte rewrites this file on every change.\n" +
		"\n" +
		"Host web1\n" +
		"  # marotte-note: Staging box\n" +
		"  HostName 10.0.0.5\n" +
		"  User deploy\n" +
		"  Port 2222\n" +
		"  IdentityFile \"" + dir + "/web1_ed25519\"\n" +
		"  IdentitiesOnly yes\n" +
		"  IdentityAgent none\n" +
		"  AddKeysToAgent no\n" +
		"  ProxyJump borgcube\n"
	if got := readFile(t, managed); got != want {
		t.Errorf("marotte.conf =\n%s\nwant\n%s", got, want)
	}
	fi, err := os.Stat(managed)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("marotte.conf mode = %o, want 600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Join(dir, "config.d"))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("config.d mode = %o, want 700", di.Mode().Perm())
	}
	ino1 := fi.Sys().(*syscall.Stat_t).Ino

	db := &HostInput{Alias: "db1", HostName: "db.example.org", User: "postgres", Port: 22, Key: "web1_ed25519"}
	if _, err := s.SaveHost(t.Context(), db); err != nil {
		t.Fatalf("SaveHost db1: %v", err)
	}
	fi2, err := os.Stat(managed)
	if err != nil {
		t.Fatal(err)
	}
	if ino2 := fi2.Sys().(*syscall.Stat_t).Ino; ino2 == ino1 {
		t.Errorf("marotte.conf inode unchanged across saves (%d): not replaced by rename", ino1)
	}
	if !strings.HasSuffix(readFile(t, managed), "Host db1\n  HostName db.example.org\n  User postgres\n  Port 22\n  IdentityFile \""+dir+"/web1_ed25519\"\n  IdentitiesOnly yes\n  IdentityAgent none\n  AddKeysToAgent no\n") {
		t.Errorf("marotte.conf does not end with the db1 block:\n%s", readFile(t, managed))
	}
	ents, err := os.ReadDir(filepath.Join(dir, "config.d"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "marotte.conf" {
		names := []string{}
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("config.d holds %v, want only marotte.conf", names)
	}
}

func TestSaveRoundTripsThroughList(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	sv, err := s.SaveHost(t.Context(), web1())
	v := sv.View
	if err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	h := findHost(t, v, "web1")
	// The revision is the first 16 hex digits of the sha256 of the block as stored, Host line to last line.
	_, block, _ := strings.Cut(readFile(t, filepath.Join(dir, managedName)), "\n\n")
	sum := sha256.Sum256([]byte(block))
	want := Host{
		Alias: "web1", Revision: hex.EncodeToString(sum[:8]), HostName: "10.0.0.5", User: "deploy", Port: 22,
		Key: "web1_ed25519", KeyStatus: KeyUsable, IdentityFile: filepath.Join(dir, "web1_ed25519"), Note: "Staging box",
		Mapping: MappingVerified,
	}
	if h != want {
		t.Errorf("listed host = %+v, want %+v", h, want)
	}
	if len(v.Problems) != 0 {
		t.Errorf("problems = %+v, want none", v.Problems)
	}
}

func TestSaveCanonicalisesHostName(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	in := web1()
	in.HostName = "Web1.Example.COM"
	sv, err := s.SaveHost(t.Context(), in)
	v := sv.View
	if err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if got := findHost(t, v, "web1").HostName; got != "web1.example.com" {
		t.Errorf("hostname = %q, want web1.example.com", got)
	}
}

func TestIncludePrepended(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	orig := "# my hosts\nHost borgcube\n  HostName 192.0.2.77\n  User root\n\nHost *\n  ServerAliveInterval 30\n"
	writeFile(t, filepath.Join(dir, "config"), orig, 0o644)
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if got, want := readFile(t, filepath.Join(dir, "config")), "Include config.d/*.conf\n\n"+orig; got != want {
		t.Errorf("config =\n%q\nwant\n%q", got, want)
	}
	fi, err := os.Stat(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("config mode = %o, want its original 644", fi.Mode().Perm())
	}
}

func TestIncludeSpellingsLeftAlone(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"plain":         "Include config.d/*.conf\nHost a\n  HostName a.example\n",
		"lower":         "include config.d/*.conf\n",
		"upper":         "INCLUDE config.d/*.conf\n",
		"tilde":         "Include ~/.ssh/config.d/*.conf\n",
		"equals":        "Include=config.d/*.conf\n",
		"spacedequals":  "Include = config.d/*.conf\n",
		"tab":           "\tInclude\tconfig.d/*.conf\n",
		"two globs":     "Include config.d/*.conf other.conf\n",
		"after comment": "# header\n\nInclude config.d/*.conf\nHost a\n",
		"crlf":          "Include config.d/*.conf\r\nHost a\r\n",
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir := newTestService(t, Config{})
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, "config"), cfg, 0o600)
			if _, err := s.SaveHost(t.Context(), web1()); err != nil {
				t.Fatalf("SaveHost: %v", err)
			}
			if got := readFile(t, filepath.Join(dir, "config")); got != cfg {
				t.Errorf("config changed:\n%q\nwant\n%q", got, cfg)
			}
		})
	}
	t.Run("absolute", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		plantKeyFiles(t, dir, "web1_ed25519")
		cfg := "Include " + dir + "/config.d/*.conf\n"
		writeFile(t, filepath.Join(dir, "config"), cfg, 0o600)
		if _, err := s.SaveHost(t.Context(), web1()); err != nil {
			t.Fatalf("SaveHost: %v", err)
		}
		if got := readFile(t, filepath.Join(dir, "config")); got != cfg {
			t.Errorf("config changed:\n%q\nwant\n%q", got, cfg)
		}
	})
}

func TestIncludeInsideHostStillPrepends(t *testing.T) {
	t.Parallel()
	for name, orig := range map[string]string{
		"host":                "Host x\n  Include config.d/*.conf\n",
		"match":               "Match user root\n  Include config.d/*.conf\n",
		"other":               "Include other.d/*.conf\n",
		"after other glob":    "Include other.d/*.conf\nInclude config.d/*.conf\n",
		"second glob in line": "Include other.conf config.d/*.conf\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir := newTestService(t, Config{})
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, "config"), orig, 0o600)
			if _, err := s.SaveHost(t.Context(), web1()); err != nil {
				t.Fatalf("SaveHost: %v", err)
			}
			if got, want := readFile(t, filepath.Join(dir, "config")), "Include config.d/*.conf\n\n"+orig; got != want {
				t.Errorf("config =\n%q\nwant\n%q", got, want)
			}
		})
	}
	t.Run("after option", func(t *testing.T) {
		t.Parallel()
		// ssh keeps an option's first value: between the two publications this config maps web1 to globaluser at
		// the managed hostname, a mapping neither the row nor the current tree gives, so nothing is published.
		s, dir := newTestService(t, Config{})
		plantKeyFiles(t, dir, "web1_ed25519")
		orig := "User globaluser\nInclude config.d/*.conf\n"
		writeFile(t, filepath.Join(dir, "config"), orig, 0o600)
		if _, err := s.SaveHost(t.Context(), web1()); !errors.Is(err, errIncludeMissing) {
			t.Fatalf("err = %v, want include_missing", err)
		}
		if got := readFile(t, filepath.Join(dir, "config")); got != orig {
			t.Errorf("config = %q, want it unchanged", got)
		}
		if got := fileOrAbsent(t, filepath.Join(dir, managedName)); got != "<absent>" {
			t.Errorf("marotte.conf = %q, want it absent", got)
		}
	})
}

func TestConfigAbsentCreated(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != "Include config.d/*.conf\n" {
		t.Errorf("config = %q, want only the Include line", got)
	}
	fi, err := os.Stat(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %o, want 600", fi.Mode().Perm())
	}
}

func TestSecondSaveLeavesConfigByteIdentical(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Host borgcube\n  User root\n", 0o600)
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	cfgPath := filepath.Join(dir, "config")
	first := readFile(t, cfgPath)
	fi1, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	in := web1()
	in.Replace = true
	in.Revision = revisionOf(t, s, "web1")
	in.Note = "Edited"
	if _, err := s.SaveHost(t.Context(), in); err != nil {
		t.Fatalf("second SaveHost: %v", err)
	}
	if err := s.removeHost(t.Context(), "web1", revisionOf(t, s, "web1")); err != nil {
		t.Fatalf("removeHost: %v", err)
	}
	if got := readFile(t, cfgPath); got != first {
		t.Errorf("config changed on a later save:\n%q\nwant\n%q", got, first)
	}
	fi2, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(fi1, fi2) {
		t.Error("config was rewritten on a later save")
	}
}

func TestConfigSymlinkRefused(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "real_config"), "Host a\n", 0o600)
	if err := os.Symlink("real_config", filepath.Join(dir, "config")); err != nil {
		t.Fatal(err)
	}
	_, err := s.SaveHost(t.Context(), web1())
	if !errors.Is(err, errConfigUnreadable) {
		t.Fatalf("SaveHost err = %v, want errConfigUnreadable", err)
	}
	if got := readFile(t, filepath.Join(dir, "real_config")); got != "Host a\n" {
		t.Errorf("symlink target changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.d", "marotte.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("marotte.conf written although the Include could not be: %v", err)
	}
}

func TestSkippedBlockHeals(t *testing.T) {
	t.Parallel()
	notified := 0
	s, dir := newTestService(t, Config{OnChange: func(context.Context) { notified++ }})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n", 0o600)
	managed := filepath.Join(dir, "config.d", "marotte.conf")
	writeFile(t, managed, "# header\nHost good\n  HostName 10.0.0.9\n  User deploy\n  Port 22\n  IdentityFile "+dir+"/web1_ed25519\n  IdentitiesOnly yes\n"+
		"Host bad\n  HostName bad host\n  User deploy\n  Port 22\n  IdentityFile "+dir+"/web1_ed25519\n"+
		"Host evil\n  HostName 10.0.0.1\n  User deploy\n  Port 22\n  IdentityFile /etc/shadow\n", 0o600)

	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := aliases(v.Hosts); !slices.Equal(got, []string{"good"}) {
		t.Errorf("hosts = %v, want [good]", got)
	}
	want := []Problem{{Code: ProblemManagedBlockSkipped, Subject: "bad"}, {Code: ProblemManagedBlockSkipped, Subject: "evil"}}
	if !slices.Equal(v.Problems, want) {
		t.Errorf("problems = %+v, want %+v", v.Problems, want)
	}

	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	got := readFile(t, managed)
	if strings.Contains(got, "bad") || strings.Contains(got, "evil") || strings.Contains(got, "/etc/shadow") {
		t.Errorf("rewrite kept a skipped block:\n%s", got)
	}
	v, err = s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := aliases(v.Hosts); !slices.Equal(got, []string{"good", "web1"}) {
		t.Errorf("hosts after heal = %v, want [good web1]", got)
	}
	if len(v.Problems) != 0 {
		t.Errorf("problems after heal = %+v, want none", v.Problems)
	}
	if notified != 1 {
		t.Errorf("OnChange calls = %d, want 1", notified)
	}
}

func TestHandWrittenListed(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n\n"+
		"Host borgcube\n  HostName 192.0.2.77\n  User root\n  IdentityFile ~/.ssh/id_ed25519\n  HostName 10.9.9.9\n\n"+
		"Host defiant\n  HostName=192.168.1.30\n  User = admin\n  Port 2222\n\n"+
		"Host voyager web-* !nope\n  hostname voyager.lan\n\n"+
		"Host *\n  User nobody\n\n"+
		"Match host borgcube\n  HostName 1.1.1.1\n\n"+
		"Host borgcube\n  HostName 2.2.2.2\n", 0o600)

	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := []Host{
		{Alias: "borgcube", HostName: "192.0.2.77", User: "root", Port: 22, IdentityFile: "~/.ssh/id_ed25519", HandWritten: true},
		{Alias: "defiant", HostName: "192.168.1.30", User: "admin", Port: 2222, HandWritten: true},
		{Alias: "voyager", HostName: "voyager.lan", Port: 22, HandWritten: true},
	}
	if !slices.Equal(v.Hosts, want) {
		t.Errorf("hosts =\n%+v\nwant\n%+v", v.Hosts, want)
	}
}

// A host whose name nobody could type is not listed, and the log names it once, however often the config is read.
func TestHandWrittenHostWithAnUnseenCharacterIsNamedInTheLog(t *testing.T) {
	var logs bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(was); sayUnseen = sync.Once{} })
	sayUnseen = sync.Once{}

	for range 2 {
		if got := parseHandWritten([]byte("Host \"nas\x01\" web1\n  User root\n")); len(got) != 1 || got[0].Alias != "web1" {
			t.Errorf("hosts = %+v, want web1 alone", got)
		}
	}
	if got := strings.Count(logs.String(), "an SSH host is not listed"); got != 1 || !strings.Contains(logs.String(), `nas\\x01`) {
		t.Errorf("%d lines name it, want one: %s", got, logs.String())
	}
}

func TestHandWrittenWithoutHostNameUsesAlias(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	writeFile(t, filepath.Join(dir, "config"), "Host nas\n  User admin\n", 0o600)
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if h := findHost(t, v, "nas"); h.HostName != "nas" {
		t.Errorf("hostname = %q, want the alias", h.HostName)
	}
}

func TestConfigUnreadableIsAProblem(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	if err := os.Mkdir(filepath.Join(dir, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(v.Hosts) != 0 {
		t.Errorf("hosts = %v, want none", aliases(v.Hosts))
	}
	if want := []Problem{{Code: ProblemConfigUnreadable, Subject: "config"}}; !slices.Equal(v.Problems, want) {
		t.Errorf("problems = %+v, want %+v", v.Problems, want)
	}
}

func TestListEmptyDirectory(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, Config{})
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(v.Hosts) != 0 || len(v.Problems) != 0 || v.Hosts == nil || v.Keys == nil || v.Problems == nil {
		t.Errorf("view = %+v, want empty non-nil lists", v)
	}
}

func TestHandWrittenNotEditable(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Host borgcube\n  HostName 192.0.2.77\n  User root\n", 0o600)
	orig := readFile(t, filepath.Join(dir, "config"))

	in := web1()
	in.Alias = "borgcube"
	if _, err := s.SaveHost(t.Context(), in); !errors.Is(err, errAliasTaken) {
		t.Errorf("create borgcube err = %v, want errAliasTaken", err)
	}
	in.Replace, in.Revision = true, anyRevision
	if _, err := s.SaveHost(t.Context(), in); !errors.Is(err, errHandWritten) {
		t.Errorf("replace borgcube err = %v, want errHandWritten", err)
	}
	if err := s.removeHost(t.Context(), "borgcube", anyRevision); !errors.Is(err, errHandWritten) {
		t.Errorf("remove borgcube err = %v, want errHandWritten", err)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != orig {
		t.Errorf("config changed:\n%q", got)
	}
}

func TestSaveRefusesTakenAndUnknown(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if _, err := s.SaveHost(t.Context(), web1()); !errors.Is(err, errAliasTaken) {
		t.Errorf("second create err = %v, want errAliasTaken", err)
	}
	in := web1()
	in.Alias = "web2"
	in.Replace, in.Revision = true, anyRevision
	if _, err := s.SaveHost(t.Context(), in); !errors.Is(err, errUnknownAlias) {
		t.Errorf("replace web2 err = %v, want errUnknownAlias", err)
	}
	if err := s.removeHost(t.Context(), "web2", anyRevision); !errors.Is(err, errUnknownAlias) {
		t.Errorf("remove web2 err = %v, want errUnknownAlias", err)
	}
}

func TestReplaceEditsInPlace(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	for _, a := range []string{"web1", "web2"} {
		in := web1()
		in.Alias = a
		if _, err := s.SaveHost(t.Context(), in); err != nil {
			t.Fatalf("SaveHost %s: %v", a, err)
		}
	}
	in := web1()
	in.Replace, in.Revision = true, revisionOf(t, s, "web1")
	in.User = "ops"
	sv, err := s.SaveHost(t.Context(), in)
	v := sv.View
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got := aliases(v.Hosts); !slices.Equal(got, []string{"web1", "web2"}) {
		t.Errorf("order after replace = %v, want [web1 web2]", got)
	}
	if got := findHost(t, v, "web1").User; got != "ops" {
		t.Errorf("user = %q, want ops", got)
	}
}

func TestRemoveHost(t *testing.T) {
	t.Parallel()
	notified := 0
	s, dir := newTestService(t, Config{OnChange: func(context.Context) { notified++ }})
	plantKeyFiles(t, dir, "web1_ed25519")
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if err := s.removeHost(t.Context(), "web1", revisionOf(t, s, "web1")); err != nil {
		t.Fatalf("removeHost: %v", err)
	}
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(v.Hosts) != 0 {
		t.Errorf("hosts = %v, want none", aliases(v.Hosts))
	}
	if strings.Contains(readFile(t, filepath.Join(dir, "config.d", "marotte.conf")), "web1") {
		t.Error("marotte.conf still names web1")
	}
	if notified != 2 {
		t.Errorf("OnChange calls = %d, want 2", notified)
	}
}

func TestSaveRefusesUnknownKey(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	writeFile(t, filepath.Join(dir, "lonely"), "private\n", 0o600)
	for _, key := range []string{"missing", "lonely", "../etc", ""} {
		in := web1()
		in.Key = key
		_, err := s.SaveHost(t.Context(), in)
		if f := fieldsOf(t, err); f["key"] == "" {
			t.Errorf("key %q: fields = %v, want a key error", key, f)
		}
	}
}

func TestSaveCollectsEveryFieldError(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	_, err := s.SaveHost(t.Context(), &HostInput{Alias: "Bad Alias", HostName: "%h", User: "-x", Port: 0, Key: "nope", ProxyJump: "ghost", Note: "a\nb"})
	f := fieldsOf(t, err)
	for _, name := range []string{"alias", "hostname", "user", "port", "key", "proxy_jump", "note"} {
		if f[name] == "" {
			t.Errorf("no %s error in %v", name, f)
		}
	}
	for name, msg := range f {
		if strings.Contains(msg, "%h") || strings.Contains(msg, "Bad Alias") || strings.Contains(msg, "\n") {
			t.Errorf("%s error echoes the rejected value: %q", name, msg)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "config")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused save wrote config: %v", err)
	}
}

func TestSaveRefusesUnknownJump(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	in := web1()
	in.ProxyJump = "ghost"
	_, err := s.SaveHost(t.Context(), in)
	if got := fieldsOf(t, err)["proxy_jump"]; got != "unknown alias" {
		t.Errorf("proxy_jump error = %q, want %q", got, "unknown alias")
	}
	for _, bad := range []string{"root@borgcube", "borgcube:22", "a,b", "-oProxyCommand=x"} {
		in.ProxyJump = bad
		_, err := s.SaveHost(t.Context(), in)
		if fieldsOf(t, err)["proxy_jump"] == "" {
			t.Errorf("proxy_jump %q accepted", bad)
		}
	}
}

func TestSaveAcceptsHandWrittenJump(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Host borgcube\n  HostName 192.0.2.77\n", 0o600)
	in := web1()
	in.ProxyJump = "borgcube"
	sv, err := s.SaveHost(t.Context(), in)
	v := sv.View
	if err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if got := findHost(t, v, "web1").ProxyJump; got != "borgcube" {
		t.Errorf("proxy_jump = %q, want borgcube", got)
	}
}

func TestSaveRefusesSelfJump(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	in := web1()
	in.Replace, in.Revision = true, revisionOf(t, s, "web1")
	in.ProxyJump = "web1"
	_, err := s.SaveHost(t.Context(), in)
	if got := fieldsOf(t, err)["proxy_jump"]; got != "jumps back to web1" {
		t.Errorf("proxy_jump error = %q, want %q", got, "jumps back to web1")
	}
}

func TestSaveRefusesJumpCycle(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	for _, h := range []struct{ alias, jump string }{{"a", ""}, {"b", "a"}, {"c", "b"}} {
		in := web1()
		in.Alias, in.ProxyJump = h.alias, h.jump
		if _, err := s.SaveHost(t.Context(), in); err != nil {
			t.Fatalf("SaveHost %s: %v", h.alias, err)
		}
	}
	in := web1()
	in.Alias, in.ProxyJump, in.Replace, in.Revision = "a", "c", true, revisionOf(t, s, "a")
	_, err := s.SaveHost(t.Context(), in)
	if got := fieldsOf(t, err)["proxy_jump"]; got != "jumps back to a" {
		t.Errorf("proxy_jump error = %q, want %q", got, "jumps back to a")
	}
}

func TestRemoveRefusesJumpInUse(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	for _, h := range []struct{ alias, jump string }{{"bastion", ""}, {"b", "bastion"}, {"c", "bastion"}} {
		in := web1()
		in.Alias, in.ProxyJump = h.alias, h.jump
		if _, err := s.SaveHost(t.Context(), in); err != nil {
			t.Fatalf("SaveHost %s: %v", h.alias, err)
		}
	}
	err := s.removeHost(t.Context(), "bastion", revisionOf(t, s, "bastion"))
	var inUse *inUseError
	if !errors.As(err, &inUse) || !errors.Is(err, errJumpInUse) {
		t.Fatalf("removeHost err = %v, want an *inUseError wrapping errJumpInUse", err)
	}
	if !slices.Equal(inUse.UsedBy, []string{"b", "c"}) {
		t.Errorf("used_by = %v, want [b c]", inUse.UsedBy)
	}
}

func TestNewRefusesUnsafeDir(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", "relative/.ssh", "/tmp/a b/.ssh", "/tmp/%h/.ssh", "/tmp/a\"b", "/tmp/a#b", "/tmp/../x"} {
		if _, err := New(&Config{Dir: &Dir{Path: dir}}); err == nil {
			t.Errorf("New(%q) = nil error, want a refusal", dir)
		}
	}
}

func TestHostsListsManagedThenHandWritten(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "k")
	writeFile(t, filepath.Join(dir, "config"), "Host borgcube\n  HostName 192.0.2.77\n  User root\n", 0o600)
	if _, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "k", Note: "Staging box"}); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	got, err := s.Hosts(t.Context())
	if err != nil {
		t.Fatalf("Hosts: %v", err)
	}
	want := []Host{
		{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "k", IdentityFile: filepath.Join(dir, "k"), Note: "Staging box"},
		{Alias: "borgcube", HostName: "192.0.2.77", User: "root", Port: 22, HandWritten: true},
	}
	// The order is the subject here; TestSaveRoundTripsThroughList pins the revision.
	if !slices.Equal(withoutRevisions(got), want) {
		t.Errorf("Hosts =\n%+v\nwant\n%+v", got, want)
	}
}
