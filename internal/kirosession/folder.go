package kirosession

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/cplieger/go/kirocli"
	"golang.org/x/sys/unix"
)

// trashFolder detaches a standalone chat or orphan session folder through a folder entry: begin and the folder's
// intent with its sidecar set, then settle's folder check, move into the home's trash root, check and free, then the
// recorded sidecars. moved is false when the folder was already gone or its check left it in place.
func (r *Reaper) trashFolder(path string) (bool, error) {
	id, bucket := filepath.Base(path), filepath.Base(filepath.Dir(path))
	if _, err := kirocli.ParseSessionID(id); err != nil || filepath.Dir(filepath.Dir(path)) != filepath.Clean(r.sessionsDir) || validName(bucket) != nil {
		return false, fmt.Errorf("%w: %s is not a session folder of this home", errBadName, path)
	}
	if r.journal == nil {
		return false, fmt.Errorf("%w: no journal opened", ErrJournalUnread)
	}
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.authority(r.workDirs()...); err != nil {
		return false, err
	}
	name, err := newEntryName(id)
	if err != nil {
		return false, err
	}
	if !r.beginSettle(name) {
		return false, fmt.Errorf("%w: entry %s is registered", errBadName, name)
	}
	defer r.endSettle(name)
	src, err := walkDirs(r.roots.Home, []string{kirocli.SessionsDirName, bucket})
	if src == nil || err != nil {
		return false, err
	}
	defer src.close()
	return r.trashFolderIn(src, name, bucket, id)
}

// trashFolderIn journals and moves src/id under entry name; removeMu is held.
func (r *Reaper) trashFolderIn(src *dirHandle, name, bucket, id string) (bool, error) {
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
	if aerr := r.journal.Append(&journalRow{Op: opBegin, E: name, Kind: kindFolder, SessionID: id}); aerr != nil {
		return false, aerr
	}
	e, _ := r.journal.Entry(name)
	var rep SettleReport
	s := r.newSettler(e, &rep)
	defer s.closeDirs()
	fid := statID(&st)
	row := &journalRow{
		Op: opIntent, N: e.NextN(), Obj: objFolder, Root: baseHome, Dev: fid.Dev, Ino: fid.Ino,
		Src: &srcRecord{Base: baseHome, Dir: kirocli.SessionsDirName + "/" + bucket, Name: id, ID: srcID},
	}
	if row.Sidecars, err = s.sidecarSet(id); err != nil {
		return false, err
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

// trashCLIFiles detaches id's files among names in sessions/cli that no session folder owns (a stranded v3 sidecar,
// a dead v2-engine file) through a folder entry with no folder object: settle checks each file's recorded identity
// and that no folder of id is in any bucket, then moves and frees it. It answers how many files it freed.
func (r *Reaper) trashCLIFiles(id string, names []string) (int, error) {
	if r.journal == nil {
		return 0, fmt.Errorf("%w: no journal opened", ErrJournalUnread)
	}
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.authority(r.workDirs()...); err != nil {
		return 0, err
	}
	name, err := newEntryName(id)
	if err != nil {
		return 0, err
	}
	if !r.beginSettle(name) {
		return 0, fmt.Errorf("%w: entry %s is registered", errBadName, name)
	}
	defer r.endSettle(name)
	cli, err := walkDirs(r.roots.Home, []string{kirocli.SessionsDirName, kirocli.CLIDirName})
	if cli == nil || err != nil {
		return 0, err
	}
	defer cli.close()
	files, err := cliStamps(cli, id, names)
	if len(files) == 0 || err != nil {
		return 0, err
	}
	cliID, err := dirID(cli)
	if err != nil {
		return 0, err
	}
	return r.trashCLIFilesIn(name, id, cliID, files)
}

// trashCLIFilesIn journals and settles files under entry name; removeMu is held.
func (r *Reaper) trashCLIFilesIn(name, id string, cliID fileID, files []sidecarRecord) (int, error) {
	if err := r.journal.Append(&journalRow{Op: opBegin, E: name, Kind: kindFolder, SessionID: id}); err != nil {
		return 0, err
	}
	e, _ := r.journal.Entry(name)
	var rep SettleReport
	s := r.newSettler(e, &rep)
	defer s.closeDirs()
	var rows []int
	for i := range files {
		c := &files[i]
		row := &journalRow{
			Op: opIntent, N: e.NextN(), Obj: objSidecar, ID: id, Root: baseHome,
			Src: &srcRecord{Base: baseHome, Dir: kirocli.SessionsDirName + "/" + kirocli.CLIDirName, Name: c.Name, ID: cliID},
			Dev: c.Dev, Ino: c.Ino, Size: c.Size, MtimeNs: c.MtimeNs, BtimeNs: c.BtimeNs,
		}
		if err := s.append(row); err != nil {
			return 0, err
		}
		rows = append(rows, row.N)
	}
	if err := s.run(); err != nil {
		return 0, err
	}
	freed := 0
	for _, n := range rows {
		if e.Objects[n].Decided {
			freed++
		}
	}
	return freed, nil
}

// cliStamps answers the regular files among names in cli that are id's, each with its identity as it is now.
func cliStamps(cli *dirHandle, id string, names []string) ([]sidecarRecord, error) {
	var out []sidecarRecord
	for _, name := range names {
		if !sidecarOf(id, name) {
			continue
		}
		st, err := statAt(cli, name)
		switch {
		case errors.Is(err, unix.ENOENT):
			continue
		case err != nil:
			return nil, err
		case st.Mode&unix.S_IFMT != unix.S_IFREG:
			continue
		}
		fs, err := stampAt(cli, name)
		if err != nil {
			return nil, err
		}
		out = append(out, sidecarRecord{Name: name, Dev: fs.Dev, Ino: fs.Ino, Size: fs.Size, MtimeNs: fs.MtimeNs, BtimeNs: fs.BtimeNs})
	}
	return out, nil
}
