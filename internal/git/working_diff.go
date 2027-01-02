package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/procgroup"
	"golang.org/x/sys/unix"
)

// workingDiffTimeout bounds one WorkingDiff; a diff is local, so a wait longer
// than this is a wedged filesystem, not a slow remote.
const workingDiffTimeout = 10 * time.Second

// maxChangedPathBytes bounds the listing of changes WorkingDiff checks, and so their count; over it the diff is
// refused, since an entry cut from the listing would go unchecked. A var so a test can lower it.
var maxChangedPathBytes = 1 << 20

// errTooManyChanges refuses a diff whose listing of changes exceeds maxChangedPathBytes.
var errTooManyChanges = errors.New("too many changed paths to check")

// ErrNotARepo is WorkingDiff's answer for a directory with no git directory it
// may use: none at all, or one that resolves outside the root.
var ErrNotARepo = errors.New("not a git repository")

// WorkingDiff returns the staged and unstaged diff of the repository at name inside root, each cut to maxBytes and
// made of the changes hides admits (work-tree-relative, slash-separated paths) among those listed when it ran: no
// change listed later, neither the name nor the bytes of a path hides reports, no symlink target it reports, and no
// work-tree file in a folder refusesDir reports (an open directory fd) reach the output. Submodules are left out.
// Work-tree files are shown as stored on disk, before git's clean conversion (eol, autocrlf, filter drivers). git
// gets descriptors opened through root as GIT_WORK_TREE, GIT_DIR and GIT_COMMON_DIR, which outrank core.worktree, so
// no swapped component, outside .git or core.worktree can point it elsewhere. envAllow is WithEnvAllow's.
func WorkingDiff(ctx context.Context, root *os.Root, name string, envAllow kirorelease.EnvAllow, maxBytes int, hides func(path string) bool, refusesDir func(fd int) bool) (staged, unstaged string, err error) {
	if ctx.Err() != nil {
		return "", "", ErrNotARepo
	}
	repo, err := openRepo(root, name)
	if err != nil {
		return "", "", err
	}
	defer repo.close()
	repoOpened()
	ctx, cancel := context.WithTimeout(withEnvAllow(ctx, envAllow), workingDiffTimeout)
	defer cancel()
	staged, err = diffOutput(ctx, repo, maxBytes, hides, refusesDir, true)
	if err != nil {
		return "", "", err
	}
	unstaged, err = diffOutput(ctx, repo, maxBytes, hides, refusesDir, false)
	return staged, unstaged, err
}

var repoOpened = func() {}

// pinnedRepo holds the descriptors git is pointed at. git inherits them as
// ExtraFiles, so each path names the CHILD's descriptor: files[i] is its fd
// 3+i.
type pinnedRepo struct {
	workTree, gitDir, commonDir string
	files                       []*os.File
}

func (r *pinnedRepo) close() {
	for _, f := range r.files {
		_ = f.Close()
	}
}

func (r *pinnedRepo) keep(f *os.File) string {
	r.files = append(r.files, f)
	return "/proc/self/fd/" + strconv.Itoa(2+len(r.files))
}

func openRepo(root *os.Root, name string) (*pinnedRepo, error) {
	wt, err := root.OpenFile(name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open work tree: %w", err)
	}
	repo := &pinnedRepo{}
	repo.workTree = repo.keep(wt)
	gitDir, gitRel, err := openGitDir(root, wt, name)
	if err != nil {
		repo.close()
		return nil, err
	}
	repo.gitDir = repo.keep(gitDir)
	common, err := openCommonDir(root, gitDir, gitRel)
	if err != nil {
		repo.close()
		return nil, err
	}
	if common != nil {
		repo.commonDir = repo.keep(common)
	}
	return repo, nil
}

// The root-relative paths are joined without cleaning so os.Root resolves each ".." after following
// the symlinks before it, as git does.
func openGitDir(root *os.Root, wt *os.File, name string) (*os.File, string, error) {
	rel := name + "/" + gitDirName
	g, err := openNoFollow(wt, gitDirName)
	if errors.Is(err, unix.ELOOP) {
		g, err = root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	if err != nil {
		return nil, "", ErrNotARepo
	}
	st, err := g.Stat()
	switch {
	case err != nil:
	case st.IsDir():
		return g, rel, nil
	case st.Mode().IsRegular():
		target, ok := readGitFile(g)
		_ = g.Close()
		if !ok {
			return nil, "", ErrNotARepo
		}
		return openInRoot(root, name, target)
	}
	_ = g.Close()
	return nil, "", ErrNotARepo
}

// openCommonDir opens the common directory a linked worktree's git directory
// names in its commondir file, or returns nil when it names none.
func openCommonDir(root *os.Root, gitDir *os.File, gitRel string) (*os.File, error) {
	f, err := openNoFollow(gitDir, "commondir")
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrNotARepo
	}
	raw, err := io.ReadAll(io.LimitReader(f, headDocMaxBytes))
	_ = f.Close()
	target := strings.TrimSpace(string(raw))
	if err != nil || target == "" {
		return nil, ErrNotARepo
	}
	common, _, err := openInRoot(root, gitRel, target)
	return common, err
}

