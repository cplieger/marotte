package sshhosts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"

	"golang.org/x/sys/unix"
)

// The Include write's staging names under tx/<id>, beside txConfigNew and txConfigOut.
const (
	// txConfigTmp is T while it is written; only a complete, synced T is renamed to config.new.
	txConfigTmp = "config.tmp"
	// txConfigRestore is the verified copy of slot 1 the restore puts back at config; after exchange 2 it holds
	// what came back.
	txConfigRestore = "config.restore"
	// txProbe is the empty file renamed into displaced/ to prove the backup path supports RENAME_NOREPLACE.
	txProbe = "probe"
)

// The steps an Include write reports as the last one it completed.
const (
	stepNone        = "none"
	stepStaged      = "staged"
	stepExchanged   = "exchanged"
	stepCopied      = "copied"
	stepRestaged    = "restore_staged"
	stepRestored    = "restored"
	stepRecorded    = "recorded"
	stepPublished   = "published"
	stepRaceStopped = "race_stopped"
)

var (
	errConfigChanged     = errors.New("~/.ssh/config changed while marotte was adding its Include line")
	errConfigConflict    = errors.New("~/.ssh/config kept changing while marotte was adding its Include line")
	errIncludeMissing    = errors.New("marotte could not add its Include line to ~/.ssh/config")
	errConfigWriteFailed = errors.New("marotte stopped while adding its Include line to ~/.ssh/config")
	errDisplacedFull     = errors.New("marotte keeps too many copies of ~/.ssh/config to add its Include line")
)

// includeError is an Include write that did not end with marotte's line at the top of config. Step is the last
// step it completed; Surviving names, relative to the SSH directory, every place a version of config it touched is
// now; ConflictFile is the one the answer asks the person to compare, when any; Observed says what config held
// when marotte stopped, after an exchange.
type includeError struct {
	Err          error
	Cause        error
	Step         string
	ConflictFile string
	Observed     string
	// Mapping and MappingDetail are the observed tree's mapping for the alias after race_stopped.
	Mapping       MappingState
	MappingDetail string
	Surviving     []string
}

