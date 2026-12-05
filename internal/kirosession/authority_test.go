//go:build linux

package kirosession

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// fakeMounts gives each listed mount id a mountinfo line of its type and makes fstatfs on a descriptor of that
// mount answer magic; a descriptor on any other mount answers its real statfs and no mountinfo line.
func fakeMounts(t *testing.T, mounts map[uint64]string, magic map[string]int64) {
	t.Helper()
	var b strings.Builder
	b.WriteString("1 0 0:1 / / rw - ext4 /dev/root rw\n")
	for mnt, typ := range mounts {
		b.WriteString(strconv.FormatUint(mnt, 10) + " 1 0:2 / /m rw shared:1 - " + typ + " /dev/x rw\n")
	}
	info := filepath.Join(t.TempDir(), "mountinfo")
	mustWrite(t, info, b.String())
	prevInfo, prevStatfs := mountinfoPath, fstatfs
	mountinfoPath = info
	fstatfs = func(fd int, st *unix.Statfs_t) error {
		if err := prevStatfs(fd, st); err != nil {
			return err
		}
		mnt, err := mountID(fd)
		if err != nil {
			return err
		}
		if typ, ok := mounts[mnt]; ok {
			st.Type = magic[typ]
		}
		return nil
	}
	t.Cleanup(func() { mountinfoPath, fstatfs = prevInfo, prevStatfs })
}

func mountOfPath(t *testing.T, path string) uint64 {
	t.Helper()
	d := openTestRoot(t, path, kindOther)
	return d.mnt
}

// asLocal makes every given folder's mount read as ext4.
func asLocal(t *testing.T, paths ...string) {
	t.Helper()
	mounts := map[uint64]string{}
	for _, p := range paths {
		mounts[mountOfPath(t, p)] = "ext4"
	}
	fakeMounts(t, mounts, localTypes)
}

// fakeClock replaces CLOCK_BOOTTIME and the wall with values the test advances.
type fakeClock struct {
	boot time.Duration
	wall time.Time
}

func newFakeClock(t *testing.T) *fakeClock {
	t.Helper()
	c := &fakeClock{boot: time.Hour, wall: time.Now()}
	prevBoot, prevWall := bootNow, wallNow
	bootNow = func() time.Duration { return c.boot }
	wallNow = func() time.Time { return c.wall }
	clockFaked = true
	t.Cleanup(func() { bootNow, wallNow, clockFaked = prevBoot, prevWall, false })
	return c
}

type authRoots struct {
	cfg, home string
}

func newAuthRoots(t *testing.T) authRoots {
	t.Helper()
	base := t.TempDir()
	r := authRoots{cfg: filepath.Join(base, "config"), home: filepath.Join(base, "home")}
	for _, d := range []string{r.cfg, r.home} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func openTestAuthority(t *testing.T, r authRoots, claimed bool) *Authority {
	t.Helper()
	a, err := OpenAuthority(AuthorityConfig{ConfigDir: r.cfg, KiroHome: r.home, Claimed: claimed})
	if err != nil {
		t.Fatalf("OpenAuthority: %v", err)
	}
	t.Cleanup(a.Close)
	return a
}

func wantNotExclusive(t *testing.T, err error, reason string) *NotExclusiveError {
	t.Helper()
	var ne *NotExclusiveError
	if !errors.Is(err, ErrNotExclusive) || !errors.As(err, &ne) {
		t.Fatalf("err = %v, want ErrNotExclusive", err)
	}
	if ne.Reason != reason {
		t.Errorf("reason = %q, want %q", ne.Reason, reason)
	}
	return ne
}

// plantBeat writes a foreign beat into root's marotte-beats with the given mtime.
func plantBeat(t *testing.T, root, name string, mtime time.Time) string {
	t.Helper()
	p := filepath.Join(root, beatsDirName, name)
	mustWrite(t, p, "")
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLockScope_ClassifiesEveryFilesystem(t *testing.T) {
	cases := []struct {
		typ   string
		magic int64
		local bool
	}{
		{"ext4", unix.EXT4_SUPER_MAGIC, true},
		{"xfs", unix.XFS_SUPER_MAGIC, true},
		{"btrfs", unix.BTRFS_SUPER_MAGIC, true},
		{"zfs", 0x2fc12fc1, true},
		{"tmpfs", unix.TMPFS_MAGIC, true},
		{"f2fs", unix.F2FS_SUPER_MAGIC, true},
		{"nfs", unix.NFS_SUPER_MAGIC, false},
		{"nfs4", unix.NFS_SUPER_MAGIC, false},
		{"cifs", unix.CIFS_SUPER_MAGIC, false},
		{"smb3", unix.SMB2_SUPER_MAGIC, false},
		{"fuse.sshfs", unix.FUSE_SUPER_MAGIC, false},
		{"fuseblk", unix.FUSE_SUPER_MAGIC, false},
		{"overlay", unix.OVERLAYFS_SUPER_MAGIC, false},
		{"9p", unix.V9FS_MAGIC, false},
		{"ceph", unix.CEPH_SUPER_MAGIC, false},
		{"unknownfs", 0x1234, false},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			dir := t.TempDir()
			fakeMounts(t, map[uint64]string{mountOfPath(t, dir): c.typ}, map[string]int64{c.typ: c.magic})
			d := openTestRoot(t, dir, kindHome)
			err := lockScope(d)
			if c.local && err != nil {
				t.Errorf("lockScope = %v, want local", err)
			}
			if !c.local && !errors.Is(err, ErrUnproven) {
				t.Errorf("lockScope = %v, want ErrUnproven", err)
			}
		})
	}
}

