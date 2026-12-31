package composition

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/sshhosts"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/marotte/internal/workspace"
	"golang.org/x/sys/unix"
)

// The real ssh-keygen runs here, writing only inside the test's temp directories; no ssh or ssh-keyscan runs.
func TestSSHHostsChangeBroadcastsAndRewritesSteering(t *testing.T) {
	testhome.Set(t, t.TempDir())
	dir := filepath.Join(t.TempDir(), ".ssh")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("Host atticbox\n  HostName 192.0.2.77\n  User root\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sshDir, err := sshhosts.OpenDir(t.Context(), &dumpRunner{out: knownHostsDump(dir)}, filepath.Dir(dir), 1000, sshhosts.DirSeams{})
	if err != nil {
		t.Fatalf("OpenDir: %v", err)
	}
	t.Cleanup(func() { _ = sshDir.Close() })
	hub := &recordingHub{}
	steer := steering.New(steering.Config{WorkDir: t.TempDir(), ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})
	svc, err := newSSHHosts(context.WithoutCancel(t.Context()), sshDir, nil, hub, steer)
	if err != nil {
		t.Fatalf("newSSHHosts: %v", err)
	}
	env := func() string {
		t.Helper()
		data, err := os.ReadFile(workspace.KiroSteeringPath("environment.md"))
		if err != nil {
			t.Fatalf("read environment.md: %v", err)
		}
		return string(data)
	}
	const handWritten = "\n- `atticbox`: root@192.0.2.77 (hand-written in `~/.ssh/config`)\n"
	if got := env(); !strings.Contains(got, handWritten) {
		t.Errorf("environment.md after wiring lacks the hand-written host:\n%s", got)
	}

	k, err := svc.GenerateKey(t.Context(), "k")
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, err := svc.SaveHost(t.Context(), &sshhosts.HostInput{
		Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: k.Ref, ProxyJump: "atticbox", Note: "Staging box",
	}); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if n := hub.count(); n != 2 || hub.frames[0].Type != marotte.EventSSHHostsChanged || hub.frames[1].Type != marotte.EventSSHHostsChanged {
		t.Fatalf("frames = %+v, want two ssh_hosts_changed", hub.frames)
	}
	got := env()
	if !strings.Contains(got, "\n- `web1`: deploy@10.0.0.5, via `atticbox`. Staging box\n") || !strings.Contains(got, handWritten) {
		t.Errorf("environment.md after a save lacks the managed or the hand-written host:\n%s", got)
	}

	if _, err := svc.GenerateKey(t.Context(), "k"); !errors.Is(err, sshhosts.ErrKeyExists) {
		t.Fatalf("second GenerateKey err = %v, want ErrKeyExists", err)
	}
	if n := hub.count(); n != 2 {
		t.Errorf("a refused change notified: %d frames, want 2", n)
	}
}

// Shutdown is the SSH directory's only closer in production: it waits out the service, then drops the one-writer
// lock, and leaves no descriptor of the process inside ~/.ssh.
func TestShutdownClosesTheSSHHostsServiceAndReleasesTheLock(t *testing.T) {
	testhome.Set(t, t.TempDir())
	dir := filepath.Join(t.TempDir(), ".ssh")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sshDir, err := sshhosts.OpenDir(t.Context(), &dumpRunner{out: knownHostsDump(dir)}, filepath.Dir(dir), 1000, sshhosts.DirSeams{})
	if err != nil {
		t.Fatalf("OpenDir: %v", err)
	}
	steer := steering.New(steering.Config{WorkDir: t.TempDir(), ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})
	_, svc := wireSSHHosts(context.WithoutCancel(t.Context()), sshDir, nil, nil, &recordingHub{}, steer)
	if svc == nil {
		_ = sshDir.Close()
		t.Fatal("wireSSHHosts returned no service")
	}
	if n := openUnder(t, dir); n == 0 {
		t.Fatal("no descriptor inside the SSH directory before Shutdown: the check below would pass vacuously")
	}

	(&App{sshHosts: svc, sshDir: sshDir}).Shutdown()

	if n := openUnder(t, dir); n != 0 {
		t.Errorf("%d descriptors inside the SSH directory after Shutdown, want 0", n)
	}
	probe, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = probe.Close() }()
	if err := unix.Flock(int(probe.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Errorf("flock after Shutdown = %v, want the lock released", err)
	}
}

// openUnder counts this process's descriptors on dir or a path inside it.
func openUnder(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err == nil && (target == dir || strings.HasPrefix(target, dir+"/")) {
			n++
		}
	}
	return n
}
