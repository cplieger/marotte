package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fileOrAbsent is path's bytes, or "<absent>".
func fileOrAbsent(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "<absent>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestSaveRefusesOverriddenEachField puts each mapped field in config.d/00-a.conf, which ssh reads before the
// proposed marotte.conf: the Save answers overridden naming the field and the file, with nothing written.
func TestSaveRefusesOverriddenEachField(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, line, field string }{
		{"hostname", "HostName 10.9.9.9", "hostname"},
		{"user", "User backup", "user"},
		{"port", "Port 2200", "port"},
		{"identityfile", "IdentityFile ~/.ssh/other", "key"},
		{"proxyjump", "ProxyJump gate", "proxy_jump"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir := newTestService(t, Config{})
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n", 0o600)
			writeFile(t, filepath.Join(dir, "config.d", "00-a.conf"), "Host web1\n  "+tc.line+"\n", 0o600)
			_, err := s.SaveHost(t.Context(), web1())
			ov, ok := errors.AsType[*overriddenError](err)
			if !ok {
				t.Fatalf("err = %v, want overridden", err)
			}
			if len(ov.Fields) == 0 || ov.Fields[0].Field != tc.field || !strings.Contains(ov.Fields[0].Error, "from config.d/00-a.conf") {
				t.Fatalf("fields = %+v, want %s from config.d/00-a.conf", ov.Fields, tc.field)
			}
			if got := fileOrAbsent(t, filepath.Join(dir, managedName)); got != "<absent>" {
				t.Fatalf("marotte.conf = %q, want absent", got)
			}
			if got := readFile(t, filepath.Join(dir, "config")); got != "Include config.d/*.conf\n" {
				t.Fatalf("config = %q", got)
			}
			body := refusalBody(errOverridden, ReasonOverridden, err)
			if body.Code != ReasonOverridden || len(body.Fields) != len(ov.Fields) {
				t.Fatalf("body = %+v", body)
			}
		})
	}
}

// TestSaveWalksProposedTree is P9: a Host * default sorted before marotte.conf wins over the saved user, though the
// proposed marotte.conf holds nothing that overrides it.
func TestSaveWalksProposedTree(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n", 0o600)
	writeFile(t, filepath.Join(dir, "config.d", "00-defaults.conf"), "Host *\n  User backup\n", 0o600)
	_, err := s.SaveHost(t.Context(), web1())
	ov, ok := errors.AsType[*overriddenError](err)
	if !ok {
		t.Fatalf("err = %v, want overridden", err)
	}
	if len(ov.Fields) != 1 || ov.Fields[0].Field != "user" || ov.Fields[0].Error != "ssh uses user backup from config.d/00-defaults.conf" {
		t.Fatalf("fields = %+v", ov.Fields)
	}
}

// TestSaveProposedTreeWithIncludeMissing walks T, not the config on disk: a config without the Include saves, and
// the Save adds the Include.
func TestSaveProposedTreeWithIncludeMissing(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Host other\n  User x\n", 0o600)
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "config")); !strings.HasPrefix(got, "Include config.d/*.conf\n") {
		t.Fatalf("config = %q, want the Include on top", got)
	}
}

// TestFirstSaveIntermediateMapping is astra pass 4 H1: with User backup above a misplaced Include, the tree between
// the two publications maps web1 to values neither the row nor the current tree has, so the Save stops before
// either publication.
func TestFirstSaveIntermediateMapping(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, config, pre string }{
		{"direct", "User backup\nInclude config.d/*.conf\n", ""},
		{"indirect", "User backup\nInclude 00-pre.conf\n", "Include config.d/*.conf\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir := newTestService(t, Config{})
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n", 0o600)
			old := web1()
			old.User, old.HostName = "old", "10.0.0.1"
			if _, err := s.SaveHost(t.Context(), old); err != nil {
				t.Fatalf("SaveHost old: %v", err)
			}
			if tc.pre != "" {
				writeFile(t, filepath.Join(dir, "00-pre.conf"), tc.pre, 0o600)
			}
			replaceFile(t, filepath.Join(dir, "config"), tc.config)
			managedBefore := readFile(t, filepath.Join(dir, managedName))
			in := web1()
			in.Replace, in.Revision = true, revisionOf(t, s, "web1")
			_, err := s.SaveHost(t.Context(), in)
			ie, ok := errors.AsType[*includeError](err)
			if !ok || !errors.Is(err, errIncludeMissing) || !errors.Is(ie.Cause, errThirdMapping) {
				t.Fatalf("err = %v, want include_missing for a third mapping", err)
			}
			if got := readFile(t, filepath.Join(dir, managedName)); got != managedBefore {
				t.Fatalf("marotte.conf changed:\n%s", got)
			}
			if got := readFile(t, filepath.Join(dir, "config")); got != tc.config {
				t.Fatalf("config = %q", got)
			}
		})
	}
	t.Run("current_mapping_kept", func(t *testing.T) {
		t.Parallel()
		// The intermediate tree does not reach marotte.conf, so it keeps the current mapping and the Save proceeds.
		s, dir := newTestService(t, Config{})
		plantKeyFiles(t, dir, "web1_ed25519")
		writeFile(t, filepath.Join(dir, "config"), "User backup\n", 0o600)
		if _, err := s.SaveHost(t.Context(), web1()); err != nil {
			t.Fatalf("SaveHost: %v", err)
		}
	})
}

// TestSaveRefusesUnsupportedConfig runs no ssh for a closure holding Match exec, and names the line.
func TestSaveRefusesUnsupportedConfig(t *testing.T) {
	t.Parallel()
	dir := newTestDir(t)
	fake := newFakeRunner(t, dir)
	s, err := New(&Config{Dir: openTestDir(t, dir), Runner: fake, system: filepath.Join(dir, "absent")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\nMatch exec=true\n  User x\n", 0o600)
	_, err = s.SaveHost(t.Context(), web1())
	if !errors.Is(err, errConfigUnsupported) {
		t.Fatalf("err = %v, want config_unsupported", err)
	}
	body := refusalBody(errConfigUnsupported, ReasonConfigUnsupported, err)
	if body.Directive != kwMatch || body.Criterion != "exec" || body.Line != 2 || body.File != configName {
		t.Fatalf("body = %+v", body)
	}
	if n := len(fake.callsOf(binSSH)) + len(fake.evalCalls()); n != 0 {
		t.Fatalf("ssh ran %d times", n)
	}
	if got := fileOrAbsent(t, filepath.Join(dir, managedName)); got != "<absent>" {
		t.Fatalf("marotte.conf = %q", got)
	}
}

// TestSaveNamesUnreadableFile pins that a Save reaching a file ssh's mode rule refuses names it relative to ~/.ssh.
func TestSaveNamesUnreadableFile(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n", 0o600)
	writeFile(t, filepath.Join(dir, "config.d", "00-a.conf"), "# shared\n", 0o600)
	if err := os.Chmod(filepath.Join(dir, "config.d", "00-a.conf"), 0o666); err != nil {
		t.Fatal(err)
	}
	_, err := s.SaveHost(t.Context(), web1())
	if !errors.Is(err, errConfigUnreadable) {
		t.Fatalf("err = %v, want config_unreadable", err)
	}
	if body := refusalBody(errConfigUnreadable, ReasonConfigUnreadable, err); body.File != "config.d/00-a.conf" {
		t.Fatalf("file = %q, want config.d/00-a.conf", body.File)
	}
	if got := fileOrAbsent(t, filepath.Join(dir, managedName)); got != "<absent>" {
		t.Fatalf("marotte.conf = %q", got)
	}
}