func TestAuthority_HoldsOnlyWithEveryCondition(t *testing.T) {
	t.Run("claimed, local, bound, alone", func(t *testing.T) {
		r := newAuthRoots(t)
		asLocal(t, r.cfg)
		newFakeClock(t)
		if err := openTestAuthority(t, r, true).check(); err != nil {
			t.Errorf("check = %v, want nil", err)
		}
	})
	t.Run("unclaimed", func(t *testing.T) {
		r := newAuthRoots(t)
		asLocal(t, r.cfg)
		newFakeClock(t)
		wantNotExclusive(t, openTestAuthority(t, r, false).check(), reasonUnclaimed)
	})
	for _, typ := range []string{"nfs", "cifs", "fuse.sshfs", "overlay", "unknownfs"} {
		t.Run("both roots on "+typ, func(t *testing.T) {
			r := newAuthRoots(t)
			fakeMounts(t, map[uint64]string{mountOfPath(t, r.cfg): typ}, map[string]int64{typ: unix.NFS_SUPER_MAGIC})
			newFakeClock(t)
			wantNotExclusive(t, openTestAuthority(t, r, true).check(), reasonUnproven)
		})
	}
	t.Run("a work dir on an unproven mount", func(t *testing.T) {
		r := newAuthRoots(t)
		work := t.TempDir()
		asLocal(t, r.cfg)
		newFakeClock(t)
		a := openTestAuthority(t, r, true)
		wd := openTestRoot(t, work, kindWork)
		// The temp dirs share a mount, so move the work dir's descriptor to a mount mountinfo does not list.
		prev := statx
		statx = func(fd int, path string, flags, mask int, st *unix.Statx_t) error {
			err := prev(fd, path, flags, mask, st)
			if fd == wd.fd {
				st.Mnt_id += 1 << 40
			}
			return err
		}
		t.Cleanup(func() { statx = prev })
		ne := wantNotExclusive(t, a.check(wd), reasonUnproven)
		if ne.Root != work {
			t.Errorf("root = %q, want the work dir %q", ne.Root, work)
		}
		if err := a.check(); err != nil {
			t.Errorf("check without the work dir = %v, want nil", err)
		}
	})
}

