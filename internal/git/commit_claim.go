// A commit takes git's own index lock before it checks the claim and keeps it until the new index
// is installed, so nothing that writes the index runs in between. git commit itself works on a
// private copy of the index, which is where the repository's hooks stage too.

package git

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// commitStarting runs after the claim is checked and before git commit starts, commitFinished
// after it exits. Vars for tests, which move HEAD there as an outside writer would.
var (
	commitStarting = func(string) {}
	commitFinished = func(string) {}
)

// keepIndexError wraps an action's failure that changed the private index as git means it to stay
// (a conflicting stash apply records its unmerged entries there): the index is installed, then the
// failure answered.
type keepIndexError struct{ err error }

func (e keepIndexError) Error() string { return e.err.Error() }
func (e keepIndexError) Unwrap() error { return e.err }

// errIndexLocked is another git command holding the index, whose lock git leaves in place.
var errIndexLocked = errors.New("another git command is using this repository's index. If none is running, a crash left " +
	"its lock: remove .git/index.lock and try again")

// claimAction runs inside onClaim with st, the status the claim was checked against, and env,
// which points git at the private index every command of the action must use.
type claimAction func(st *porcelainStatus, env []string) (string, error)

// onClaim runs act on dir if its status still has snapshot, holding git's index lock from before
// the check until act's index is installed. refused is true when the claim does not hold; act's
// failure leaves the index as it was.
func onClaim(ctx context.Context, dir, snapshot string, act claimAction) (out string, refused bool, err error) {
	return underIndexLock(ctx, dir, func(env []string) (string, error) {
		st, ok := claimedStatus(ctx, dir, snapshot)
		if !ok {
			return "", errClaimRefused
		}
		return act(&st, env)
	})
}

// underIndexLock runs act holding git's index lock, with env pointing git at a private copy of
// the index that is installed when act succeeds. refused is act answering errClaimRefused.
func underIndexLock(ctx context.Context, dir string, act func(env []string) (string, error)) (out string, refused bool, err error) {
	return underIndexLockStaged(ctx, dir, func(env []string, _ func() error) (string, error) { return act(env) })
}

// underIndexLockStaged is underIndexLock handing act stage, which copies the private index into
// the held index.lock, so a crash from then on leaves the new index where git's recovery expects it.
func underIndexLockStaged(ctx context.Context, dir string, act func(env []string, stage func() error) (string, error)) (out string, refused bool, err error) {
	tx, err := beginIndexTx(ctx, dir)
	if err != nil {
		return "", false, err
	}
	defer tx.release()
	out, err = act([]string{"GIT_INDEX_FILE=" + tx.private}, tx.stage)
	if errors.Is(err, errClaimRefused) {
		return out, true, nil
	}
	keep, kept := errors.AsType[keepIndexError](err)
	if err != nil && !kept {
		return out, false, err
	}
	if ierr := tx.install(); ierr != nil {
		return out, false, ierr
	}
	if kept {
		return out, false, keep.err
	}
	return out, false, nil
}

// indexTx is one action's hold on git's index: the lock file it created, the private copy git
// works on, and whether that copy is now the index (or the lock holding it).
type indexTx struct {
	lock                         *os.File
	indexPath, lockPath, private string
	installed                    bool
}

// beginIndexTx takes dir's index lock and copies the index to work on.
func beginIndexTx(ctx context.Context, dir string) (*indexTx, error) {
	indexPath, err := gitPathOf(ctx, dir, "index")
	if err != nil {
		return nil, err
	}
	tx := &indexTx{indexPath: indexPath, lockPath: indexPath + ".lock"}
	tx.lock, err = os.OpenFile(tx.lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666) // #nosec G304 -- git's own lock file beside the index git named
	if errors.Is(err, fs.ErrExist) {
		return nil, errIndexLocked
	}
	if err != nil {
		return nil, err
	}
	if tx.private, err = copyIndex(indexPath); err != nil {
		_ = tx.lock.Close()
		_ = os.Remove(tx.lockPath)
		return nil, err
	}
	return tx, nil
}

