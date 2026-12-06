package sshhosts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// walkFixture is a home with .ssh and a fixture system directory, both under the test's temp tree.
type walkFixture struct {
	home, dir, sys string
}

func newWalkFixture(t *testing.T) walkFixture {
	t.Helper()
	home := t.TempDir()
	f := walkFixture{home: home, dir: filepath.Join(home, ".ssh"), sys: filepath.Join(home, "etc-ssh")}
	for _, d := range []string{f.dir, f.sys} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	assertUnderTemp(t, f.dir)
	// A shared group: the test's gid is also another user's primary group, so the group-writable exception never
	// applies to the fixture's files, whatever uid runs the test.
	uid, gid := strconv.Itoa(os.Getuid()), strconv.Itoa(os.Getgid())
	writeFile(t, filepath.Join(home, "passwd"), "me:x:"+uid+":"+gid+"::/h:/bin/sh\nother:x:99999:"+gid+"::/o:/bin/sh\n", 0o600)
	writeFile(t, filepath.Join(home, "group"), "shared:x:"+gid+":\n", 0o600)
	return f
}

func (f walkFixture) input() *walkInput {
	return &walkInput{
		Home: f.home, Dir: f.dir, System: filepath.Join(f.sys, "ssh_config"), SystemDir: f.sys, UID: os.Getuid(),
		NSS: nssFiles{Passwd: filepath.Join(f.home, "passwd"), Group: filepath.Join(f.home, "group")},
	}
}

func (f walkFixture) walk(t *testing.T) (*snapshot, error) {
	t.Helper()
	return walkSnapshot(t.Context(), f.input())
}

// paths is each walked file's path relative to the fixture home, in walk order.
func (f walkFixture) paths(s *snapshot) []string {
	out := make([]string, 0, len(s.files))
	for _, file := range s.files {
		rel, _ := filepath.Rel(f.home, file.Path)
		out = append(out, rel)
	}
	return out
}

// TestSnapshotWalkOrder reads the closure in ssh's order: config, its Includes in glob byte order (dotfiles and a
// missing directory skipped, ~/, %d and ${HOME} resolved), then the system file with a relative Include under
// the system directory.
func TestSnapshotWalkOrder(t *testing.T) {
	t.Parallel()
	f := newWalkFixture(t)
	writeFile(t, filepath.Join(f.dir, "config"), strings.Join([]string{
		"Include config.d/*.conf",
		"Host web1",
		"  Include ~/.ssh/tilde.conf %d/.ssh/pct.conf ${HOME}/.ssh/env.conf",
		"Include missing.d/*.conf",
		"Include br/[ab].conf",
		"",
	}, "\n"), 0o600)
	names := []string{
		"config.d/b.conf", "config.d/B.conf", "config.d/.web1.conf", "config.d/notes.txt",
		"tilde.conf", "pct.conf", "env.conf", "br/a.conf", "br/c.conf",
	}
	for _, name := range names {
		writeFile(t, filepath.Join(f.dir, name), "# x\n", 0o600)
	}
	writeFile(t, filepath.Join(f.sys, "ssh_config"), "Include rel.conf\n", 0o644)
	writeFile(t, filepath.Join(f.sys, "rel.conf"), "Host *\n", 0o644)
	s, err := f.walk(t)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		".ssh/config", ".ssh/config.d/B.conf", ".ssh/config.d/b.conf", ".ssh/tilde.conf", ".ssh/pct.conf",
		".ssh/env.conf", ".ssh/br/a.conf", "etc-ssh/ssh_config", "etc-ssh/rel.conf",
	}
	if got := f.paths(s); !slices.Equal(got, want) {
		t.Errorf("walk = %q, want %q", got, want)
	}
	if got := s.files[len(s.files)-1].Context; got != ctxSystem {
		t.Errorf("rel.conf context = %q, want system", got)
	}
	if got := len(s.includes); got != 7 {
		t.Errorf("includes = %d, want 7", got)
	}
}

