package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// orderFS is osFS that logs each fsync and rename by the path it reaches, and fails the fsync of failSync.
type orderFS struct {
	osFS
	t        *testing.T
	log      []string
	failSync string
}

func (o *orderFS) Fsync(fd int) error {
	p := fdPath(o.t, fd)
	o.log = append(o.log, "fsync "+p)
	if p == o.failSync {
		return unix.EIO
	}
	return o.osFS.Fsync(fd)
}

func (o *orderFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	o.log = append(o.log, "rename "+filepath.Join(fdPath(o.t, olddirfd), oldname))
	return o.osFS.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
}

func indexOf(log []string, entry string) int {
	for i, e := range log {
		if e == entry {
			return i
		}
	}
	return -1
}

// TestRecoveryMoveSyncsData pins astra design pass 5 item 1 for recovery's Move: the displaced file's own data is
// synced before its slot name is published, and a file whose sync fails stays in its transaction, reported.
func TestRecoveryMoveSyncsData(t *testing.T) {
	for _, name := range []string{txConfigOut, txConfigNew} {
		t.Run(name+" synced before the slot rename", func(t *testing.T) {
			dir, d, p := recoveryFixture(t, PrivSeams{})
			writeTree(t, dir, map[string]string{".marotte/tx/" + txID + "/" + name: "Host editor\n"})
			src, err := filepath.EvalSymlinks(filepath.Join(dir, ".marotte/tx", txID, name))
			if err != nil {
				t.Fatal(err)
			}
			fs := &orderFS{t: t}
			p.recoverPrivate(d, fs)
			syncAt, renameAt := indexOf(fs.log, "fsync "+src), indexOf(fs.log, "rename "+src)
			if renameAt < 0 || syncAt < 0 || syncAt > renameAt {
				t.Errorf("fsync of %s at %d, its rename at %d; log %q", name, syncAt, renameAt, fs.log)
			}
		})
	}
	t.Run("a failed data sync keeps the file in its transaction", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/tx/" + txID + "/" + txConfigOut: "Host editor\n"})
		src, err := filepath.EvalSymlinks(filepath.Join(dir, ".marotte/tx", txID, txConfigOut))
		if err != nil {
			t.Fatal(err)
		}
		fs := &orderFS{t: t, failSync: src}
		issues := p.recoverPrivate(d, fs)
		if b, err := os.ReadFile(src); err != nil || string(b) != "Host editor\n" {
			t.Errorf("config.out = %q, %v", b, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".marotte/displaced/config."+txID+".1")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("slot 1 published after a failed data sync: %v", err)
		}
		if !hasIssue(issues, ".marotte/tx/"+txID+"/"+txConfigOut, detailInterrupted) {
			t.Errorf("issues = %+v", issues)
		}
	})
}