// stage copies the private index into the lock file.
func (tx *indexTx) stage() error {
	src, err := os.Open(tx.private) // #nosec G304 -- the private copy this action made
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if _, serr := tx.lock.Seek(0, io.SeekStart); serr != nil {
		return serr
	}
	if terr := tx.lock.Truncate(0); terr != nil {
		return terr
	}
	if _, cerr := io.Copy(tx.lock, src); cerr != nil {
		return cerr
	}
	return tx.lock.Sync()
}

// install puts the private index in place (installIndex). Once the lock file holds it, a failure
// keeps the lock for git's recovery rather than removing it.
func (tx *indexTx) install() error {
	err := installIndex(tx.lock, tx.private, tx.lockPath, tx.indexPath)
	if _, held := errors.AsType[lockHoldsIndexError](err); err == nil || held {
		tx.installed = true
	}
	return err
}

// release drops the lock and the private copy unless they became the index, and git's own lock on
// the copy, left if git was killed writing it.
func (tx *indexTx) release() {
	_ = tx.lock.Close()
	if !tx.installed {
		_ = os.Remove(tx.lockPath)
		_ = os.Remove(tx.private)
	}
	_ = os.Remove(tx.private + ".lock")
}

// errClaimRefused is an action finding, after git ran, that the claim no longer held.
var errClaimRefused = errors.New("the repository changed during the action")

// lockToIndex is os.Rename for installIndex's last step. A var for tests, which fail it.
var lockToIndex = os.Rename

