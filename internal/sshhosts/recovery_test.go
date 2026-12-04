package sshhosts

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// fdPath is the path a descriptor names.
func fdPath(t *testing.T, fd int) string {
	t.Helper()
	p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// countingFS is osFS that records the path of every unlink and rename source.
type countingFS struct {
	osFS
	t       *testing.T
	touched []string
	syncs   []string
}

func (c *countingFS) Unlinkat(dirfd int, name string, flags int) error {
	c.touched = append(c.touched, filepath.Join(fdPath(c.t, dirfd), name))
	return c.osFS.Unlinkat(dirfd, name, flags)
}

func (c *countingFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	c.touched = append(c.touched, filepath.Join(fdPath(c.t, olddirfd), oldname))
	return c.osFS.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
}

func (c *countingFS) Fsync(fd int) error {
	c.syncs = append(c.syncs, fdPath(c.t, fd))
	return c.osFS.Fsync(fd)
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// recoveryFixture is an established .marotte under a temp SSH directory.
func recoveryFixture(t *testing.T, seams PrivSeams) (dir string, d *Dir, p *privDir) {
	t.Helper()
	dir = t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d = openTestDir(t, dir)
	p, err := openPrivate(d, os.Getuid(), seams)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return dir, d, p
}

func hasIssue(issues []recoveryIssue, subject, detail string) bool {
	return slices.Contains(issues, recoveryIssue{subject: subject, detail: detail})
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

const (
	runID = "0123456789abcdef"
	txID  = "fedcba9876543210"
)

func TestRecoveryRunAndTx(t *testing.T) {
	t.Run("valid run directory removed", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{
			".marotte/run/" + runID + "/ssh-0.log": "a", ".marotte/run/" + runID + "/ssh-1.log": "b",
			".marotte/run/" + runID + "/captured": "c",
		})
		issues := p.recoverPrivate(d, osFS{})
		if exists(filepath.Join(dir, ".marotte/run", runID)) {
			t.Error("valid run directory still present")
		}
		if len(issues) != 0 {
			t.Errorf("issues = %+v, want none", issues)
		}
	})
	for _, tc := range []struct{ name, entry string }{
		{"foo", "foo"}, {"op.conf", "op.conf"}, {"snap dir", "snap/x"}, {"leading zero log", "ssh-00.log"},
	} {
		t.Run("run holding "+tc.name+" quarantined", func(t *testing.T) {
			dir, d, p := recoveryFixture(t, PrivSeams{})
			writeTree(t, dir, map[string]string{".marotte/run/" + runID + "/" + tc.entry: "x"})
			issues := p.recoverPrivate(d, osFS{})
			if !exists(filepath.Join(dir, ".marotte/recovered", runID, tc.entry)) {
				t.Errorf("%s not moved to recovered/", tc.entry)
			}
			if !hasIssue(issues, ".marotte/recovered/"+runID, detailUnknown) {
				t.Errorf("issues = %+v, want recovered/%s reported", issues, runID)
			}
		})
	}
	t.Run("run symlink quarantined, target untouched", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{"id_ed25519": "PRIVATE"})
		run := filepath.Join(dir, ".marotte/run", runID)
		if err := os.Mkdir(run, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../../id_ed25519", filepath.Join(run, "ssh-0.log")); err != nil {
			t.Fatal(err)
		}
		issues := p.recoverPrivate(d, osFS{})
		if b, err := os.ReadFile(filepath.Join(dir, "id_ed25519")); err != nil || string(b) != "PRIVATE" {
			t.Errorf("symlink target = %q, %v", b, err)
		}
		if !hasIssue(issues, ".marotte/recovered/"+runID, detailUnknown) {
			t.Errorf("issues = %+v", issues)
		}
	})
	t.Run("key staging removed, nothing published", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/tx/" + txID + "/k/id": "k", ".marotte/tx/" + txID + "/k/id.pub": "p"})
		issues := p.recoverPrivate(d, osFS{})
		if exists(filepath.Join(dir, ".marotte/tx", txID)) {
			t.Error("tx staging still present")
		}
		if exists(filepath.Join(dir, keysDirName)) {
			t.Error("a key appeared under marotte-keys/")
		}
		if len(issues) != 0 {
			t.Errorf("issues = %+v", issues)
		}
	})
	t.Run("config.out moved into slot 1 and reported", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/tx/" + txID + "/config.out": "Host editor\n"})
		issues := p.recoverPrivate(d, osFS{})
		slot := "config." + txID + ".1"
		if b, err := os.ReadFile(filepath.Join(dir, ".marotte/displaced", slot)); err != nil || string(b) != "Host editor\n" {
			t.Errorf("slot 1 = %q, %v", b, err)
		}
		if exists(filepath.Join(dir, ".marotte/tx", txID)) {
			t.Error("emptied tx directory still present")
		}
		if !hasIssue(issues, ".marotte/displaced/"+slot, detailInterrupted) {
			t.Errorf("issues = %+v", issues)
		}
	})
	t.Run("config.new after a deleted slot takes the next number", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{
			".marotte/tx/" + txID + "/config.new": "T\n", ".marotte/displaced/config." + txID + ".2": "B1\n",
		})
		p.recoverPrivate(d, osFS{})
		if b, err := os.ReadFile(filepath.Join(dir, ".marotte/displaced/config."+txID+".3")); err != nil || string(b) != "T\n" {
			t.Errorf("slot 3 = %q, %v", b, err)
		}
	})
	t.Run("stray tx entry quarantined", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/tx/" + txID + "/stray": "s"})
		issues := p.recoverPrivate(d, osFS{})
		if !exists(filepath.Join(dir, ".marotte/recovered", txID, "stray")) {
			t.Error("stray not moved to recovered/")
		}
		if !hasIssue(issues, ".marotte/recovered/"+txID, detailUnknown) {
			t.Errorf("issues = %+v", issues)
		}
	})
}

