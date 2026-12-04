package agent

// A hook toggle names the exact entry the page showed, by the identity steering.HookEntryIDs gives
// it from the file's bytes, and the server checks that identity under the file's lock both before
// and after KAS writes the flag. KAS's setEnabled writes hooks[N] of whatever the file holds, so
// without the check a file changed between the page's read and the click would have its other
// entry toggled.

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cplieger/marotte/internal/keyedlock"
	"golang.org/x/sys/unix"
)

// maxHookFileBytes bounds one hook file read; KAS's own hook documents are a few KiB.
const maxHookFileBytes = 1 << 20

// jsonNull is JSON's null literal, as a raw value spells it.
const jsonNull = "null"

var (
	// errHookFileOutOfReach is a hook id naming a file outside the two hook folders.
	errHookFileOutOfReach = errors.New("hook file is outside the hook folders")
	// errHookFileTooLarge is a hook document past maxHookFileBytes.
	errHookFileTooLarge = errors.New("hook file is too large")
	// errHookFileNotRegular is a hook path holding something other than a regular file.
	errHookFileNotRegular = errors.New("hook file is not a regular file")
)

// hookFileLocks orders marotte's toggles of one hook file, so a check and the write it guards are
// never split by another toggle. The list read takes no lock: it only reports.
type hookFileLocks struct {
	l keyedlock.Locks[string]
}

func (l *hookFileLocks) lock(abs string) func() {
	return l.l.Lock(abs)
}

// hookFileOf splits a KAS hook id `<abs file>#hook-N` into its file and index; ok is false for an
// id that names no file, such as an agent profile's.
func hookFileOf(kasID string) (file string, index int, ok bool) {
	// One split, at the last delimiter, so a file named "team#hook-v2.json" keeps its own name.
	file, _, found := strings.CutLast(kasID, "#hook-")
	index = hookIndexOf(kasID)
	if !found || index < 0 || !filepath.IsAbs(file) || filepath.Clean(file) != file {
		return "", 0, false
	}
	return file, index, true
}

// readHookFile reads abs, which must be a .json file directly in workDir's or HOME's .kiro/hooks
// folder, through that folder's trusted root (hookFolderOpen) and as a regular file (readLeaf).
func readHookFile(workDir, abs string) ([]byte, error) {
	folder, name, err := hookFolderOpen(workDir, abs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = folder.Close() }()
	data, _, err := readLeaf(folder, name)
	return data, err
}

// hookFolderOpen is abs's hooks folder, opened through the workspace's or HOME's root so no link
// leads out of it, and abs's name in it.
func hookFolderOpen(workDir, abs string) (*os.File, string, error) {
	dir, name := filepath.Split(filepath.Clean(abs))
	dir = filepath.Clean(dir)
	if !strings.HasSuffix(name, ".json") || strings.ContainsRune(name, '/') {
		return nil, "", errHookFileOutOfReach
	}
	base := ""
	switch home, err := os.UserHomeDir(); {
	case workDir != "" && dir == filepath.Join(workDir, ".kiro", "hooks"):
		base = workDir
	case err == nil && home != "" && dir == filepath.Join(home, ".kiro", "hooks"):
		base = home
	default:
		return nil, "", errHookFileOutOfReach
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = root.Close() }()
	folder, err := root.Open(filepath.Join(".kiro", "hooks"))
	if err != nil {
		return nil, "", err
	}
	if fi, err := folder.Stat(); err != nil || !fi.IsDir() {
		_ = folder.Close()
		return nil, "", errHookFileOutOfReach
	}
	return folder, name, nil
}

// readLeaf reads name in folder: a regular file, opened without following a link and without
// blocking on a FIFO, of at most maxHookFileBytes. It answers the file's permission bits too.
func readLeaf(folder *os.File, name string) (data []byte, perm os.FileMode, err error) {
	fd, err := unix.Openat(int(folder.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, 0, &os.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, errHookFileNotRegular
	}
	data, err = io.ReadAll(io.LimitReader(f, maxHookFileBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxHookFileBytes {
		return nil, 0, errHookFileTooLarge
	}
	return data, fi.Mode().Perm(), nil
}
