// A commit takes git's own index lock before it checks the claim and keeps it until the new index
// is installed, so nothing that writes the index runs in between. git commit itself works on a
// private copy of the index, which is where the repository's hooks stage too.

package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// commitStarting runs after the claim is checked and before git commit starts. A var for tests,
// which move HEAD there as an outside writer would.
var commitStarting = func(string) {}

// errIndexLocked is another git command holding the index, whose lock git leaves in place.
var errIndexLocked = errors.New("another git command is using this repository's index; try again when it has finished")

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
	indexPath, err := gitPathOf(ctx, dir, "index")
	if err != nil {
		return "", false, err
	}
	lockPath := indexPath + ".lock"
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666) // #nosec G304 -- git's own lock file beside the index git named
	if errors.Is(err, fs.ErrExist) {
		return "", false, errIndexLocked
	}
	if err != nil {
		return "", false, err
	}
	installed := false
	defer func() {
		_ = lock.Close()
		if !installed {
			_ = os.Remove(lockPath)
		}
	}()
	private, err := copyIndex(indexPath)
	if err != nil {
		return "", false, err
	}
	defer func() {
		if !installed {
			_ = os.Remove(private)
		}
	}()
	out, err = act([]string{"GIT_INDEX_FILE=" + private})
	if errors.Is(err, errClaimRefused) {
		return out, true, nil
	}
	if err != nil {
		return out, false, err
	}
	if err := installIndex(lock, private, lockPath, indexPath); err != nil {
		return out, false, err
	}
	installed = true
	return out, false, nil
}

// errClaimRefused is an action finding, after git ran, that the claim no longer held.
var errClaimRefused = errors.New("the repository changed during the action")

// installIndex puts private in place as the index the way git does: into the lock file, then the
// lock file over the index.
func installIndex(lock *os.File, private, lockPath, indexPath string) error {
	if err := lock.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(private); errors.Is(err, fs.ErrNotExist) {
		// The action left no index (an unborn branch with nothing staged): none is git's empty one.
		return os.Remove(indexPath)
	}
	if err := os.Rename(private, lockPath); err != nil {
		return err
	}
	return os.Rename(lockPath, indexPath)
}

// commitOnClaim commits what dir's index holds, if its status still has snapshot. What a
// pre-commit hook stages is part of the commit. refused is true when the claim no longer holds,
// before or after git ran: nothing is published then, and an outside writer's HEAD is kept.
func commitOnClaim(ctx context.Context, dir, snapshot, message string) (out string, refused bool, err error) {
	return onClaim(ctx, dir, snapshot, func(st *porcelainStatus, env []string) (string, error) {
		commitStarting(dir)
		out, err := gitCmdEnv(ctx, dir, env, "commit", "-m", message)
		if err != nil {
			return out, err
		}
		moved, err := headMovedUnder(ctx, dir, st)
		if err != nil {
			return out, err
		}
		if moved {
			return out, errClaimRefused
		}
		return out, nil
	})
}

// headMovedUnder reports whether the commit git made has other parents than the HEAD and
// MERGE_HEAD the claim checked: another writer moved HEAD in between. The commit is then taken
// back by an expected-old update, which keeps that writer's HEAD.
func headMovedUnder(ctx context.Context, dir string, st *porcelainStatus) (bool, error) {
	made, err := gitCmd(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false, err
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

// copyIndex copies the index at indexPath to a new file beside it, answering its path. A missing
// index copies as an empty file's absence: git reads a missing index as empty.
func copyIndex(indexPath string) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(indexPath), "index.marotte-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	data, err := os.ReadFile(indexPath) // #nosec G304 -- the index git named
	switch {
	case errors.Is(err, fs.ErrNotExist):
		_ = f.Close()
		return name, os.Remove(name)
	case err != nil:
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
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