// TestSnapshotFollowsSystemSymlink follows a packaged drop-in symlink (the image's 20-systemd-ssh-proxy.conf) to its
// regular target, recording both, and checks the target's mode.
func TestSnapshotFollowsSystemSymlink(t *testing.T) {
	t.Parallel()
	f := newWalkFixture(t)
	outside := filepath.Join(f.home, "usr-lib")
	writeFile(t, filepath.Join(outside, "20-proxy.conf"), "Host .host\n  ProxyCommand x\n", 0o644)
	writeFile(t, filepath.Join(f.sys, "ssh_config"), "Include /"+strings.TrimPrefix(f.sys, "/")+"/ssh_config.d/*.conf\n", 0o644)
	if err := os.Mkdir(filepath.Join(f.sys, "ssh_config.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.sys, "ssh_config.d", "20-proxy.conf")
	if err := os.Symlink(filepath.Join(outside, "20-proxy.conf"), link); err != nil {
		t.Fatal(err)
	}
	s, err := f.walk(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.files) != 2 || s.files[1].Path != link || s.files[1].Target != filepath.Join(outside, "20-proxy.conf") {
		t.Fatalf("files = %+v", s.files)
	}
	if err := os.Chmod(filepath.Join(outside, "20-proxy.conf"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := f.walk(t); !errors.Is(err, errConfigUnreadable) {
		t.Errorf("world-writable target: err = %v, want config_unreadable", err)
	}
}

// TestSnapshotRefusesUnsupported refuses every Match form outside the allow-list, in any file and block, and every
// Include ssh would resolve differently or not at all.
func TestSnapshotRefusesUnsupported(t *testing.T) {
	t.Parallel()
	refused := map[string]string{
		"match exec":          "Match exec true",
		"MATCH EXEC":          "MATCH EXEC true",
		"negated exec":        "Match !exec true",
		"joined exec":         "Match exec=touch x",
		"negated joined exec": "Match !exec=touch x",
		"quoted joined exec":  `MATCH Exec="touch x"`,
		"exec after host":     "Match host h exec=touch x",
		"version":             "Match version 10",
		"spaced equals":       "Match exec = x",
		"unknown":             "Match frobnicate x",
		"canonical":           "Match canonical host x",
		"final":               "Match final",
		"all combined":        "Match all host x",
		"missing argument":    "Match host",
		"empty":               "Match",
		"pct include":         "Include %r.conf",
		"tilde user":          "Include ~bob/x",
		"env include":         "Include ${USER}.conf",
		"inactive exec":       "Host nothing\n  Match exec true",
	}
	for name, line := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newWalkFixture(t)
			writeFile(t, filepath.Join(f.dir, "config"), "Include in.conf\n", 0o600)
			writeFile(t, filepath.Join(f.dir, "in.conf"), line+"\n", 0o600)
			if _, err := f.walk(t); !errors.Is(err, errConfigUnsupported) {
				t.Errorf("err = %v, want config_unsupported", err)
			}
		})
	}
	t.Run("system tilde", func(t *testing.T) {
		t.Parallel()
		f := newWalkFixture(t)
		writeFile(t, filepath.Join(f.sys, "ssh_config"), "Include ~/x.conf\n", 0o644)
		if _, err := f.walk(t); !errors.Is(err, errConfigUnsupported) {
			t.Errorf("err = %v, want config_unsupported", err)
		}
	})
	t.Run("allowed", func(t *testing.T) {
		t.Parallel()
		f := newWalkFixture(t)
		writeFile(t, filepath.Join(f.dir, "config"),
			"Match all\nMatch host a,b user u\nMatch !originalhost=x localuser y\nMatch Host=\"q\"\n", 0o600)
		if _, err := f.walk(t); err != nil {
			t.Errorf("err = %v", err)
		}
	})
}

// TestSnapshotDepth accepts ssh's 16 nested Includes and refuses 17.
func TestSnapshotDepth(t *testing.T) {
	t.Parallel()
	for _, depth := range []int{16, 17} {
		t.Run(strconv.Itoa(depth), func(t *testing.T) {
			t.Parallel()
			f := newWalkFixture(t)
			writeFile(t, filepath.Join(f.dir, "config"), "Include d1.conf\n", 0o600)
			for i := 1; i < depth; i++ {
				writeFile(t, filepath.Join(f.dir, "d"+strconv.Itoa(i)+".conf"), "Include d"+strconv.Itoa(i+1)+".conf\n", 0o600)
			}
			writeFile(t, filepath.Join(f.dir, "d"+strconv.Itoa(depth)+".conf"), "Host x\n", 0o600)
			_, err := f.walk(t)
			if depth == 16 && err != nil {
				t.Errorf("depth 16: %v", err)
			}
			if depth == 17 && !errors.Is(err, errConfigUnsupported) {
				t.Errorf("depth 17: err = %v, want config_unsupported", err)
			}
		})
	}
}

// TestSnapshotRefusesBadMode applies ssh's mode rule to config and every included file, not to the system top file.
func TestSnapshotRefusesBadMode(t *testing.T) {
	t.Parallel()
	cases := map[string]func(f walkFixture){
		"g+w config": func(f walkFixture) {
			writeFile(t, filepath.Join(f.dir, "config"), "Host a\n", 0o620)
		},
		"o+w included": func(f walkFixture) {
			writeFile(t, filepath.Join(f.dir, "config"), "Include x.conf\n", 0o600)
			writeFile(t, filepath.Join(f.dir, "x.conf"), "Host a\n", 0o602)
		},
		"g+w system include": func(f walkFixture) {
			writeFile(t, filepath.Join(f.sys, "ssh_config"), "Include x.conf\n", 0o644)
			writeFile(t, filepath.Join(f.sys, "x.conf"), "Host a\n", 0o664)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newWalkFixture(t)
			setup(f)
			if _, err := f.walk(t); !errors.Is(err, errConfigUnreadable) {
				t.Errorf("err = %v, want config_unreadable", err)
			}
		})
	}
	t.Run("g+w system top", func(t *testing.T) {
		t.Parallel()
		f := newWalkFixture(t)
		writeFile(t, filepath.Join(f.sys, "ssh_config"), "Host a\n", 0o666)
		if _, err := f.walk(t); err != nil {
			t.Errorf("err = %v", err)
		}
	})
}

