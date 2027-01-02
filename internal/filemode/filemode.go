// Package filemode makes a file's mode a fact rather than a request. A mode argument goes through
// umask and inheritable ACLs (an nfs4acl dataset stores 0660 for 0o600), so everything here reads
// the mode off a DESCRIPTOR.
package filemode

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cplieger/go/core/filesafe"
)

// EnforceFile makes the regular file at path carry want and returns the mode the FILESYSTEM stored.
// filesafe.EnforceMode fchmods and fstats ONE descriptor and refuses a mismatch with
// filesafe.ErrModeNotStored.
// O_NOFOLLOW makes the kernel refuse a symlink planted at the name, and one descriptor cannot be
// redirected by a later rename. O_NONBLOCK must stay: these opens run on the boot path, where a
// FIFO at the name would block open(2) forever. A file already carrying want is left alone, so a
// read-only bind mount does not warn every boot.
func EnforceFile(path string, want os.FileMode) (os.FileMode, error) {
	return enforceMode(path, want, 0)
}

// EnforceDir is EnforceFile for a directory: O_DIRECTORY refuses a file or FIFO at the name. The
// comparison includes setgid on purpose: a setgid parent gives the bit unasked, which is a real
// request-versus-disk difference.
func EnforceDir(path string, want os.FileMode) (os.FileMode, error) {
	return enforceMode(path, want, syscall.O_DIRECTORY)
}

// enforceMode holds the shared sequence: open without following, read the mode
// off the descriptor, and ask only when the answer is wrong.
func enforceMode(path string, want os.FileMode, extraFlags int) (os.FileMode, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|extraFlags, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if stored := chmodBits(fi.Mode()); stored == chmodBits(want) {
		return stored, nil
	}
	return filesafe.EnforceMode(f, want)
}

// EnforceKeyFile is EnforceFile at 0600 for a file that holds a credential. On a disk that keeps a
// wider mode it refuses only a file others can change, and logs one everybody can read: who else
// can read the file is the user's choice.
func EnforceKeyFile(path string) error {
	_, err := EnforceFile(path, 0o600)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return judgeKept(path, err)
}

// judgeKept answers refusal, why path could not be made 0600, unless path is a file only its owner
// can change.
func judgeKept(path string, refusal error) error {
	fi, err := os.Lstat(path)
	if err != nil || !onlyOwnerChanges(fi) {
		return refusal
	}
	warnReadable(path, fi)
	return nil
}

// warnReadable logs the credential file at path when fi shows that everybody can read it.
func warnReadable(path string, fi fs.FileInfo) {
	if fi.Mode().Perm()&0o004 != 0 {
		slog.Warn("everybody on the host can read this credential file; its disk did not keep mode 0600",
			"file", filepath.Base(path), "mode", fi.Mode().String(),
			"hint", "mount the disk with private modes, such as file_mode=0600 for SMB, or move /config to a local disk")
	}
}

// chmodBits reduces a mode to the bits chmod(2) can set, mirroring the
// comparison filesafe.EnforceMode makes internally so the skip above and the
// library's verdict cannot disagree about what "already correct" means.
func chmodBits(m os.FileMode) os.FileMode {
	return m.Perm() | m&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky)
}

// onlyOwnerChanges reports whether fi is a regular file of this process's user that no group or
// other user can write, with no special bit: the least a credential file must be once the disk has
// kept what it keeps.
func onlyOwnerChanges(fi fs.FileInfo) bool {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return false
	}
	m := fi.Mode()
	return m.IsRegular() && m.Perm()&0o022 == 0 && m&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) == 0
}

// RewriteOptions says how to rewrite an existing regular file of mode perm so
// it keeps its permission bits. An owner-only mode is enforced on the write. Any
// other mode, 0 included since filesafe refuses WithMode(0), comes back as
// restore with chmod true, for the caller to chmod after the write, so a
// directory whose inherited ACL widens new files cannot refuse the save.
func RewriteOptions(perm os.FileMode) (opts []filesafe.WriteOption, restore os.FileMode, chmod bool) {
	if perm != 0 && perm&0o077 == 0 {
		return []filesafe.WriteOption{filesafe.WithMode(perm)}, 0, false
	}
	return nil, perm, true
}
