package kirosession

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	retentionLockName = "marotte-retention.lock"
	installIDBytes    = 16
	recordLimit       = 4096
	lockPoll          = 10 * time.Millisecond
)

// ErrNotExclusive is every destructive entry point's refusal while the authority does not hold; a
// *NotExclusiveError carries its reason.
var ErrNotExclusive = errors.New("this marotte does not hold its config folder and kiro-cli home alone")

// ErrRetentionLock is a settings or membership write's refusal when the cross-process retention lock cannot be
// taken; the write acknowledges nothing.
var ErrRetentionLock = errors.New("another marotte is using this config folder")

// NotExclusiveError is the authority's refusal. RetryIn, when positive, is how soon on CLOCK_BOOTTIME the
// refusal can end without anything changing on disk (a foreign beat's watch completing).
type NotExclusiveError struct {
	Err     error
	Reason  string
	Root    string
	RetryIn time.Duration
}

func (e *NotExclusiveError) Error() string {
	var b strings.Builder
	b.WriteString(ErrNotExclusive.Error())
	b.WriteString(": ")
	b.WriteString(e.Reason)
	if e.Root != "" {
		b.WriteString(" (" + e.Root + ")")
	}
	if e.Err != nil {
		b.WriteString(": " + e.Err.Error())
	}
	return b.String()
}

// Is makes every refusal match ErrNotExclusive.
func (e *NotExclusiveError) Is(target error) bool { return target == ErrNotExclusive }

func (e *NotExclusiveError) Unwrap() error { return e.Err }

// Refusal reasons, the WARN's reason attribute.
const (
	reasonUnclaimed   = "boot claim not held"
	reasonUnproven    = "storage not proven local"
	reasonVolatile    = "volatile record"
	reasonForeignHome = "kiro-cli home belongs to another installation"
	reasonBadOwner    = "kiro-cli home owner record unreadable"
	reasonLiveBeat    = "another marotte is running"
)

// wallNow is a seam so a test can step the wall clock; the beat watch never reads it.
var wallNow = time.Now

// AuthorityConfig names the two locked roots and whether this process holds the boot claim on both
// (internal/composition's heldRoots.full).
type AuthorityConfig struct {
	ConfigDir string
	KiroHome  string
	Claimed   bool
}

// Authority answers whether this marotte may remove or recover anything (design section 3, "Storage authority").
type Authority struct {
	cfg     *Dir
	home    *Dir
	beats   *Beats
	warned  map[string]bool
	install string
	mu      sync.Mutex
	claimed bool
}

// OpenAuthority opens both roots, makes or reads the config root's install record, and starts this process's
// beats in both roots. It is called before any writer or listener starts; Close unlinks the beats.
func OpenAuthority(c AuthorityConfig) (*Authority, error) {
	cfg, err := openRoot(c.ConfigDir, kindConfig)
	if err != nil {
		return nil, err
	}
	home, err := openRoot(c.KiroHome, kindHome)
	if err != nil {
		cfg.close()
		return nil, err
	}
	a := &Authority{cfg: cfg, home: home, claimed: c.Claimed, warned: map[string]bool{}}
	if a.install, err = installID(cfg); err != nil {
		a.closeRoots()
		return nil, err
	}
	if a.beats, err = startBeats(a.install, cfg, home); err != nil {
		a.closeRoots()
		return nil, err
	}
	return a, nil
}

// Close unlinks this process's beats and closes the roots.
func (a *Authority) Close() {
	a.beats.close()
	a.closeRoots()
}

func (a *Authority) closeRoots() {
	a.cfg.close()
	a.home.close()
}

// Beats answers this process's beats, whose Run renews them and whose RenewIfStale runs before an acknowledged
// write.
func (a *Authority) Beats() *Beats { return a.beats }