// TestSnapshotPrivateGroup is Debian's group-writable exception (misc.c secure_permissions): a 0664 file passes
// when its group's only member is the owner, by primary gid or member list, and is refused when another user shares
// it.
func TestSnapshotPrivateGroup(t *testing.T) {
	t.Parallel()
	uid := strconv.Itoa(os.Getuid())
	cases := []struct {
		name, passwd, group string
		ok                  bool
	}{
		{"primary only", "me:x:" + uid + ":4242::/h:/bin/sh\n", "me:x:4242:\n", true},
		{"member only", "me:x:" + uid + ":1::/h:/bin/sh\n", "duo:x:4242:me\n", true},
		{"second primary", "me:x:" + uid + ":4242::/h:/bin/sh\nother:x:4343:4242::/o:/bin/sh\n", "me:x:4242:\n", false},
		{"other member", "me:x:" + uid + ":4242::/h:/bin/sh\n", "me:x:4242:other\n", false},
		{"no members", "me:x:" + uid + ":1::/h:/bin/sh\n", "empty:x:4242:\n", false},
		{"no group", "me:x:" + uid + ":1::/h:/bin/sh\n", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newWalkFixture(t)
			in := f.input()
			in.NSS = nssFiles{Passwd: filepath.Join(f.home, "passwd"), Group: filepath.Join(f.home, "group")}
			writeFile(t, in.NSS.Passwd, c.passwd, 0o600)
			writeFile(t, in.NSS.Group, c.group, 0o600)
			w := &walker{ctx: t.Context(), in: in}
			ok, err := w.permOK(uint32(os.Getuid()), 4242, 0o664)
			if err != nil || ok != c.ok {
				t.Errorf("permOK = %v, %v, want %v", ok, err, c.ok)
			}
		})
	}
}

// TestSnapshotOverlay walks the proposed marotte.conf at its published path before it exists on disk.
func TestSnapshotOverlay(t *testing.T) {
	t.Parallel()
	f := newWalkFixture(t)
	writeFile(t, filepath.Join(f.dir, "config"), "Include config.d/*.conf\n", 0o600)
	in := f.input()
	in.Overlay = map[string][]byte{filepath.Join(f.dir, "config.d", "marotte.conf"): []byte("Host web1\n  User deploy\n")}
	s, err := walkSnapshot(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.files) != 2 || !s.files[1].Overlay || string(s.files[1].Data) != "Host web1\n  User deploy\n" {
		t.Fatalf("files = %+v", s.files)
	}
}