func TestAuthority_AVolatileConfigBesideADurableHomeRemovesNothing(t *testing.T) {
	shm, err := os.MkdirTemp("/dev/shm", "marotte-authority-")
	if err != nil {
		t.Skipf("no /dev/shm: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shm) })
	r := authRoots{cfg: shm, home: t.TempDir()}
	cfgMnt, homeMnt := mountOfPath(t, r.cfg), mountOfPath(t, r.home)
	if cfgMnt == homeMnt {
		t.Skip("/dev/shm and the temp dir share a mount")
	}
	fakeMounts(t, map[uint64]string{cfgMnt: "tmpfs", homeMnt: "ext4"}, localTypes)
	newFakeClock(t)
	logs := captureLogs(t)
	a := openTestAuthority(t, r, true)
	wantNotExclusive(t, a.check(), reasonVolatile)
	wantNotExclusive(t, a.check(), reasonVolatile)
	if n := strings.Count(logs.String(), "does not survive a reboot"); n != 1 {
		t.Errorf("volatile WARN logged %d times, want once:\n%s", n, logs)
	}
	t.Run("both volatile", func(t *testing.T) {
		fakeMounts(t, map[uint64]string{cfgMnt: "tmpfs", homeMnt: "tmpfs"}, localTypes)
		if err := a.check(); err != nil {
			t.Errorf("check = %v, want nil", err)
		}
	})
}

func TestAuthority_TheHomeIsBoundToOneInstallation(t *testing.T) {
	newFakeClock(t)
	base := t.TempDir()
	home := filepath.Join(base, "home")
	cfgA, cfgB := filepath.Join(base, "a"), filepath.Join(base, "b")
	for _, d := range []string{home, cfgA, cfgB} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	asLocal(t, base)

	a := openTestAuthority(t, authRoots{cfg: cfgA, home: home}, true)
	if err := a.check(); err != nil {
		t.Fatalf("A check = %v, want nil", err)
	}
	install, err := os.ReadFile(filepath.Join(cfgA, installName))
	if err != nil {
		t.Fatal(err)
	}
	owner, err := os.ReadFile(filepath.Join(home, ownerName))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"v":1,"install":"` + string(install) + `"}`; string(owner) != want {
		t.Errorf("owner record = %s, want %s", owner, want)
	}
	a.Close()

	t.Run("the install record is made once", func(t *testing.T) {
		again := openTestAuthority(t, authRoots{cfg: cfgA, home: home}, true)
		if again.install != string(install) {
			t.Errorf("install = %q, want the first %q", again.install, install)
		}
		if err := again.check(); err != nil {
			t.Errorf("check = %v, want nil", err)
		}
		for _, p := range []string{filepath.Join(cfgA, installName+nextSuffix), filepath.Join(home, ownerName+nextSuffix)} {
			if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a stage is left at %s: %v", p, err)
			}
		}
	})
	t.Run("another installation's config on the same home", func(t *testing.T) {
		logs := captureLogs(t)
		b := openTestAuthority(t, authRoots{cfg: cfgB, home: home}, true)
		wantNotExclusive(t, b.check(), reasonForeignHome)
		wantNotExclusive(t, b.check(), reasonForeignHome)
		if n := strings.Count(logs.String(), "belongs to another marotte installation"); n != 1 {
			t.Errorf("foreign-home WARN logged %d times, want once:\n%s", n, logs)
		}
		got, err := os.ReadFile(filepath.Join(home, ownerName))
		if err != nil || string(got) != string(owner) {
			t.Errorf("owner record = %s, %v; want it unchanged", got, err)
		}
	})
	for _, body := range []string{"", "{", `{"v":2,"install":"` + string(install) + `"}`, `{"v":1,"install":"x"}`, `{"v":1,"install":"` + string(install) + `","extra":1}`} {
		t.Run("a malformed owner record "+strconv.Quote(body), func(t *testing.T) {
			h := t.TempDir()
			mustWrite(t, filepath.Join(h, ownerName), body)
			c := openTestAuthority(t, authRoots{cfg: cfgA, home: h}, true)
			wantNotExclusive(t, c.check(), reasonBadOwner)
			got, err := os.ReadFile(filepath.Join(h, ownerName))
			if err != nil || string(got) != body {
				t.Errorf("owner record = %q, %v; want it never rewritten", got, err)
			}
		})
	}
	t.Run("a stage left by a crash is not the record", func(t *testing.T) {
		h := t.TempDir()
		mustWrite(t, filepath.Join(h, ownerName+nextSuffix), "torn")
		c := openTestAuthority(t, authRoots{cfg: cfgA, home: h}, true)
		if err := c.check(); err != nil {
			t.Errorf("check = %v, want nil", err)
		}
		got, err := os.ReadFile(filepath.Join(h, ownerName))
		if err != nil || !strings.Contains(string(got), string(install)) {
			t.Errorf("owner record = %q, %v; want this install", got, err)
		}
	})
}

func TestAuthority_AStaleBeatWithThisProcessesPidIsDead(t *testing.T) {
	for _, step := range []time.Duration{0, 30 * 24 * time.Hour, -30 * 24 * time.Hour} {
		t.Run("wall moved "+step.String(), func(t *testing.T) {
			r := newAuthRoots(t)
			asLocal(t, r.cfg)
			clock := newFakeClock(t)
			a := openTestAuthority(t, r, true)
			stale := a.install + "-" + hostID() + "-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(startNanos-int64(time.Hour), 10) + beatSuffix
			if stale == a.beats.name {
				t.Fatal("the planted beat has this process's own name")
			}
			p := plantBeat(t, r.home, stale, clock.wall.Add(-10*time.Minute))
			clock.wall = clock.wall.Add(step)

			ne := wantNotExclusive(t, a.check(), reasonLiveBeat)
			if ne.RetryIn <= 0 || ne.RetryIn > beatDeadAfter {
				t.Errorf("RetryIn = %v, want within %v", ne.RetryIn, beatDeadAfter)
			}
			clock.boot += beatDeadAfter - time.Second
			wantNotExclusive(t, a.check(), reasonLiveBeat)
			clock.boot += 2 * time.Second
			if err := a.check(); err != nil {
				t.Errorf("check after %v unchanged = %v, want nil", beatDeadAfter, err)
			}
			_, err := os.Lstat(p)
			if gone := errors.Is(err, os.ErrNotExist); gone != (step > 0) {
				t.Errorf("stale beat removed = %v (err %v), want %v: only a mtime more than %v behind the wall goes", gone, err, step > 0, beatStaleAfter)
			}
		})
	}
	t.Run("a beat renewed during the watch stays live", func(t *testing.T) {
		r := newAuthRoots(t)
		asLocal(t, r.cfg)
		clock := newFakeClock(t)
		a := openTestAuthority(t, r, true)
		p := plantBeat(t, r.cfg, "other-host-8-1"+beatSuffix, clock.wall.Add(-10*time.Minute))
		wantNotExclusive(t, a.check(), reasonLiveBeat)
		clock.boot += 100 * time.Second
		touch := clock.wall.Add(-9 * time.Minute)
		if err := os.Chtimes(p, touch, touch); err != nil {
			t.Fatal(err)
		}
		wantNotExclusive(t, a.check(), reasonLiveBeat)
		clock.boot += 100 * time.Second
		wantNotExclusive(t, a.check(), reasonLiveBeat)
		clock.boot += beatDeadAfter
		if err := a.check(); err != nil {
			t.Errorf("check once the renewals stopped = %v, want nil", err)
		}
	})
	t.Run("an unclaimed process never unlinks a dead beat", func(t *testing.T) {
		r := newAuthRoots(t)
		asLocal(t, r.cfg)
		clock := newFakeClock(t)
		a := openTestAuthority(t, r, false)
		p := plantBeat(t, r.home, "other-host-8-1"+beatSuffix, clock.wall.Add(-48*time.Hour))
		_ = a.beats.foreign(a)
		clock.boot += 2 * beatDeadAfter
		if err := a.beats.foreign(a); err != nil {
			t.Errorf("foreign = %v, want the beat dead", err)
		}
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("dead beat: %v, want it left by an unclaimed process", err)
		}
	})
	t.Run("the live-beat WARN is once per beat", func(t *testing.T) {
		r := newAuthRoots(t)
		asLocal(t, r.cfg)
		clock := newFakeClock(t)
		logs := captureLogs(t)
		a := openTestAuthority(t, r, true)
		plantBeat(t, r.home, "x-h-1-1"+beatSuffix, clock.wall)
		plantBeat(t, r.cfg, "y-h-1-1"+beatSuffix, clock.wall)
		for range 3 {
			wantNotExclusive(t, a.check(), reasonLiveBeat)
		}
		if n := strings.Count(logs.String(), "running on this config folder or kiro-cli home"); n != 2 {
			t.Errorf("live-beat WARN logged %d times, want once per beat (2):\n%s", n, logs)
		}
	})
}

func TestAuthority_AnUnclaimedMarotteRenewsBeforeItsWrite(t *testing.T) {
	r := newAuthRoots(t)
	asLocal(t, r.cfg)
	clock := newFakeClock(t)
	a := openTestAuthority(t, r, false)
	own := []string{filepath.Join(r.cfg, beatsDirName, a.beats.name), filepath.Join(r.home, beatsDirName, a.beats.name)}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	setOld := func() {
		for _, p := range own {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	mtimes := func() []time.Time {
		var out []time.Time
		for _, p := range own {
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, st.ModTime())
		}
		return out
	}

	setOld()
	clock.boot += 10 * time.Second
	if err := a.beats.RenewIfStale(); err != nil {
		t.Fatal(err)
	}
	for i, m := range mtimes() {
		if !m.Equal(old) {
			t.Errorf("beat %s renewed 10 s after the last renewal: mtime %v", own[i], m)
		}
	}

	clock.boot += 3 * time.Minute
	if err := a.beats.RenewIfStale(); err != nil {
		t.Fatal(err)
	}
	for i, m := range mtimes() {
		if !m.After(old) {
			t.Errorf("beat %s not renewed before a write 3 minutes after the last renewal: mtime %v", own[i], m)
		}
	}
}

func TestAuthority_BeatsRenewUnderTheirNameAndGoAtClose(t *testing.T) {
	r := newAuthRoots(t)
	asLocal(t, r.cfg)
	newFakeClock(t)
	a, err := OpenAuthority(AuthorityConfig{ConfigDir: r.cfg, KiroHome: r.home, Claimed: true})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(r.home, beatsDirName, a.beats.name)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, p, "stranger")
	if err := a.beats.renew(); err != nil {
		t.Fatalf("renew across a replaced name: %v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) != 0 {
		t.Errorf("beat after renewal = %q, %v; want a fresh empty beat", b, err)
	}
	if err := a.beats.renew(); err != nil {
		t.Errorf("second renew = %v, want nil on the re-created beat", err)
	}
	a.Close()
	for _, root := range []string{r.cfg, r.home} {
		if _, err := os.Lstat(filepath.Join(root, beatsDirName, a.beats.name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("beat in %s after Close: %v, want it unlinked", root, err)
		}
	}
}

func TestAuthority_TheRetentionLockExcludesAcrossDescriptors(t *testing.T) {
	r := newAuthRoots(t)
	asLocal(t, r.cfg)
	cfg := openTestRoot(t, r.cfg, kindConfig)
	l, err := OpenRetentionLock(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRetentionLock(cfg); err != nil {
		t.Errorf("a second open = %v, want the existing file reused", err)
	}
	ctx := t.Context()
	releaseA, err := l.Shared(ctx)
	if err != nil {
		t.Fatal(err)
	}
	releaseB, err := l.Shared(ctx)
	if err != nil {
		t.Fatalf("a second shared holder: %v", err)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := l.Exclusive(short); !errors.Is(err, ErrRetentionLock) {
		t.Errorf("exclusive while shared is held = %v, want ErrRetentionLock at the deadline", err)
	}
	releaseA()
	got := make(chan error, 1)
	go func() {
		release, err := l.Exclusive(ctx)
		if err == nil {
			release()
		}
		got <- err
	}()
	time.Sleep(30 * time.Millisecond)
	select {
	case err := <-got:
		t.Fatalf("exclusive answered %v while a shared holder remained", err)
	default:
	}
	releaseB()
	if err := <-got; err != nil {
		t.Errorf("exclusive after every shared holder left = %v", err)
	}

	t.Run("an unproven config root acknowledges nothing", func(t *testing.T) {
		dir := t.TempDir()
		fakeMounts(t, map[uint64]string{mountOfPath(t, dir): "nfs"}, map[string]int64{"nfs": unix.NFS_SUPER_MAGIC})
		d := openTestRoot(t, dir, kindConfig)
		if _, err := OpenRetentionLock(d); !errors.Is(err, ErrRetentionLock) {
			t.Errorf("OpenRetentionLock on nfs = %v, want ErrRetentionLock", err)
		}
	})
}