// check answers nil only when every condition of the storage authority holds for both roots and the given work
// dirs; otherwise a *NotExclusiveError, logged once per process with its reason.
func (a *Authority) check(work ...*Dir) error {
	err := a.decide(work)
	if err == nil {
		return nil
	}
	if ne, ok := errors.AsType[*NotExclusiveError](err); ok {
		a.warnOnce("not-exclusive", "run retention: this marotte does not hold its config folder and kiro-cli home alone, so it removes nothing",
			"roots", a.cfg.path+", "+a.home.path, "reason", ne.Reason)
	}
	return err
}

func (a *Authority) decide(work []*Dir) error {
	if !a.claimed {
		return &NotExclusiveError{Reason: reasonUnclaimed}
	}
	if err := a.local(work); err != nil {
		return err
	}
	if err := a.bound(); err != nil {
		return err
	}
	return a.beats.foreign(a)
}

// local proves every root local and refuses a tmpfs config root, whose journal a reboot would drop, beside a
// root that outlives one.
func (a *Authority) local(work []*Dir) error {
	cfgType, err := localType(a.cfg.fd)
	if err != nil {
		return &NotExclusiveError{Reason: reasonUnproven, Root: a.cfg.path, Err: err}
	}
	for _, d := range append([]*Dir{a.home}, work...) {
		typ, err := localType(d.fd)
		if err != nil {
			return &NotExclusiveError{Reason: reasonUnproven, Root: d.path, Err: err}
		}
		if cfgType == typeTmpfs && typ != typeTmpfs {
			a.warnOnce("volatile", "run retention: the config folder does not survive a reboot but the kiro-cli home or a work folder does; removing nothing",
				"config", a.cfg.path, "root", d.path)
			return &NotExclusiveError{Reason: reasonVolatile, Root: d.path}
		}
	}
	return nil
}

// bound answers nil when KIRO_HOME's owner record names this installation, making the record when the home has
// none. A record naming another installation, or one that does not decode, is never rewritten.
func (a *Authority) bound() error {
	got, err := publishOnce(a.home, ownerName, ownerRecord(a.install))
	if err != nil {
		a.warnOnce("owner", "run retention: the kiro-cli home's owner record cannot be read; removing nothing",
			"path", a.home.path+"/"+ownerName, "error", err)
		return &NotExclusiveError{Reason: reasonBadOwner, Root: a.home.path, Err: err}
	}
	owner, err := decodeOwner(got)
	if err != nil {
		a.warnOnce("owner", "run retention: the kiro-cli home's owner record cannot be read; removing nothing",
			"path", a.home.path+"/"+ownerName, "error", err)
		return &NotExclusiveError{Reason: reasonBadOwner, Root: a.home.path, Err: err}
	}
	if owner != a.install {
		a.warnOnce("owner", "run retention: this kiro-cli home belongs to another marotte installation; removing nothing (remove KIRO_HOME/marotte-owner to hand it to this one)",
			"home", owner, "this", a.install)
		return &NotExclusiveError{Reason: reasonForeignHome, Root: a.home.path}
	}
	return nil
}

func (a *Authority) warnOnce(key, msg string, args ...any) {
	a.mu.Lock()
	seen := a.warned[key]
	a.warned[key] = true
	a.mu.Unlock()
	if !seen {
		slog.Warn(msg, args...)
	}
}

type ownerFile struct {
	Install string `json:"install"`
	V       int    `json:"v"`
}

// ownerRecord is {"v":1,"install":<id>}, written by hand so the key order is the record's, not ownerFile's.
func ownerRecord(install string) []byte {
	return fmt.Appendf(nil, `{"v":1,"install":%q}`, install)
}

func decodeOwner(b []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var o ownerFile
	if err := dec.Decode(&o); err != nil {
		return "", fmt.Errorf("decode %s: %w", ownerName, err)
	}
	if dec.More() {
		return "", fmt.Errorf("decode %s: trailing data", ownerName)
	}
	if o.V != 1 || !validInstall(o.Install) {
		return "", fmt.Errorf("decode %s: version %d, install %q", ownerName, o.V, o.Install)
	}
	return o.Install, nil
}