// TestSnapshotBudget stops a broad glob over many empty directories at the directory limit, and a huge directory
// at the entry limit.
func TestSnapshotBudget(t *testing.T) {
	t.Parallel()
	t.Run("directories", func(t *testing.T) {
		t.Parallel()
		f := newWalkFixture(t)
		writeFile(t, filepath.Join(f.dir, "config"), "Include config.d/*/*/*.conf\n", 0o600)
		for i := range 40 {
			for j := range 30 {
				if err := os.MkdirAll(filepath.Join(f.dir, "config.d", strconv.Itoa(i), strconv.Itoa(j)), 0o700); err != nil {
					t.Fatal(err)
				}
			}
		}
		_, err := f.walk(t)
		var ue *unsupportedError
		if !errors.As(err, &ue) || ue.Reason != unsupportedTooLarge {
			t.Errorf("err = %v, want too_large", err)
		}
	})
	t.Run("entries", func(t *testing.T) {
		t.Parallel()
		f := newWalkFixture(t)
		writeFile(t, filepath.Join(f.dir, "config"), "Include big/*.conf\n", 0o600)
		big := filepath.Join(f.dir, "big")
		if err := os.Mkdir(big, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range budgetEntries + 1 {
			fd, err := os.Create(filepath.Join(big, strconv.Itoa(i)))
			if err != nil {
				t.Fatal(err)
			}
			_ = fd.Close()
		}
		_, err := f.walk(t)
		var ue *unsupportedError
		if !errors.As(err, &ue) || ue.Reason != unsupportedTooLarge {
			t.Errorf("err = %v, want too_large", err)
		}
	})
}

// TestSnapshotAgreesWithSSHBoundary runs real ssh -F on the same trees: what the walker accepts ssh reads, and the
// depth and mode refusals are ssh's own fatal errors.
func TestSnapshotAgreesWithSSHBoundary(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		files map[string]string
		mode  os.FileMode
		ok    bool
	}{
		"depth 16":    {files: chain(16), ok: true},
		"depth 17":    {files: chain(17)},
		"o+w include": {files: map[string]string{"config": "Include @/x.conf\n", "x.conf": "Host a\n"}, mode: 0o602},
		"mode ok":     {files: map[string]string{"config": "Include @/x.conf\n", "x.conf": "Host a\n"}, mode: 0o640, ok: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newWalkFixture(t)
			for n, body := range c.files {
				writeFile(t, filepath.Join(f.dir, n), strings.ReplaceAll(body, "@", f.dir), 0o600)
			}
			if c.mode != 0 {
				if err := os.Chmod(filepath.Join(f.dir, "x.conf"), c.mode); err != nil {
					t.Fatal(err)
				}
			}
			_, werr := f.walk(t)
			cmd := exec.CommandContext(t.Context(), "ssh", "-F", filepath.Join(f.dir, "config"), "-G", "--", "a")
			// -F resolves a relative Include under the passwd home's .ssh, so every Include here is absolute.
			cmd.Env = []string{"HOME=" + f.home, "PATH=/usr/bin:/bin", "LC_ALL=C"}
			out, serr := cmd.CombinedOutput()
			if (werr == nil) != c.ok || (serr == nil) != c.ok {
				t.Errorf("walk err = %v, ssh err = %v (%s), want ok=%v", werr, serr, lastLine(out), c.ok)
			}
		})
	}
}

// chain is config including d1.conf through d<n>.conf by absolute path, n files deep.
func chain(n int) map[string]string {
	out := map[string]string{"config": "Include @/d1.conf\n"}
	for i := 1; i < n; i++ {
		out["d"+strconv.Itoa(i)+".conf"] = "Include @/d" + strconv.Itoa(i+1) + ".conf\n"
	}
	out["d"+strconv.Itoa(n)+".conf"] = "Host a\n"
	return out
}
