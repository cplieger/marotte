package sshhosts

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/cplieger/marotte/internal/httpreply"
	"golang.org/x/sys/unix"
)

// The names key_write_uncertain reports as visible after an indeterminate publish.
const (
	visiblePublished = "published"
	visibleStaging   = "staging"
	visibleBoth      = "both"
	visibleNeither   = "neither"
)

// keyPublishError is a refused or indeterminate key publication. Visible is set for key_write_uncertain only.
type keyPublishError struct {
	Err     error
	Code    Reason
	Visible string
}

func (e *keyPublishError) Error() string {
	if e.Visible != "" {
		return fmt.Sprintf("%s (visible: %s): %v", e.Code, e.Visible, e.Err)
	}
	return fmt.Sprintf("%s: %v", e.Code, e.Err)
}

func (e *keyPublishError) Unwrap() error { return e.Err }

// keyStage fills k, the staging directory and the child's working directory, with id and id.pub.
type keyStage func(ctx context.Context, k *os.File) error

// keyTx is one key write's staging: tx/<id> and its k/ child, both opened from the tx descriptor.
type keyTx struct {
	p      *privDir
	fs     fsx
	dir, k *os.File
	id     string
}

func newTxID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// beginKeyTx runs step 1: tx/<id>/ and tx/<id>/k/ made 0700 and opened through the tx descriptor, tx/ synced.
func (p *privDir) beginKeyTx(fs fsx) (*keyTx, error) {
	id, err := newTxID()
	if err != nil {
		return nil, err
	}
	txfd := int(p.tx.Fd())
	if err = fs.Mkdirat(txfd, id, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir tx/%s: %w", id, err)
	}
	t := &keyTx{p: p, fs: fs, id: id}
	if t.dir, err = openDirAt(fs, p.tx, id); err != nil {
		return nil, err
	}
	if err = fs.Fsync(txfd); err != nil {
		return t, fmt.Errorf("sync tx: %w", err)
	}
	if err = fs.Mkdirat(int(t.dir.Fd()), txKeyDir, 0o700); err != nil {
		return t, fmt.Errorf("mkdir tx/%s/k: %w", id, err)
	}
	if t.k, err = openDirAt(fs, t.dir, txKeyDir); err != nil {
		return t, err
	}
	// mkdirat's mode is masked by the umask.
	if cerr := fs.Fchmod(int(t.k.Fd()), 0o700); cerr != nil {
		return t, cerr
	}
	return t, fs.Fchmod(int(t.dir.Fd()), 0o700)
}