func openInRoot(root *os.Root, base, target string) (*os.File, string, error) {
	rel := base + "/" + target
	if filepath.IsAbs(target) {
		var ok bool
		if rel, ok = rootRelative(root, target); !ok {
			return nil, "", ErrNotARepo
		}
	}
	d, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", ErrNotARepo
	}
	return d, rel, nil
}

// rootRelative maps an absolute target under root to a root-relative path. git
// writes the real path of the main repository, so the root's own path is tried
// both as opened and with its symlinks resolved.
func rootRelative(root *os.Root, target string) (string, bool) {
	bases := []string{root.Name()}
	if resolved, err := filepath.EvalSymlinks(root.Name()); err == nil {
		bases = append(bases, resolved)
	}
	for _, base := range bases {
		rel, err := filepath.Rel(base, target)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return rel, true
		}
	}
	return "", false
}

func readGitFile(f *os.File) (string, bool) {
	raw, err := io.ReadAll(io.LimitReader(f, headDocMaxBytes))
	if err != nil {
		return "", false
	}
	return parseGitFile(string(raw))
}

func openNoFollow(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// diffOutput writes a patch for each change the raw listing names and hides admits, its content picked by object id:
// a staged entry from its two blobs, an unstaged one from its index blob and the work-tree file read beneath the
// pinned work tree. No path reaches git, since a pathspec also matches every path below the name it gives.
func diffOutput(ctx context.Context, repo *pinnedRepo, maxBytes int, hides func(string) bool, refusesDir func(int) bool, cached bool) (string, error) {
	if _, err := resolveGitBinary(); err != nil {
		return "", errGitUnavailable
	}
	entries, err := admittedEntries(ctx, repo, hides, cached)
	if err != nil || len(entries) == 0 {
		return "", err
	}
	var ids []string
	for _, e := range entries {
		if e.oldMode != absentMode {
			ids = append(ids, e.oldID)
		}
		if cached && e.newMode != absentMode {
			ids = append(ids, e.newID)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := gitExec(ctx, repo.workTreeDir(), "cat-file", "--batch")
	repo.pin(cmd)
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("git cat-file: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return "", fmt.Errorf("git cat-file: %w", err)
	}
	out := &headBuffer{max: maxBytes}
	err = writePatches(out, entries, &blobStream{r: bufio.NewReader(stdout), limit: maxBytes}, repo, hides, refusesDir, cached)
	// The patches may stop before every blob is read, so git is stopped rather than drained.
	cancel()
	_ = cmd.Wait()
	if err != nil {
		return "", fmt.Errorf("git cat-file: %w", err)
	}
	return string(out.buf), nil
}

func writePatches(out *headBuffer, entries []rawEntry, blobs *blobStream, repo *pinnedRepo, hides func(string) bool, refusesDir func(int) bool, cached bool) error {
	for _, e := range entries {
		if out.cut {
			return nil
		}
		before, after := side{missing: true}, side{missing: true}
		var err error
		if e.oldMode != absentMode {
			if before, err = blobs.next(e.oldID); err != nil {
				return err
			}
		}
		switch {
		case e.newMode == absentMode:
		case cached:
			if after, err = blobs.next(e.newID); err != nil {
				return err
			}
		default:
			after = readWorkTree(repo, e.path, e.newMode, blobs.limit, refusesDir)
		}
		before = withheldLink(before, e.oldMode, e.path, hides)
		after = withheldLink(after, e.newMode, e.path, hides)
		writePatch(out, &e, before, after)
	}
	return nil
}

// absentMode is a raw listing's mode for the side a change adds or deletes; gitlinkMode is a submodule's.
const (
	absentMode  = "000000"
	symlinkMode = "120000"
	gitlinkMode = "160000"
)

// rawEntry is one `git diff --raw -z --no-renames` change.
type rawEntry struct {
	oldMode, newMode, oldID, newID, status, path string
}

// admittedEntries lists the changes with --raw, which names each file, never a folder, and keeps those hides admits,
// leaving out every submodule. --no-renames splits a rename so its source is checked too.
func admittedEntries(ctx context.Context, repo *pinnedRepo, hides func(string) bool, cached bool) ([]rawEntry, error) {
	listing := &headBuffer{max: maxChangedPathBytes}
	args := []string{"diff", "--raw", "-z", "--no-abbrev", "--no-renames"}
	if cached {
		args = append(args, "--cached")
	}
	if err := runGitIn(ctx, repo, listing, args); err != nil {
		return nil, fmt.Errorf("git diff --raw: %w", err)
	}
	if listing.cut {
		return nil, errTooManyChanges
	}
	if len(listing.buf) == 0 {
		return nil, nil
	}
	fields := strings.Split(strings.TrimSuffix(string(listing.buf), "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return nil, errBadListing
	}
	var entries []rawEntry
	for i := 0; i+1 < len(fields); i += 2 {
		e, ok := parseRawEntry(fields[i], fields[i+1])
		if !ok {
			return nil, errBadListing
		}
		if e.oldMode == gitlinkMode || e.newMode == gitlinkMode || hides(e.path) {
			continue
		}
		entries = append(entries, e)
	}
	return entries, nil
}

var errBadListing = errors.New("unexpected git diff --raw output")

func parseRawEntry(meta, name string) (rawEntry, bool) {
	f := strings.Fields(strings.TrimPrefix(meta, ":"))
	if !strings.HasPrefix(meta, ":") || len(f) != 5 || name == "" || !isObjectID(f[2]) || !isObjectID(f[3]) {
		return rawEntry{}, false
	}
	return rawEntry{oldMode: f[0], newMode: f[1], oldID: f[2], newID: f[3], status: f[4], path: name}, true
}

// isObjectID accepts a full SHA-1 or SHA-256 id, so a listed id is never read by cat-file as another kind of name.
func isObjectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// side is one side of a change: its bytes, or why they are not shown.
type side struct {
	data                          []byte
	missing, tooLarge, unreadable bool
}

const blobType = "blob"

// blobStream reads `git cat-file --batch` answers in the order the ids were written.
type blobStream struct {
	r     *bufio.Reader
	limit int
}

func (b *blobStream) next(id string) (side, error) {
	header, err := b.r.ReadString('\n')
	if err != nil {
		return side{}, err
	}
	f := strings.Fields(header)
	if len(f) == 2 && f[0] == id && f[1] == "missing" {
		return side{unreadable: true}, nil
	}
	if len(f) != 3 || f[0] != id {
		return side{}, errBadListing
	}
	size, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil || size < 0 {
		return side{}, errBadListing
	}
	if f[1] != blobType || size > int64(b.limit) {
		if _, err := io.CopyN(io.Discard, b.r, size+1); err != nil {
			return side{}, err
		}
		return side{unreadable: f[1] != blobType, tooLarge: f[1] == blobType}, nil
	}
	data := make([]byte, size+1)
	if _, err := io.ReadFull(b.r, data); err != nil {
		return side{}, err
	}
	return side{data: data[:size]}, nil
}

// withheldLink makes a symlink side unreadable when the path it names, taken from the entry's folder, is absolute,
// climbs above the work tree or is one hides reports: the entry's own check reads the work tree, where the link may
// no longer be.
func withheldLink(s side, mode, name string, hides func(string) bool) side {
	if mode != symlinkMode || s.data == nil {
		return s
	}
	target := string(s.data)
	joined := path.Join(path.Dir(name), target)
	if path.IsAbs(target) || joined == ".." || strings.HasPrefix(joined, "../") || hides(joined) {
		return side{unreadable: true}
	}
	return s
}

// readWorkTree reads name beneath the pinned work tree without following any symlink, as git sees the tree: a link
// gives the path it names, and a name now missing is an absent side. A name whose type is no longer the one the
// listing gave (mode), or whose folder refusesDir reports by the object opened, is unreadable, so neither a file
// swapped for a link nor a protected folder moved onto the listed one after the guard's check is shown.
func readWorkTree(repo *pinnedRepo, name, mode string, limit int, refusesDir func(int) bool) side {
	dir, err := openBeneath(int(repo.files[0].Fd()), path.Dir(name), unix.O_PATH|unix.O_DIRECTORY)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return side{missing: true}
	}
	if err != nil {
		return side{unreadable: true}
	}
	defer unix.Close(dir)
	if refusesDir(dir) {
		return side{unreadable: true}
	}
	leaf := path.Base(name)
	var st unix.Stat_t
	if err := unix.Fstatat(dir, leaf, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return side{missing: errors.Is(err, unix.ENOENT), unreadable: !errors.Is(err, unix.ENOENT)}
	}
	switch {
	case st.Mode&unix.S_IFMT == unix.S_IFLNK && mode == symlinkMode:
		buf := make([]byte, unix.PathMax)
		n, err := unix.Readlinkat(dir, leaf, buf)
		if err != nil {
			return side{unreadable: true}
		}
		return side{data: buf[:n]}
	case st.Mode&unix.S_IFMT == unix.S_IFREG && strings.HasPrefix(mode, "100"):
		return readRegularAt(dir, leaf, limit)
	}
	return side{unreadable: true}
}

func readRegularAt(dir int, leaf string, limit int) side {
	fd, err := unix.Openat(dir, leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return side{unreadable: true}
	}
	f := os.NewFile(uintptr(fd), leaf)
	defer f.Close()
	if fi, statErr := f.Stat(); statErr != nil || !fi.Mode().IsRegular() {
		return side{unreadable: true}
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	switch {
	case err != nil:
		return side{unreadable: true}
	case len(data) > limit:
		return side{tooLarge: true}
	}
	return side{data: data}
}

// openBeneath opens rel under dirfd in one openat2 call that follows no symlink, magic link or "..", retrying the
// EAGAIN a concurrent rename answers a bounded number of times. See openat2(2), RESOLVE_BENEATH.
func openBeneath(dirfd int, rel string, flags int) (int, error) {
	how := unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC), //nolint:gosec // G115: open flags are small positive constants.
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	}
	var err error
	for range 8 {
		var fd int
		if fd, err = unix.Openat2(dirfd, rel, &how); !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			return fd, err
		}
	}
	return -1, err
}

// writePatch writes one change in git's patch form, its paths quoted when they hold a byte that would break a line.
func writePatch(w io.Writer, e *rawEntry, before, after side) {
	fmt.Fprintf(w, "diff --git %s %s\n", quotePatchPath("a/"+e.path), quotePatchPath("b/"+e.path))
	switch {
	case e.status == "U":
		_, _ = io.WriteString(w, "* Unmerged path\n")
		return
	case before.missing && after.missing:
		return
	case before.missing:
		fmt.Fprintf(w, "new file mode %s\n", e.newMode)
	case after.missing:
		fmt.Fprintf(w, "deleted file mode %s\n", e.oldMode)
	case e.oldMode != e.newMode:
		fmt.Fprintf(w, "old mode %s\nnew mode %s\n", e.oldMode, e.newMode)
	}
	writeContent(w, e.path, before, after)
}

func writeContent(w io.Writer, name string, before, after side) {
	a, b := quotePatchPath("a/"+name), quotePatchPath("b/"+name)
	if before.missing {
		a = "/dev/null"
	}
	if after.missing {
		b = "/dev/null"
	}
	switch {
	case before.unreadable || after.unreadable:
		_, _ = io.WriteString(w, "(contents could not be read)\n")
	case before.tooLarge || after.tooLarge:
		_, _ = io.WriteString(w, "(contents too large to show)\n")
	case isBinary(before.data) || isBinary(after.data):
		fmt.Fprintf(w, "Binary files %s and %s differ\n", a, b)
	default:
		if hunks := unifiedHunks(before.data, after.data); hunks != nil {
			fmt.Fprintf(w, "--- %s\n+++ %s\n", a, b)
			_, _ = w.Write(hunks)
		}
	}
}

// isBinary is git's test: a NUL in the first 8000 bytes.
func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}