func validInstall(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == installIDBytes && strings.ToLower(id) == id
}

// installID answers the config root's install record, making it once when absent.
func installID(cfg *Dir) (string, error) {
	var raw [installIDBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	got, err := publishOnce(cfg, installName, []byte(hex.EncodeToString(raw[:])))
	if err != nil {
		return "", err
	}
	if id := string(got); validInstall(id) {
		return id, nil
	}
	return "", fmt.Errorf("%w: %s/%s does not hold an install id", ErrNotPrivate, cfg.path, installName)
}

// publishOnce answers dir/name's bytes, first publishing body there when the name is absent. The record is
// staged at name.next and linked, so it appears whole or not at all and is never replaced; a racing publisher's
// record wins as well as ours, which is why the answer is always read back.
func publishOnce(dir *Dir, name string, body []byte) ([]byte, error) {
	got, err := readSmall(dir, name, recordLimit)
	if !errors.Is(err, unix.ENOENT) {
		return got, err
	}
	next := name + nextSuffix
	err = writeStaged(dir, next, body)
	if errors.Is(err, ErrExists) {
		// A crash between the stage and its unlink leaves it; it was never published.
		if err = unlinkPrivate(dir, next); err == nil {
			err = writeStaged(dir, next, body)
		}
	}
	if err != nil {
		return nil, err
	}
	linkErr := publishLink(dir, next, dir, name)
	if uerr := unlinkPrivate(dir, next); uerr != nil && !errors.Is(uerr, unix.ENOENT) {
		return nil, uerr
	}
	got, err = readSmall(dir, name, recordLimit)
	if err != nil && linkErr != nil {
		// A racing publisher may have unlinked our stage; its record is as good as ours once it is there.
		return nil, linkErr
	}
	return got, err
}

// RetentionLock is <config>/marotte-retention.lock, flock(2)ed across processes: a remover holds it shared
// through every rename it decided, and a settings or membership write holds it exclusively through its
// acknowledgement. Each acquisition opens its own descriptor, since flock belongs to the open file description.
type RetentionLock struct {
	cfg *Dir
}

// OpenRetentionLock makes the lock file once and answers the lock; an unproven config root answers
// ErrRetentionLock, so no write is acknowledged on a filesystem whose flock proves nothing.
func OpenRetentionLock(cfg *Dir) (*RetentionLock, error) {
	if err := lockScope(cfg.fd); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRetentionLock, err)
	}
	if err := writeStaged(cfg, retentionLockName, nil); err != nil && !errors.Is(err, ErrExists) {
		return nil, fmt.Errorf("%w: %w", ErrRetentionLock, err)
	}
	return &RetentionLock{cfg: cfg}, nil
}

// Shared takes the lock shared, waiting until ctx ends; the answer releases it.
func (l *RetentionLock) Shared(ctx context.Context) (func(), error) { return l.take(ctx, unix.LOCK_SH) }

// Exclusive takes the lock exclusively, waiting until ctx ends; the answer releases it.
func (l *RetentionLock) Exclusive(ctx context.Context) (func(), error) {
	return l.take(ctx, unix.LOCK_EX)
}

// take polls with LOCK_NB, since a blocking flock cannot be cancelled with ctx.
func (l *RetentionLock) take(ctx context.Context, how int) (func(), error) {
	fd, err := unix.Openat(l.cfg.fd, retentionLockName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: open %s/%s: %w", ErrRetentionLock, l.cfg.path, retentionLockName, err)
	}
	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	for {
		err := unix.Flock(fd, how|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Close(fd) }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			_ = unix.Close(fd)
			return nil, fmt.Errorf("%w: flock: %w", ErrRetentionLock, err)
		}
		select {
		case <-ctx.Done():
			_ = unix.Close(fd)
			return nil, fmt.Errorf("%w: %w", ErrRetentionLock, ctx.Err())
		case <-tick.C:
		}
	}
}