func openDirAt(fs fsx, parent *os.File, name string) (*os.File, error) {
	fd, err := fs.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

// close releases the descriptors and removes whatever staging remains: k's halves, k, then tx/<id>, then syncs tx/.
// The key was never published from it, so nothing a person was told exists is removed.
func (t *keyTx) close() {
	if t.k != nil {
		for _, n := range []string{txKeyPrivate, txKeyPublic} {
			_ = t.fs.Unlinkat(int(t.k.Fd()), n, 0)
		}
		_ = t.k.Close()
	}
	if t.dir != nil {
		_ = t.fs.Unlinkat(int(t.dir.Fd()), txKeyDir, unix.AT_REMOVEDIR)
		_ = t.dir.Close()
	}
	_ = t.fs.Unlinkat(int(t.p.tx.Fd()), t.id, unix.AT_REMOVEDIR)
	_ = t.fs.Fsync(int(t.p.tx.Fd()))
}

// keep releases the descriptors and leaves the staging in place for start-up recovery to classify.
func (t *keyTx) keep() {
	if t.k != nil {
		_ = t.k.Close()
	}
	if t.dir != nil {
		_ = t.dir.Close()
	}
}

// publishKey runs Keys steps 1 to 7 for name: stage fills tx/<id>/k, the halves are checked, synced and
// published as the directory marotte-keys/<name> with one RENAME_NOREPLACE. Any refusal is a *keyPublishError
// once the rename is attempted; earlier failures remove the staging.
func (p *privDir) publishKey(ctx context.Context, d *Dir, fs fsx, runner Runner, name string, stage keyStage) (Key, error) {
	t, err := p.beginKeyTx(fs)
	if err != nil {
		if t != nil {
			t.close()
		}
		return Key{}, err
	}
	key, err := t.prepare(ctx, runner, name, stage)
	if err != nil {
		t.close()
		return Key{}, err
	}
	keys, err := ensurePublicDir(fs, d, keysDirName)
	if err != nil {
		t.close()
		return Key{}, err
	}
	defer func() { _ = keys.Close() }()
	if err := t.publish(keys, name); err != nil {
		return Key{}, err
	}
	return key, nil
}

// prepare runs steps 2 to 4: staging, the check of both halves and their sync.
func (t *keyTx) prepare(ctx context.Context, runner Runner, name string, stage keyStage) (Key, error) {
	if err := stage(ctx, t.k); err != nil {
		return Key{}, err
	}
	priv, err := t.openHalf(txKeyPrivate, 0o600)
	if err != nil {
		return Key{}, err
	}
	defer func() { _ = priv.Close() }()
	pub, err := t.openHalf(txKeyPublic, 0o644)
	if err != nil {
		return Key{}, err
	}
	defer func() { _ = pub.Close() }()
	key, blob, err := readStagedPublic(pub, name)
	if err != nil {
		return Key{}, err
	}
	derived, err := deriveStaged(ctx, runner, t.k)
	if err != nil {
		return Key{}, err
	}
	if !bytes.Equal(derived, blob) {
		return Key{}, errors.New("ssh-keygen derives another public key than id.pub")
	}
	// tx/<id> too: k's own entry must be durable before the rename moves it, or a power loss after the
	// publish rename replays a rename of a directory that was never on disk.
	for _, f := range []*os.File{priv, pub, t.k, t.dir} {
		if err := t.fs.Fsync(int(f.Fd())); err != nil {
			return Key{}, fmt.Errorf("sync %s: %w", f.Name(), err)
		}
	}
	return key, nil
}

// openHalf opens one half through k and requires a regular file owned by the process uid, its mode set to perm on
// the descriptor.
func (t *keyTx) openHalf(name string, perm uint32) (*os.File, error) {
	fd, err := t.fs.Openat(int(t.k.Fd()), name, unix.O_RDONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("open k/%s: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), name)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = f.Close()
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != os.Getuid() {
		_ = f.Close()
		return nil, fmt.Errorf("k/%s is not a regular file of uid %d", name, os.Getuid())
	}
	if err := t.fs.Fchmod(fd, perm); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// readStagedPublic reads and checks id.pub and describes the key it holds.
func readStagedPublic(pub *os.File, name string) (Key, []byte, error) {
	data, err := io.ReadAll(io.LimitReader(pub, maxPublicKeyBytes+1))
	if err != nil {
		return Key{}, nil, err
	}
	if len(data) > maxPublicKeyBytes {
		return Key{}, nil, errors.New("id.pub is larger than 16 KiB")
	}
	line, _, _ := bytes.Cut(data, []byte("\n"))
	typ, blob, ok := parsePublicKey(string(line))
	if !ok {
		return Key{}, nil, errors.New("ssh-keygen wrote no usable public key")
	}
	return Key{Name: name, Type: typ, Fingerprint: fingerprint(blob), PublicKey: string(bytes.TrimSpace(line)), UsedBy: []string{}}, blob, nil
}

// deriveStaged is ssh-keygen -y's public blob for the staged id, read through the child's working directory.
func deriveStaged(ctx context.Context, runner Runner, k *os.File) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, keygenTimeout)
	defer cancel()
	out, err := runner.Run(ctx, &Cmd{Bin: binKeygen, Args: []string{"-y", "-P", "", "-f", stagedPrivate}, Dir: k})
	if err != nil {
		return nil, fmt.Errorf("ssh-keygen: %w", err)
	}
	line, _, _ := bytes.Cut(out.Stdout, []byte("\n"))
	_, blob, ok := parsePublicKey(string(line))
	if out.Exit != 0 || !ok {
		return nil, fmt.Errorf("ssh-keygen -y exited %d", out.Exit)
	}
	return blob, nil
}

// stagedPrivate names k/id from inside the child, whose working directory is k.
const stagedPrivate = "/proc/self/cwd/" + txKeyPrivate

// ensurePublicDir makes Dir's subdirectory name 0700 when absent, syncs Dir so the new entry is durable before
// anything is published into it, and opens it from Dir's descriptor (Keys step 5, Save step 3).
func ensurePublicDir(fs fsx, d *Dir, name string) (*os.File, error) {
	dirfd := int(d.f.Fd())
	switch err := fs.Mkdirat(dirfd, name, 0o700); {
	case err == nil:
		if serr := fs.Fsync(dirfd); serr != nil {
			return nil, fmt.Errorf("sync ~/.ssh: %w", serr)
		}
	case !errors.Is(err, unix.EEXIST):
		return nil, fmt.Errorf("mkdir %s: %w", name, err)
	}
	return openDirAt(fs, d.f, name)
}

// publish runs steps 6 and 7: the rename of tx/<id>/k to marotte-keys/<name>, its classification, then the syncs
// and the removal of the empty tx/<id>.
func (t *keyTx) publish(keys *os.File, name string) error {
	err := t.fs.Renameat2(int(t.dir.Fd()), txKeyDir, int(keys.Fd()), name, unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
	case errors.Is(err, unix.EEXIST):
		t.close()
		return &keyPublishError{Code: reasonKeyExists, Err: ErrKeyExists}
	case errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EINVAL), errors.Is(err, unix.EXDEV):
		t.close()
		return &keyPublishError{Code: reasonKeyStorageUnsupported, Err: err}
	default:
		return t.indeterminate(keys, name, err)
	}
	// Published: the staging name k is gone, so close removes only the empty tx/<id>.
	_ = t.k.Close()
	t.k = nil
	if serr := t.fs.Fsync(int(keys.Fd())); serr != nil {
		// The entry may not survive a power loss, and the person cannot be told it is saved.
		t.keep()
		return &keyPublishError{Code: reasonKeyWriteUncertain, Visible: visiblePublished, Err: fmt.Errorf("sync %s: %w", keysDirName, serr)}
	}
	t.close()
	return nil
}

// indeterminate classifies a rename error the kernel gives no meaning for by looking at both names.
func (t *keyTx) indeterminate(keys *os.File, name string, cause error) error {
	staged := t.stagingWhole()
	var st unix.Stat_t
	published := unix.Fstatat(int(keys.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil
	if staged && !published {
		t.close()
		return &keyPublishError{Code: reasonKeyWriteFailed, Err: cause}
	}
	t.keep()
	visible := visibleNeither
	switch {
	case staged && published:
		visible = visibleBoth
	case published:
		visible = visiblePublished
	case t.stagingPresent():
		visible = visibleStaging
	}
	return &keyPublishError{Code: reasonKeyWriteUncertain, Visible: visible, Err: cause}
}

// stagingPresent reports whether tx/<id>/k still exists.
func (t *keyTx) stagingPresent() bool {
	var st unix.Stat_t
	return unix.Fstatat(int(t.dir.Fd()), txKeyDir, &st, unix.AT_SYMLINK_NOFOLLOW) == nil
}

// stagingWhole reports whether tx/<id>/k still holds both regular halves.
func (t *keyTx) stagingWhole() bool {
	var st unix.Stat_t
	for _, n := range []string{txKeyDir + "/" + txKeyPrivate, txKeyDir + "/" + txKeyPublic} {
		if unix.Fstatat(int(t.dir.Fd()), n, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			return false
		}
	}
	return true
}

// generateStage is step 2's Generate: ssh-keygen writes id and id.pub into k, the child's working directory. P-384 is
// OpenSSH's own default since 10.7, named here because the image's ssh-keygen is older.
func generateStage(runner Runner, name string) keyStage {
	return func(ctx context.Context, k *os.File) error {
		ctx, cancel := context.WithTimeout(ctx, keygenTimeout)
		defer cancel()
		out, err := runner.Run(ctx, &Cmd{Bin: binKeygen, Args: []string{"-q", "-t", "ecdsa", "-b", "384", "-N", "", "-C", name, "-f", stagedPrivate}, Dir: k})
		if err != nil {
			return fmt.Errorf("ssh-keygen: %w", err)
		}
		if out.Exit != 0 {
			return fmt.Errorf("ssh-keygen exited %d: %s", out.Exit, lastLine(out.Stderr))
		}
		return nil
	}
}

// importStage is step 2's Import: private is written to k/id, and id.pub is the line ssh-keygen derives from it,
// given name as its comment when the derived line has none. A key ssh-keygen cannot read unencrypted is an
// *invalidError on private_key.
func importStage(fs fsx, runner Runner, name string, private []byte) keyStage {
	return func(ctx context.Context, k *os.File) error {
		// ssh-keygen reads a key whose last line lacks its newline as malformed.
		buf := append(make([]byte, 0, len(private)+1), private...)
		if buf[len(buf)-1] != '\n' {
			buf = append(buf, '\n')
		}
		if err := writeNewAt(fs, k, txKeyPrivate, buf, 0o600); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, keygenTimeout)
		defer cancel()
		out, err := runner.Run(ctx, &Cmd{Bin: binKeygen, Args: []string{"-y", "-P", "", "-f", stagedPrivate}, Dir: k})
		if err != nil {
			return fmt.Errorf("ssh-keygen: %w", err)
		}
		line, _, _ := bytes.Cut(out.Stdout, []byte("\n"))
		line = bytes.TrimSpace(line)
		if _, _, ok := parsePublicKey(string(line)); out.Exit != 0 || !ok {
			return &invalidError{Fields: []httpreply.FieldError{{Field: fieldPrivateKey, Error: errPrivateKeyShape}}}
		}
		if len(bytes.Fields(line)) < 3 {
			line = append(append(line, ' '), name...)
		}
		return writeNewAt(fs, k, txKeyPublic, append(line, '\n'), 0o644)
	}
}

// writeNewAt creates name in dir (O_EXCL) through fs and writes data.
func writeNewAt(fs fsx, dir *os.File, name string, data []byte, perm uint32) error {
	fd, err := fs.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create k/%s: %w", name, err)
	}
	if _, err := fs.Write(fd, data); err != nil {
		_ = fs.Close(fd)
		return fmt.Errorf("write k/%s: %w", name, err)
	}
	return fs.Close(fd)
}

// probePublish runs step 6's rename on an empty staging directory inside .marotte/tx, so storage that cannot
// rename with RENAME_NOREPLACE disables Generate and Import before a person fills the form. Only
// key_storage_unsupported's errnos are returned; the probe's directories are removed either way.
func (p *privDir) probePublish(_ *Dir, fs fsx) error {
	t, err := p.beginKeyTx(fs)
	if err != nil {
		if t != nil {
			t.close()
		}
		return nil
	}
	defer t.close()
	err = fs.Renameat2(int(t.dir.Fd()), txKeyDir, int(t.dir.Fd()), txProbeName, unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
		_ = fs.Unlinkat(int(t.dir.Fd()), txProbeName, unix.AT_REMOVEDIR)
		return nil
	case errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EINVAL), errors.Is(err, unix.EXDEV):
		return err
	}
	return nil
}

// txProbeName is the start-up probe's rename target inside tx/<id>.
const txProbeName = "p"