func quotePatchPath(p string) string {
	if strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '"' || r == '\\' }) {
		return strconv.Quote(p)
	}
	return p
}

func runGitIn(ctx context.Context, repo *pinnedRepo, out io.Writer, args []string) error {
	cmd := gitExec(ctx, repo.workTreeDir(), args...)
	repo.pin(cmd)
	cmd.Stdout = out
	return procgroup.WaitErr(cmd.Run())
}

// workTreeDir is the work tree as the child process names it: it chdirs before exec while it still holds the
// parent's descriptors, so git runs in the directory the caller opened even if a component of its pathname has
// been swapped since.
func (r *pinnedRepo) workTreeDir() string {
	return "/proc/self/fd/" + strconv.Itoa(int(r.files[0].Fd()))
}

func (r *pinnedRepo) pin(cmd *exec.Cmd) {
	cmd.ExtraFiles = r.files
	cmd.Env = append(cmd.Env, "GIT_DIR="+r.gitDir, "GIT_WORK_TREE="+r.workTree)
	if r.commonDir != "" {
		cmd.Env = append(cmd.Env, "GIT_COMMON_DIR="+r.commonDir)
	}
}

// headBuffer keeps the first max bytes and accepts the rest silently, so git
// never sees a short write and the output stays bounded; cut reports a drop.
type headBuffer struct {
	buf []byte
	max int
	cut bool
}

func (h *headBuffer) Write(p []byte) (int, error) {
	room := max(h.max-len(h.buf), 0)
	h.buf = append(h.buf, p[:min(room, len(p))]...)
	h.cut = h.cut || len(p) > room
	return len(p), nil
}