func TestRecoveryLeavesUserFiles(t *testing.T) {
	dir, d, p := recoveryFixture(t, PrivSeams{})
	outside := filepath.Join(t.TempDir(), "outside")
	writeTree(t, dir, map[string]string{
		".del-personal": "a", ".deleted-backup/f": "b", ".import-y": "c", "config.marotte-z": "d",
	})
	if err := os.WriteFile(outside, []byte("o"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, ".gen-x")); err != nil {
		t.Fatal(err)
	}
	before := treeOf(t, dir)
	p.recoverPrivate(d, osFS{})
	after := treeOf(t, dir)
	for path, v := range before {
		if strings.Contains(path, "/.marotte") {
			continue
		}
		if after[path] != v {
			t.Errorf("%s = %q, want %q", path, after[path], v)
		}
	}
}

func TestRecoveryRefusesMountCrossing(t *testing.T) {
	const siblingID = "aaaaaaaaaaaaaaaa"
	seams := PrivSeams{
		Openat2: func(dirfd int, name string, how *unix.OpenHow) (int, error) {
			if name == runID && strings.HasSuffix(readlinkFD(dirfd), "/.marotte/run") {
				return -1, unix.EXDEV
			}
			return unix.Openat2(dirfd, name, how)
		},
		MountID: func(fd int) (uint64, error) {
			id, err := statxMountID(fd)
			if strings.HasSuffix(readlinkFD(fd), "/tx/"+txID+"/k") {
				return id + 1, err
			}
			return id, err
		},
	}
	dir, d, p := recoveryFixture(t, seams)
	writeTree(t, dir, map[string]string{
		".marotte/run/" + runID + "/ssh-0.log":     "a",
		".marotte/run/" + siblingID + "/ssh-0.log": "b",
		".marotte/tx/" + txID + "/k/id":            "k",
		".marotte/tx/" + txID + "/k/id.pub":        "p",
	})
	fs := &countingFS{t: t}
	issues := p.recoverPrivate(d, fs)
	for _, touched := range fs.touched {
		if strings.Contains(touched, "/run/"+runID) || strings.Contains(touched, "/tx/"+txID) {
			t.Errorf("destructive call reached %s", touched)
		}
	}
	if !exists(filepath.Join(dir, ".marotte/run", runID, "ssh-0.log")) || !exists(filepath.Join(dir, ".marotte/tx", txID, "k/id")) {
		t.Error("a mounted subtree lost a file")
	}
	for _, s := range []string{".marotte/run/" + runID, ".marotte/tx/" + txID} {
		if !hasIssue(issues, s, detailMount) {
			t.Errorf("issues = %+v, want %s reported mount", issues, s)
		}
	}
	if exists(filepath.Join(dir, ".marotte/run", siblingID)) {
		t.Error("sibling valid run directory not removed")
	}

	t.Run("no openat2 removes nothing", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{Openat2: func(int, string, *unix.OpenHow) (int, error) { return -1, unix.ENOSYS }})
		writeTree(t, dir, map[string]string{".marotte/run/" + runID + "/ssh-0.log": "a"})
		fs := &countingFS{t: t}
		issues := p.recoverPrivate(d, fs)
		if len(fs.touched) != 0 {
			t.Errorf("destructive calls = %v, want none", fs.touched)
		}
		if !hasIssue(issues, ".marotte", detailMount) {
			t.Errorf("issues = %+v", issues)
		}
	})
}

func readlinkFD(fd int) string {
	p, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	return p
}

func TestRecoveryIgnoresRestoredTx(t *testing.T) {
	src, _, _ := recoveryFixture(t, PrivSeams{})
	writeTree(t, src, map[string]string{".marotte/tx/" + txID + "/k/id": "k", ".marotte/tx/" + txID + "/k/id.pub": "p"})
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".marotte"), 0o700); err != nil {
		t.Fatal(err)
	}
	copyTree(t, filepath.Join(src, ".marotte"), filepath.Join(dir, ".marotte"))
	if err := os.Mkdir(filepath.Join(dir, keysDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	d := openTestDir(t, dir)
	p, err := openPrivate(d, os.Getuid(), PrivSeams{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	p.recoverPrivate(d, osFS{})
	if exists(filepath.Join(dir, keysDirName, "restored")) || exists(filepath.Join(dir, keysDirName, txKeyDir)) {
		t.Error("a restored staging was published")
	}
	if exists(filepath.Join(dir, ".marotte/tx", txID)) {
		t.Error("restored staging not removed")
	}
}

func TestRecoverySyncsBeforeRemoving(t *testing.T) {
	dir, d, p := recoveryFixture(t, PrivSeams{})
	writeTree(t, dir, map[string]string{
		keysDirName + "/work/id": "k", keysDirName + "/work/id.pub": "p",
		".marotte/tx/" + txID + "/k/id": "k2",
	})
	fs := &countingFS{t: t}
	p.recoverPrivate(d, fs)
	keys := slices.Index(fs.syncs, filepath.Join(fdPath(t, int(d.f.Fd())), keysDirName))
	if keys < 0 {
		t.Fatalf("marotte-keys/ never synced; syncs = %v", fs.syncs)
	}
	if len(fs.touched) == 0 {
		t.Fatal("staging not removed")
	}
	first := slices.IndexFunc(fs.syncs, func(s string) bool { return strings.Contains(s, "/tx/") })
	if first >= 0 && first < keys {
		t.Errorf("tx synced before marotte-keys/: %v", fs.syncs)
	}
}
