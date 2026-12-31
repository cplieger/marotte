package composition

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/sshhosts"
	"golang.org/x/sys/unix"
)

// labelledRoots is dirs as browse roots, each labelled by its position.
func labelledRoots(dirs ...string) []filebrowse.Root {
	roots := make([]filebrowse.Root, len(dirs))
	for i, d := range dirs {
		roots[i] = filebrowse.Root{Dir: d, Label: "browse root " + strconv.Itoa(i+1)}
	}
	return roots
}

// dumpRunner answers every run with one canned ssh -G result and records the argv.
type dumpRunner struct {
	out  sshhosts.Output
	args [][]string
}

func (r *dumpRunner) Run(_ context.Context, cmd *sshhosts.Cmd) (sshhosts.Output, error) {
	r.args = append(r.args, append([]string{string(cmd.Bin)}, cmd.Args...))
	return r.out, nil
}

func knownHostsDump(dir string) sshhosts.Output {
	return sshhosts.Output{Stdout: []byte("user marotte\nhostname marotte-probe.invalid\nuserknownhostsfile " +
		dir + "/known_hosts " + dir + "/known_hosts2\nglobalknownhostsfile /etc/ssh/ssh_known_hosts\n")}
}

// The gate logs through slog.Default, so these subtests stay serial.
func TestOpenSSHDir(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	open := func(home string, uid int, r sshhosts.Runner, seams sshhosts.DirSeams) *sshhosts.Dir {
		dir, err := openSSHDir(t.Context(), home, uid, r, seams)
		if (dir == nil) == (err == nil) {
			t.Fatalf("openSSHDir = %v, %v; want a directory or a reason", dir, err)
		}
		return dir
	}
	newHome := func(t *testing.T) string {
		t.Helper()
		home := t.TempDir()
		if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
			t.Fatal(err)
		}
		return home
	}
	refused := func(t *testing.T, dir *sshhosts.Dir, want string) {
		t.Helper()
		if dir != nil {
			_ = dir.Close()
			t.Fatalf("openSSHDir = %s, want nil", dir.Path)
		}
		got := logs.String()
		if !strings.Contains(got, `level=WARN msg="ssh hosts disabled" reason=`) || !strings.Contains(got, want) {
			t.Errorf("log = %q, want a WARN naming %q", got, want)
		}
	}

	t.Run("home ssh dir mounts", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		r := &dumpRunner{out: knownHostsDump(filepath.Join(home, ".ssh"))}
		dir := open(home, 1000, r, sshhosts.DirSeams{})
		if dir == nil {
			t.Fatalf("openSSHDir = nil, log %q", logs.String())
		}
		t.Cleanup(func() { _ = dir.Close() })
		if dir.Path != filepath.Join(home, ".ssh") {
			t.Errorf("Path = %q, want %q", dir.Path, filepath.Join(home, ".ssh"))
		}
		want := []string{"ssh", "-G", "-F", "none", "--", "marotte-probe.invalid"}
		if len(r.args) != 1 || strings.Join(r.args[0], " ") != strings.Join(want, " ") {
			t.Errorf("argv = %q, want %q", r.args, want)
		}
	})
	t.Run("another directory", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		dir := open(home, 1000, &dumpRunner{out: knownHostsDump("/config/home/.ssh")}, sshhosts.DirSeams{})
		refused(t, dir, "ssh reads /config/home/.ssh but HOME is "+home)
	})
	t.Run("no passwd row", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		r := &dumpRunner{out: sshhosts.Output{Exit: 255, Stderr: []byte("No user exists for uid 1000\r\n")}}
		refused(t, open(home, 1000, r, sshhosts.DirSeams{}), "No user exists for uid 1000")
	})
	t.Run("garbled answer", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		r := &dumpRunner{out: sshhosts.Output{Stdout: []byte("userknownhostsfile ~/.ssh/known_hosts\n")}}
		refused(t, open(home, 1000, r, sshhosts.DirSeams{}), "ssh -G named no absolute userknownhostsfile")
	})
	t.Run("root with a moved home", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		r := &dumpRunner{out: knownHostsDump(filepath.Join(home, ".ssh"))}
		refused(t, open(home, 0, r, sshhosts.DirSeams{}), sshhosts.ReasonRootHomeMismatch)
		if len(r.args) != 0 {
			t.Errorf("ssh ran %q for a refused root", r.args)
		}
	})
	t.Run("nfs", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		seams := sshhosts.DirSeams{Fstatfs: func(_ int, st *unix.Statfs_t) error { st.Type = 0x6969; return nil }}
		dir := open(home, 1000, &dumpRunner{out: knownHostsDump(filepath.Join(home, ".ssh"))}, seams)
		refused(t, dir, sshhosts.ReasonDirRemote)
	})
	t.Run("lock granted twice", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		seams := sshhosts.DirSeams{Flock: func(int, int) error { return nil }}
		dir := open(home, 1000, &dumpRunner{out: knownHostsDump(filepath.Join(home, ".ssh"))}, seams)
		refused(t, dir, sshhosts.ReasonDirUnlockable)
	})
	t.Run("second service on the same dir", func(t *testing.T) {
		logs.Reset()
		home := newHome(t)
		r := &dumpRunner{out: knownHostsDump(filepath.Join(home, ".ssh"))}
		first := open(home, 1000, r, sshhosts.DirSeams{})
		if first == nil {
			t.Fatalf("first openSSHDir = nil, log %q", logs.String())
		}
		t.Cleanup(func() { _ = first.Close() })
		refused(t, open(home, 1000, r, sshhosts.DirSeams{}), sshhosts.ReasonDirBusy)
	})
	t.Run("no other home lookup", func(t *testing.T) {
		src, err := os.ReadFile("ssh_hosts.go")
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(src, []byte("UserHomeDir")) {
			t.Error("ssh_hosts.go calls os.UserHomeDir; the gate's Dir is the only SSH directory")
		}
	})
}

func TestSSHProtected(t *testing.T) {
	home := t.TempDir()
	t.Run("no browse root in home", func(t *testing.T) {
		dirs, files := sshProtected(home, nil, labelledRoots("/workspace", "/config"))
		want := []string{
			filepath.Join(home, ".ssh"), filepath.Join(home, ".ssh", ".marotte"),
			filepath.Join(home, ".cache", "marotte"), home,
		}
		if strings.Join(dirs, ":") != strings.Join(want, ":") || len(files) != 0 {
			t.Errorf("sshProtected = %q %q, want %q and no files", dirs, files, want)
		}
	})
	t.Run("browse root in home", func(t *testing.T) {
		dirs, files := sshProtected(home, nil, labelledRoots(filepath.Join(home, "projects")))
		if slices.Contains(dirs, home) {
			t.Errorf("dirs %q protect the whole home under a browse root", dirs)
		}
		for _, d := range []string{".ssh", ".aws", ".config", ".kiro", ".local", ".docker", ".cache/marotte"} {
			if !slices.Contains(dirs, filepath.Join(home, d)) {
				t.Errorf("dirs %q lack %s", dirs, d)
			}
		}
		for _, f := range []string{".gitconfig", ".git-credentials"} {
			if !slices.Contains(files, filepath.Join(home, f)) {
				t.Errorf("files %q lack %s", files, f)
			}
		}
	})
}
