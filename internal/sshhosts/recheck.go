package sshhosts

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

var (
	errSSHDirMoved        = errors.New("~/.ssh now points somewhere else; reload Settings")
	errChangedDuringCheck = errors.New("the ssh config changed while marotte was checking it")
)

// changedDuringCheckError names the first file, relative to ~/.ssh when it lies there, that differs from the walk;
// Published is set when marotte.conf was already published and config was left untouched.
type changedDuringCheckError struct {
	File      string
	Published bool
}

func (e *changedDuringCheckError) Error() string {
	return errChangedDuringCheck.Error() + ": " + e.File
}

func (e *changedDuringCheckError) Unwrap() error { return errChangedDuringCheck }

// recheck runs just before a publication: the pathname ~/.ssh must still name the directory marotte holds, and
// a fresh walk with the same overlay must record the same files and Include matches as snap, CHECKPERM included.
func (s *Service) recheck(ctx context.Context, snap *snapshot, overlay map[string][]byte) error {
	return s.recheckFrom(ctx, snap, overlay, "")
}

// recheckFrom is recheck accepting created, a directory the publication itself made, as newly recorded.
func (s *Service) recheckFrom(ctx context.Context, snap *snapshot, overlay map[string][]byte, created string) error {
	s.beforeRecheck()
	if moved, err := s.dirMoved(); err != nil || moved {
		return errors.Join(errSSHDirMoved, err)
	}
	again, err := walkSnapshot(ctx, s.walkInput(overlay))
	if err != nil {
		file := ""
		if un, ok := errors.AsType[*unsupportedError](err); ok {
			file = un.File
		}
		if ur, ok := errors.AsType[*unreadableFileError](err); ok {
			file = ur.File
		}
		return &changedDuringCheckError{File: s.rel(file)}
	}
	if p, differ := snapshotDiff(snap, again, created); differ {
		return &changedDuringCheckError{File: s.rel(p)}
	}
	return nil
}

// recheckPublished is the re-check between marotte.conf's publication and the Include write: marotte.conf must hold
// the published bytes and every other file must still match snap.
func (s *Service) recheckPublished(ctx context.Context, root *os.Root, snap *snapshot, overlay map[string][]byte) error {
	got, _, err := readConfigFile(ctx, root, managedName)
	if err != nil || !bytes.Equal(got, overlay[s.dir+"/"+managedName]) {
		return &changedDuringCheckError{File: managedName, Published: true}
	}
	if err := s.recheckFrom(ctx, snap, overlay, filepath.Dir(filepath.Join(s.dir, managedName))); err != nil {
		if cd, ok := errors.AsType[*changedDuringCheckError](err); ok {
			cd.Published = true
		}
		return err
	}
	return nil
}

// dirMoved reports whether stat of the pathname, following the relocation symlink as ssh does, names another
// object than the locked descriptor.
func (s *Service) dirMoved() (bool, error) {
	held, err := s.d.f.Stat()
	if err != nil {
		return false, err
	}
	now, err := os.Stat(s.dir)
	if err != nil {
		return true, nil //nolint:nilerr // a missing ~/.ssh is a moved one
	}
	return !os.SameFile(held, now), nil
}

// snapshotDiff is the first path whose record differs between a and b, a file present in only one included. A
// directory b records under the path created and a does not record at all is the one the publication made.
func snapshotDiff(a, b *snapshot, created string) (string, bool) {
	// A file two Include lines match is recorded twice; the Include comparison below catches a changed count.
	inB := make(map[string]*snapFile, len(b.files))
	for i := range b.files {
		inB[b.files[i].Path] = &b.files[i]
	}
	inA := make(map[string]bool, len(a.files))
	for i := range a.files {
		f := &a.files[i]
		inA[f.Path] = true
		if g, ok := inB[f.Path]; !ok || !sameRecord(f, g) {
			return f.Path, true
		}
	}
	for i := range b.files {
		if !inA[b.files[i].Path] {
			return b.files[i].Path, true
		}
	}
	// Equal file records give equal Include lines, so the two lists pair up one to one.
	for i := range min(len(a.includes), len(b.includes)) {
		x, y := &a.includes[i], &b.includes[i]
		if x.Pattern != y.Pattern || !slices.Equal(x.Dirs, withoutCreated(x.Dirs, y.Dirs, created)) || !slices.Equal(a.paths(x.Matches), b.paths(y.Matches)) {
			return a.files[x.File].Path, true
		}
	}
	return "", false
}

// withoutCreated is got without created's record when want has none for it.
func withoutCreated(want, got []snapDir, created string) []snapDir {
	if created == "" || slices.ContainsFunc(want, func(d snapDir) bool { return d.Path == created }) {
		return got
	}
	return slices.DeleteFunc(slices.Clone(got), func(d snapDir) bool { return d.Path == created })
}

func sameRecord(f, g *snapFile) bool {
	return f.Target == g.Target && f.Dev == g.Dev && f.Ino == g.Ino && f.Size == g.Size &&
		sameTime(f.Mtime, g.Mtime) && f.Sum == g.Sum && f.UID == g.UID && f.Mode == g.Mode
}

func sameTime(a, b syscall.Timespec) bool { return a.Sec == b.Sec && a.Nsec == b.Nsec }

func (snap *snapshot) paths(idx []int) []string {
	out := make([]string, len(idx))
	for i, n := range idx {
		out[i] = snap.files[n].Path
	}
	return out
}