// installIndex puts private in place as the index the way git does: into the lock file, then the
// lock file over the index. Once private is the lock file, a failure leaves it there, as git
// leaves a lock holding the new index for its recovery step.
func installIndex(lock *os.File, private, lockPath, indexPath string) error {
	if err := lock.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(private); errors.Is(err, fs.ErrNotExist) {
		// The action left no index (an unborn branch with nothing staged): none is git's empty one.
		if err := os.Remove(indexPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		// Nothing is renamed over the index here, so the lock goes with this arm.
		if err := os.Remove(lockPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.Rename(private, lockPath); err != nil {
		return err
	}
	if err := lockToIndex(lockPath, indexPath); err != nil {
		return lockHoldsIndexError{err}
	}
	return nil
}

// lockHoldsIndexError is the last install step failing: the lock file holds the new index.
type lockHoldsIndexError struct{ err error }

func (e lockHoldsIndexError) Error() string {
	return "the new index could not be put in place; .git/index.lock holds it: " + e.err.Error()
}
func (e lockHoldsIndexError) Unwrap() error { return e.err }

// commitOnClaim commits what dir's index holds, if its status still has snapshot. What a
// pre-commit hook stages is part of the commit. refused is true when the claim no longer holds,
// before or after git ran: nothing is published then, and an outside writer's HEAD is kept.
func commitOnClaim(ctx context.Context, dir, snapshot, message string) (out string, refused bool, err error) {
	return underIndexLockStaged(ctx, dir, func(env []string, stage func() error) (string, error) {
		st, ok := claimedStatus(ctx, dir, snapshot)
		if !ok {
			return "", errClaimRefused
		}
		commitStarting(dir)
		out, err := gitCmdEnv(ctx, dir, env, "commit", "-m", message)
		if err != nil {
			return out, err
		}
		// From here the private index is git's index for whatever HEAD holds, as plain git leaves
		// it: a crash leaves it in index.lock, and every answer below installs it, but the take-back.
		if serr := stage(); serr != nil {
			return out, keepIndexError{serr}
		}
		commitFinished(dir)
		moved, err := headMovedUnder(ctx, dir, &st, out)
		if err != nil {
			// The error names what happened; git's summary would read as a success.
			return "", keepIndexError{err}
		}
		if moved {
			return out, errClaimRefused
		}
		return out, nil
	})
}

// headMovedUnder reports whether the commit git made, named in its summary line out, has other
// parents than the HEAD and MERGE_HEAD the claim checked: another writer moved HEAD before the
// commit. The commit is then taken back by an expected-old update, which keeps that writer's HEAD.
// A HEAD that is no longer that commit (a hook or another writer moved it after) is left alone
// and answered as an error.
func headMovedUnder(ctx context.Context, dir string, st *porcelainStatus, out string) (bool, error) {
	short, ok := committedOID(out)
	if !ok {
		return false, errors.New("git commit named no commit; check the history")
	}
	made, err := gitCmd(ctx, dir, "rev-parse", "--verify", short+"^{commit}")
	if err != nil {
		return false, err
	}
	if head, herr := gitCmd(ctx, dir, "rev-parse", "--verify", "HEAD"); herr != nil || head != made {
		return false, fmt.Errorf("HEAD moved off the new commit %s while it was made; nothing was changed back, so check the history", short)
	}
	parentsOut, err := gitCmd(ctx, dir, "rev-parse", made+"^@")
	if err != nil {
		return false, err
	}
	parents := strings.Fields(parentsOut)
	var want []string
	if st.head != "" {
		want = append(want, st.head)
	}
	want = append(want, st.mergeHeads...)
	if slices.Equal(parents, want) {
		return false, nil
	}
	restore := []string{subUpdateRef, "-d", "HEAD", made}
	if len(parents) > 0 {
		restore = []string{subUpdateRef, "HEAD", parents[0], made}
	}
	if out, err := gitCmd(ctx, dir, restore...); err != nil {
		return true, fmt.Errorf("HEAD moved during the commit, and taking the commit back failed: %w: %s", err, out)
	}
	return true, nil
}

// copyIndex copies the index at indexPath to a new file beside it, answering its path. The copy
// keeps the index's mode, so other readers keep their access, and its mtime, which git's
// racy-entry check compares entries against. A missing index copies as no file: git reads a
// missing index as empty.
func copyIndex(indexPath string) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	name := filepath.Join(filepath.Dir(indexPath), "index.marotte-"+hex.EncodeToString(suffix[:]))
	src, err := os.Open(indexPath) // #nosec G304 -- the index git named
	if errors.Is(err, fs.ErrNotExist) {
		return name, nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	fi, err := src.Stat()
	if err != nil {
		return "", err
	}
	dst, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm()) // #nosec G304 -- beside the index, a name this call made
	if err != nil {
		return "", err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		// fchmod is not subject to the umask that trimmed the create.
		err = dst.Chmod(fi.Mode().Perm())
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chtimes(name, fi.ModTime(), fi.ModTime())
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// gitPathOf is the absolute path git uses for name in dir's repository (`git rev-parse
// --git-path`), which differs from .git/<name> in a linked worktree.
func gitPathOf(ctx context.Context, dir, name string) (string, error) {
	p, err := gitCmd(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", name)
	if err != nil {
		return "", err
	}
	return p, nil
}

// committedOID is the commit git commit's summary line names: "[<branch> <oid>] <subject>", with
// "(root-commit)" or "detached HEAD" around the branch. A branch name holds no space, so the first
// token after it that is hex closed by ']' is the commit; a hook's own summary lines come first.
func committedOID(out string) (string, bool) {
	// git prints its summary after every hook ran, so the last such line is its own.
	found := ""
	for line := range strings.SplitSeq(out, "\n") {
		if !strings.HasPrefix(line, "[") {
			continue
		}
		for _, tok := range strings.Fields(line)[1:] {
			oid, closed := strings.CutSuffix(tok, "]")
			if closed && len(oid) >= 4 && strings.Trim(oid, "0123456789abcdef") == "" {
				found = oid
				break
			}
		}
	}
	return found, found != ""
}
