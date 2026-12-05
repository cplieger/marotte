package composition

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/cplieger/marotte/internal/pathless"
	"github.com/cplieger/marotte/internal/workspace"
)

// The roots a marotte writes into, each claimed by exactly one process.
const (
	roleConfigDir = "config_dir"
	roleKiroHome  = "kiro_home"
	roleToolsDir  = "tools_dir"
)

const lockFileName = "marotte.lock"

// roleVar is the setting each role's folder comes from, the name a refusal gives the folder: its path is operator
// input and stays out of the log.
var roleVar = map[string]string{roleConfigDir: configDirVar, roleKiroHome: "KIRO_HOME", roleToolsDir: toolsDirVar}

// ownedRoot is one folder this process writes into, under the role the logs name it by.
type ownedRoot struct{ role, dir string }

// ownedRoots lists every root Build's writers reach. KIRO_WORK_DIR is not one: two instances on
// one workspace with separate homes are a supported shape.
func ownedRoots(cfg *Config) []ownedRoot {
	roots := []ownedRoot{{roleConfigDir, cfg.ConfigDir}}
	if home, err := workspace.KiroHomeDir(); err != nil {
		slog.Warn("could not lock this folder for this instance, so a second marotte on it would not be refused",
			"root", roleKiroHome, "error", pathless.Cause(err))
	} else {
		roots = append(roots, ownedRoot{roleKiroHome, home})
	}
	if toolsDir, _ := cfg.Tools.use(); toolsDir != "" {
		roots = append(roots, ownedRoot{roleToolsDir, toolsDir})
	}
	return roots
}

// heldRoots keeps the claimed folders and lock files open. It must stay reachable for the process lifetime:
// an unreachable *os.File is closed by its finalizer, and closing the fd drops the flock.
type heldRoots struct {
	// claimed maps each role whose folder is locked to its dir; full, each whose marotte.lock is too.
	claimed map[string]string
	full    map[string]string
	files   []*os.File
}

func (h *heldRoots) release() {
	for _, f := range h.files {
		// The fd holds no pending writes, so a close error changes nothing.
		_ = f.Close()
	}
	h.files = nil
	h.claimed = nil
	h.full = nil
}

// fullyHeldKiroHome answers kiro_home's dir when this process holds both its folder and its
// marotte.lock, which excludes every other marotte on this kernel and on any host sharing the folder.
func (h *heldRoots) fullyHeldKiroHome() (string, bool) {
	dir, ok := h.full[roleKiroHome]
	return dir, ok
}

// share gives role the claim first took on the same folder, full only when first's is.
func (h *heldRoots) share(first string, r ownedRoot) {
	if _, ok := h.claimed[first]; ok {
		h.claimed[r.role] = r.dir
	}
	if _, ok := h.full[first]; ok {
		h.full[r.role] = r.dir
	}
}

// rootHeldError is claimRoots' refusal: another process holds the root's lock.
type rootHeldError struct {
	Role, Dir string
	// HolderPID is the pid written in the lock file, 0 when the holder has not written it or the
	// file is gone.
	HolderPID int
}

func (e *rootHeldError) Error() string {
	if e.HolderPID == 0 {
		return fmt.Sprintf("another marotte instance holds the %s folder", roleVar[e.Role])
	}
	return fmt.Sprintf("another marotte instance (pid %d) holds the %s folder", e.HolderPID, roleVar[e.Role])
}

// claimRoots claims every root through lockRoot (its folder and marotte.lock) and writes this pid
// there. A root another process holds logs an ERROR, releases every claim taken so far and
// returns *rootHeldError. A failure before the folder lock warns and boots on without that root's
// claim; a later lock-file failure warns and keeps the folder claim. The kernel drops a flock when
// its holder exits, SIGKILL included.
func claimRoots(roots []ownedRoot) (*heldRoots, error) {
	held := &heldRoots{claimed: make(map[string]string, len(roots)), full: make(map[string]string, len(roots))}
	// A second flock on another fd of the same file conflicts inside one process, so a folder
	// reached under two roles or through a symlink is claimed once, and shares that claim.
	claimedBy := make(map[string]string, len(roots))
	for _, r := range roots {
		if r.dir == "" {
			continue
		}
		key, err := resolveRoot(r.dir)
		if err != nil {
			warnUnclaimed(r, err)
			continue
		}
		if first, dup := claimedBy[key]; dup {
			held.share(first, r)
			continue
		}
		claimedBy[key] = r.role
		files, full, err := lockRoot(r)
		if refused, ok := errors.AsType[*rootHeldError](err); ok {
			slog.Error("another marotte instance holds this folder, so this one is refusing to start",
				"root", refused.Role, "holder_pid", refused.HolderPID,
				"hint", "each marotte needs its own KIRO_CONFIG_DIR, KIRO_HOME and MAROTTE_TOOLS_DIR; stop the other one or point this one at separate folders. holder_pid is the process id inside the holder's own container")
			held.release()
			return nil, err
		}
		if err != nil {
			warnUnclaimed(r, err)
			continue
		}
		held.files = append(held.files, files...)
		held.claimed[r.role] = r.dir
		if full {
			held.full[r.role] = r.dir
		}
	}
	return held, nil
}

// resolveRoot creates dir, then answers its symlink-resolved path, which needs dir to exist.
func resolveRoot(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

// lockRoot flocks the folder itself, which deleting marotte.lock cannot release, then marotte.lock,
// which a build that locks only the file checks, as does a marotte on another host of a network
// share (a folder's flock is local to one kernel there). A folder held but a marotte.lock that
// cannot be opened or locked for another cause keeps the folder's claim and warns; the bool reports
// that marotte.lock is held too.
func lockRoot(r ownedRoot) ([]*os.File, bool, error) {
	path := filepath.Join(r.dir, lockFileName)
	dir, err := os.Open(r.dir)
	if err != nil {
		return nil, false, err
	}
	if err = flockNB(dir); err != nil {
		_ = dir.Close()
		return nil, false, lockFailure(r, path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		if err = flockNB(f); err != nil {
			_ = f.Close()
		}
	}
	if errors.Is(err, syscall.EWOULDBLOCK) {
		_ = dir.Close()
		return nil, false, lockFailure(r, path, err)
	}
	if err != nil {
		slog.Warn("locked this folder but not its lock file, so a marotte on another host would not be refused",
			"root", r.role, "lock_file", lockFileName, "error", pathless.Cause(err))
		return []*os.File{dir}, false, nil
	}
	if err := writeHolderPID(f); err != nil {
		slog.Warn("locked this folder but could not record this pid in its lock file",
			"root", r.role, "lock_file", lockFileName, "error", pathless.Cause(err))
	}
	return []*os.File{dir, f}, true, nil
}

func flockNB(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// lockFailure is a *rootHeldError for contention, naming the pid the holder wrote into path.
func lockFailure(r ownedRoot, path string, err error) error {
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return &rootHeldError{Role: r.role, Dir: r.dir, HolderPID: readHolderPID(path)}
	}
	return fmt.Errorf("flock: %w", err)
}

func writeHolderPID(f *os.File) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return err
}

// readHolderPID answers 0 for a missing, empty or unparsable file: the holder locks before it writes.
func readHolderPID(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 32))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	return pid
}

func warnUnclaimed(r ownedRoot, err error) {
	slog.Warn("could not lock this folder for this instance, so a second marotte on it would not be refused",
		"root", r.role, "error", pathless.Cause(err))
}
