package kirosession

import (
	"errors"
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// trashFolder detaches a standalone chat or orphan session folder through a folder entry: begin and the folder's
// intent, then settle's folder check, move into the home's trash root, check and free. moved is false when the folder
// was already gone or its check left it in place.
func (r *Reaper) trashFolder(path string) (bool, error) {
	id, bucket := filepath.Base(path), filepath.Base(filepath.Dir(path))
	if filepath.Dir(filepath.Dir(path)) != filepath.Clean(r.sessionsDir) || validName(bucket) != nil || !validSessionID(id) {
		return false, fmt.Errorf("%w: %s is not a session folder of this home", ErrBadName, path)
	}
	if r.journal == nil {
		return false, fmt.Errorf("%w: no journal opened", ErrJournalUnread)
	}
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.authority(r.workDirs()...); err != nil {
		return false, err
	}
	name, err := NewEntryName(id)
	if err != nil {
		return false, err
	}
	if !r.beginSettle(name) {
		return false, fmt.Errorf("%w: entry %s is registered", ErrBadName, name)
	}
	defer r.endSettle(name)
	src, err := walkDirs(r.roots.Home, []string{storeDirName, bucket})
	if src == nil || err != nil {
		return false, err
	}
	defer src.close()
	return r.trashFolderIn(src, name, bucket, id)
}

// trashFolderIn journals and moves src/id under entry name; removeMu is held.
func (r *Reaper) trashFolderIn(src *Dir, name, bucket, id string) (bool, error) {
	st, err := statAt(src, id)
	switch {
	case errors.Is(err, unix.ENOENT):
		return false, nil
	case err != nil:
		return false, err
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return false, nil
	}
	srcID, err := dirID(src)
	if err != nil {
		return false, err
	}
	if aerr := r.journal.Append(&Row{Op: opBegin, E: name, Kind: kindFolder, SessionID: id}); aerr != nil {
		return false, aerr
	}
	e, _ := r.journal.Entry(name)
	var rep SettleReport
	s := r.newSettler(e, &rep)
	defer s.closeDirs()
	fid := statID(&st)
	row := &Row{
		Op: opIntent, N: e.NextN(), Obj: objFolder, Root: baseHome, Dev: fid.Dev, Ino: fid.Ino,
		Src: &Src{Base: baseHome, Dir: storeDirName + "/" + bucket, Name: id, ID: srcID},
	}
	if aerr := s.append(row); aerr != nil {
		return false, aerr
	}
	// Settle's intent phase checks the folder, moves it and checks it again.
	if err := s.run(); err != nil {
		return false, err
	}
	return e.Objects[row.N].Decided, nil
}