func (e *includeError) Error() string {
	msg := e.Err.Error() + " (step " + e.Step + ")"
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

func (e *includeError) Unwrap() error { return e.Err }

// includeWrite is one Include write ("The Include write"): b0 is the config it read (present false when absent),
// mode its permission bits. It runs under mu after marotte.conf is published.
type includeWrite struct {
	fs   fsx
	s    *Service
	tx   *os.File
	txid string
	step string
	rows []slotRow
	b0   []byte
	t    []byte
	// kept is where each version this write displaced now lies, relative to the SSH directory.
	kept    []string
	mode    uint32
	present bool
	// exchanged is set once the first exchange returned; from then on config.out can hold an editor's save.
	exchanged bool
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (w *includeWrite) txRel(name string) string {
	return path.Join(privDirName, privTx, w.txid, name)
}

func slotRel(name string) string { return path.Join(privDirName, privDisplaced, name) }

func (w *includeWrite) fail(err, cause error) *includeError {
	return &includeError{Err: err, Cause: cause, Step: w.step, Surviving: w.kept}
}

// writeInclude adds the Include line on top of config, whose bytes were b0. The tx directory is removed when the
// write leaves nothing in it; otherwise start-up finishes it.
func (s *Service) writeInclude(b0 []byte, present bool, mode uint32) error {
	m, err := s.priv.loadManifest()
	if err != nil {
		// Corrupt backup metadata suspends every backup mutation: nothing is displaced.
		return &includeError{Err: errIncludeMissing, Cause: err, Step: stepNone}
	}
	if err = s.reconcileRowless(&m); err != nil {
		return &includeError{Err: errConfigWriteFailed, Cause: err, Step: stepNone}
	}
	if present {
		usage, uerr := s.priv.slotUsage(nil)
		if uerr != nil {
			return &includeError{Err: errConfigWriteFailed, Cause: uerr, Step: stepNone}
		}
		if !usage.admits(int64(len(b0))) {
			s.displacedFull = &usage
			return &includeError{Err: errIncludeMissing, Cause: errDisplacedFull, Step: stepNone}
		}
		s.displacedFull = nil
	}
	tx, txid, err := s.beginTx()
	if err != nil {
		return &includeError{Err: errConfigWriteFailed, Cause: err, Step: stepNone}
	}
	defer func() { _ = tx.Close() }()
	w := &includeWrite{
		s: s, fs: s.fs, tx: tx, txid: txid, rows: m.Rows, b0: b0, t: includeBlock(b0), mode: mode, present: present,
		step: stepNone,
	}
	err = w.run()
	s.endTx(tx, txid)
	return err
}

// reconcileRowless gives each published slot without a row one from its own bytes before a new write, so a Record
// that failed earlier (disk full) is not left rowless; such a row keeps reporting include_interrupted.
func (s *Service) reconcileRowless(m *manifest) error {
	names, err := readNames(s.priv.displaced)
	if err != nil {
		return err
	}
	have := make(map[string]bool, len(m.Rows))
	for i := range m.Rows {
		have[m.Rows[i].Name] = true
	}
	changed := false
	for _, n := range names {
		if _, _, ok := parseNumbered(n, "config"); !ok || have[n] {
			continue
		}
		if row, ok := s.priv.baseline(n); ok {
			m.Rows = append(m.Rows, row)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.priv.record(s.fs, m.Rows)
}

// beginTx creates tx/<id> 0700 and syncs tx/.
func (s *Service) beginTx() (*os.File, string, error) {
	id, err := newTxID()
	if err != nil {
		return nil, "", err
	}
	txfd := int(s.priv.tx.Fd())
	if err = s.fs.Mkdirat(txfd, id, 0o700); err != nil {
		return nil, "", fmt.Errorf("mkdir tx/%s: %w", id, err)
	}
	tx, err := openDirAt(s.fs, s.priv.tx, id)
	if err != nil {
		_ = s.fs.Unlinkat(txfd, id, unix.AT_REMOVEDIR)
		return nil, "", err
	}
	if err := s.fs.Fsync(txfd); err != nil {
		_ = tx.Close()
		_ = s.fs.Unlinkat(txfd, id, unix.AT_REMOVEDIR)
		return nil, "", fmt.Errorf("sync tx: %w", err)
	}
	return tx, id, nil
}

// endTx removes tx/<id> when it is empty and syncs tx/; a transaction still holding a file is left for start-up.
func (s *Service) endTx(tx *os.File, id string) {
	if names, err := readNames(tx); err != nil || len(names) > 0 {
		return
	}
	txfd := int(s.priv.tx.Fd())
	if s.fs.Unlinkat(txfd, id, unix.AT_REMOVEDIR) == nil {
		_ = s.fs.Fsync(txfd)
	}
}

func (w *includeWrite) run() error {
	if err := w.probeBackupPath(); err != nil {
		return err
	}
	if err := w.stageT(); err != nil {
		return err
	}
	if !w.present {
		return w.create()
	}
	return w.exchange()
}

// probeBackupPath proves, before anything is displaced, that a regular file renames from tx/<id> into displaced/
// with RENAME_NOREPLACE: the move every displaced version takes. Storage without it gets the manual Include.
func (w *includeWrite) probeBackupPath() error {
	if !w.present {
		return nil
	}
	if err := writeSynced(w.fs, w.tx, txProbe, nil, 0o600); err != nil {
		return w.fail(errConfigWriteFailed, err)
	}
	dfd := int(w.s.priv.displaced.Fd())
	name := copyTempName(w.txid, 1)
	err := w.fs.Renameat2(int(w.tx.Fd()), txProbe, dfd, name, unix.RENAME_NOREPLACE)
	if err != nil {
		_ = w.fs.Unlinkat(int(w.tx.Fd()), txProbe, 0)
		if unsupportedRename(err) || errors.Is(err, unix.EXDEV) {
			return w.fail(errIncludeMissing, err)
		}
		return w.fail(errConfigWriteFailed, err)
	}
	if err := w.fs.Unlinkat(dfd, name, 0); err != nil {
		return w.fail(errConfigWriteFailed, err)
	}
	if err := w.fs.Fsync(dfd); err != nil {
		return w.fail(errConfigWriteFailed, err)
	}
	return nil
}

func unsupportedRename(err error) bool {
	return errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS)
}

// stageT writes T to config.tmp, syncs it, and only then names it config.new and syncs tx/<id>: a config.new
// start-up finds is always a complete T or a displaced file, never T cut short.
func (w *includeWrite) stageT() error {
	txfd := int(w.tx.Fd())
	if err := writeSynced(w.fs, w.tx, txConfigTmp, w.t, w.mode); err != nil {
		_ = w.fs.Unlinkat(txfd, txConfigTmp, 0)
		return w.fail(errConfigWriteFailed, err)
	}
	// A fresh tx/<id> holds no config.new, so a plain rename cannot replace anything.
	if err := w.fs.Renameat2(txfd, txConfigTmp, txfd, txConfigNew, 0); err != nil {
		_ = w.fs.Unlinkat(txfd, txConfigTmp, 0)
		return w.fail(errConfigWriteFailed, err)
	}
	if err := w.fs.Fsync(txfd); err != nil {
		_ = w.fs.Unlinkat(txfd, txConfigNew, 0)
		return w.fail(errConfigWriteFailed, err)
	}
	w.step = stepStaged
	return nil
}

// create publishes T at an absent config without replacing. An editor that created config meanwhile wins: the
// activation stops with marotte.conf published, and the answer says so.
func (w *includeWrite) create() error {
	txfd, dirfd := int(w.tx.Fd()), int(w.s.d.f.Fd())
	err := w.fs.Renameat2(txfd, txConfigNew, dirfd, configName, unix.RENAME_NOREPLACE)
	switch {
	case errors.Is(err, unix.EEXIST):
		_ = w.fs.Unlinkat(txfd, txConfigNew, 0)
		w.step = stepRaceStopped
		return w.fail(errConfigChanged, err)
	case unsupportedRename(err):
		_ = w.fs.Unlinkat(txfd, txConfigNew, 0)
		return w.fail(errIncludeMissing, err)
	case err != nil:
		_ = w.fs.Unlinkat(txfd, txConfigNew, 0)
		return w.fail(errConfigWriteFailed, err)
	}
	if err := w.fs.Fsync(dirfd); err != nil {
		return w.fail(errConfigWriteFailed, fmt.Errorf("sync ~/.ssh: %w", err))
	}
	w.step = stepPublished
	return nil
}

// exchange swaps T in for the existing config and keeps what it displaced.
func (w *includeWrite) exchange() error {
	txfd, dirfd := int(w.tx.Fd()), int(w.s.d.f.Fd())
	if err := w.fs.Renameat2(txfd, txConfigNew, dirfd, configName, unix.RENAME_EXCHANGE); err != nil {
		if unsupportedRename(err) {
			_ = w.fs.Unlinkat(txfd, txConfigNew, 0)
			return w.fail(errIncludeMissing, err)
		}
		// The exchange may have happened: keep both names.
		w.exchanged = true
		w.kept = []string{configName, w.txRel(txConfigNew)}
		return w.fail(errConfigWriteFailed, err)
	}
	w.exchanged, w.step = true, stepExchanged
	if err := w.fs.Renameat2(txfd, txConfigNew, txfd, txConfigOut, unix.RENAME_NOREPLACE); err != nil {
		return w.afterExchange(txConfigNew, err)
	}
	if err := w.syncBoth(); err != nil {
		return w.afterExchange(txConfigOut, err)
	}
	out, err := w.s.priv.open(w.tx, txConfigOut, unix.O_RDONLY)
	if err != nil {
		return w.afterExchange(txConfigOut, err)
	}
	digest, n, err := streamFile(out, -1, nil)
	var st unix.Stat_t
	if err == nil {
		err = unix.Fstat(out, &st)
	}
	if err != nil {
		_ = unix.Close(out)
		return w.afterExchange(txConfigOut, err)
	}
	if digest == sha256Hex(w.b0) && n == int64(len(w.b0)) {
		_ = unix.Close(out)
		return w.keepEqual()
	}
	return w.restore(out, st.Mode&0o7777)
}

func (w *includeWrite) syncBoth() error {
	if err := w.fs.Fsync(int(w.s.d.f.Fd())); err != nil {
		return fmt.Errorf("sync ~/.ssh: %w", err)
	}
	if err := w.fs.Fsync(int(w.tx.Fd())); err != nil {
		return fmt.Errorf("sync tx: %w", err)
	}
	return nil
}

// keepEqual moves the displaced B0 into its slot, never unlinking it: an editor holding config open can still
// write into that inode.
func (w *includeWrite) keepEqual() error {
	if _, err := w.moveRecorded(txConfigOut); err != nil {
		return w.afterExchange(txConfigOut, err)
	}
	w.step = stepPublished
	return nil
}

// moveRecorded moves tx/<id>/name into the next free slot and records its row. A published slot is in w.kept
// even when its Record failed.
func (w *includeWrite) moveRecorded(name string) (string, error) {
	row, err := w.s.priv.moveSlot(w.fs, w.tx, name, w.txid, w.rows, originInclude)
	if row.Name != "" {
		w.kept = append(w.kept, slotRel(row.Name))
		w.rows = append(w.rows, row)
	}
	if err != nil {
		return row.Name, err
	}
	if err := w.s.priv.record(w.fs, w.rows); err != nil {
		return row.Name, err
	}
	return row.Name, nil
}

// restore runs when an editor saved B1 between the read and the exchange: B1's bytes are published and recorded
// as slot 1, a verified copy of that slot goes back at config, and the displaced original is kept for any write
// still arriving through a descriptor held on it.
func (w *includeWrite) restore(out int, mode uint32) error {
	f := os.NewFile(uintptr(out), txConfigOut)
	row, err := w.s.priv.copySlot(w.fs, f, w.txid, nextSlot(nil, w.rows, w.txid))
	_ = f.Close()
	if row.Name != "" {
		w.kept = append(w.kept, slotRel(row.Name))
		w.rows = append(w.rows, row)
	}
	if err == nil {
		err = w.s.priv.record(w.fs, w.rows)
	}
	if err != nil {
		return w.afterExchange(txConfigOut, err)
	}
	w.step = stepCopied
	if err = w.stageRestore(&row, mode); err != nil {
		_ = w.fs.Unlinkat(int(w.tx.Fd()), txConfigRestore, 0)
		return w.afterExchange(txConfigOut, err)
	}
	w.step = stepRestaged
	txfd, dirfd := int(w.tx.Fd()), int(w.s.d.f.Fd())
	if err = w.fs.Renameat2(txfd, txConfigRestore, dirfd, configName, unix.RENAME_EXCHANGE); err != nil {
		if unsupportedRename(err) {
			_ = w.fs.Unlinkat(txfd, txConfigRestore, 0)
		} else {
			w.kept = append(w.kept, w.txRel(txConfigRestore))
		}
		return w.afterExchange(txConfigOut, err)
	}
	w.step = stepRestored
	if err = w.syncBoth(); err != nil {
		return w.afterExchange(txConfigRestore, err)
	}
	backSlot, err := w.moveRecorded(txConfigRestore)
	if err != nil {
		return w.afterExchange(txConfigRestore, err)
	}
	if _, err := w.moveRecorded(txConfigOut); err != nil {
		return w.afterExchange(txConfigOut, err)
	}
	w.step = stepRecorded
	back := w.rows[len(w.rows)-2]
	if back.SHA256 == sha256Hex(w.t) && back.Size == int64(len(w.t)) {
		return &includeError{Err: errConfigChanged, Step: w.step, Surviving: w.kept}
	}
	return &includeError{Err: errConfigConflict, Step: w.step, ConflictFile: slotRel(backSlot), Surviving: w.kept}
}

// stageRestore copies slot row's bytes to config.restore with config's mode, checks they are the recorded ones,
// and syncs the file and tx/<id>.
func (w *includeWrite) stageRestore(row *slotRow, mode uint32) error {
	src, err := w.s.priv.open(w.s.priv.displaced, row.Name, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(src) }()
	txfd := int(w.tx.Fd())
	fd, err := w.fs.Openat(txfd, txConfigRestore, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create %s: %w", txConfigRestore, err)
	}
	err = w.fs.Fchmod(fd, mode)
	if err == nil {
		var digest string
		var n int64
		digest, n, err = streamFile(src, row.Size+1, func(b []byte) error {
			_, werr := w.fs.Write(fd, b)
			return werr
		})
		if err == nil && (digest != row.SHA256 || n != row.Size) {
			err = fmt.Errorf("%s no longer holds its recorded bytes", row.Name)
		}
	}
	if err == nil {
		err = w.fs.Fsync(fd)
	}
	if cerr := w.fs.Close(fd); err == nil {
		err = cerr
	}
	if err == nil {
		err = w.fs.Fsync(txfd)
	}
	return err
}

// afterExchange is every failure once an exchange returned: whatever is left at the tx names that can hold an
// editor's save is moved into a slot, or left where it is when that move fails, and the answer names each place
// and what config held.
func (w *includeWrite) afterExchange(at string, cause error) error {
	w.s.logger.Error("ssh: config write failed", "step", w.step, "error", cause)
	for _, name := range []string{at, txConfigOut, txConfigNew, txConfigRestore} {
		var st unix.Stat_t
		if unix.Fstatat(int(w.tx.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue
		}
		if slot, err := w.moveRecorded(name); err != nil && slot == "" {
			w.kept = append(w.kept, w.txRel(name))
		}
	}
	e := w.fail(errConfigWriteFailed, cause)
	e.Observed = w.observe()
	for _, k := range w.kept {
		if path.Dir(k) == path.Join(privDirName, privDisplaced) {
			e.ConflictFile = k
			break
		}
	}
	if e.ConflictFile == "" && len(w.kept) > 0 {
		e.ConflictFile = w.kept[0]
	}
	return e
}

// observedForeign is observe's answer for a config marotte did not place.
const observedForeign = "a file marotte did not place"

// observe says what config holds now: T, the save marotte restored, or a file marotte did not place.
func (w *includeWrite) observe() string {
	fd, err := w.s.priv.open(w.s.d.f, configName, unix.O_RDONLY)
	if err != nil {
		return observedForeign
	}
	defer func() { _ = unix.Close(fd) }()
	digest, n, err := streamFile(fd, -1, nil)
	switch {
	case err != nil:
		return observedForeign
	case digest == sha256Hex(w.t) && n == int64(len(w.t)):
		return "marotte's Include line on top of the version marotte read"
	}
	for i := range w.rows {
		if w.rows[i].SHA256 == digest && w.rows[i].Size == n && w.rows[i].Slot == 1 && w.rows[i].TxID == w.txid {
			return "one of your saves, restored without the Include line"
		}
	}
	return observedForeign
}
