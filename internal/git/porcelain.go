// ONE `git status` (porcelain v2) per repository, plus its parser: branch, ahead/behind and stash
// counts ride as header records. `remote get-url origin` stays separate because v2 reports the
// upstream ref, not the URL. Format: gitstatus(1) "Porcelain Format Version 2".

package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/marotte/internal/logsafe"
)

// `-z` for NUL-delimited records (see parsePorcelainV2) and `-uall` so untracked files inside a new
// directory are listed individually rather than collapsing to a directory the walk skips.
var statusArgs = []string{
	"status", "--porcelain=v2", "--branch", "--show-stash", "-z", "-uall",
}

// Branch is empty for a detached HEAD. Ahead and Behind are 0 when the branch tracks nothing (git
// omits the header), deliberately indistinguishable from being in sync. Conflicted comes from v2's
// unmerged RECORD TYPE, not from reading XY letters.
type porcelainStatus struct {
	// Snapshot names the tree this status read saw (statusSnapshotID); empty for a failed read.
	Snapshot   string
	Branch     string
	Files      []gitFile
	Ahead      int
	Behind     int
	Stashes    int
	Conflicted bool
}

// The error survives because callers differ: the dashboard degrades to empty counts, a discard
// refuses, pull-all treats an unreadable tree as unsafe. A failed read still answers the branch,
// read off .git/HEAD.
func readStatus(ctx context.Context, dir string) (porcelainStatus, error) {
	return readStatusHashing(ctx, dir, nil)
}

// readStatusHashing is readStatus hashing the content of exactly the unstaged entries hashed
// names by index, or, with hashed nil, of those written within racyWindow of now. The set it
// hashed rides in the snapshot token, so a claim's read rehashes the same paths whatever the
// clock reads by then (claimedStatus).
func readStatusHashing(ctx context.Context, dir string, hashed map[int]bool) (porcelainStatus, error) {
	raw, err := gitExec(ctx, dir, statusArgs...).CombinedOutput()
	if err = gitWaitErr(err); err != nil {
		// Cancellation SIGKILLs the subprocess: an expected partial result, so WARN
		// stays for genuine errors and a busy dashboard logs no kill noise.
		if ctx.Err() != nil {
			slog.Debug("git status canceled", "repo", logsafe.Field(dir), "cause", ctx.Err())
			return porcelainStatus{Branch: headBranch(dir)}, err
		}
		slog.Warn("git status failed", "repo", logsafe.Field(dir),
			"error", logsafe.Field(err.Error()), "out", logField(string(raw)))
		return porcelainStatus{Branch: headBranch(dir)}, err
	}
	st := parsePorcelainV2(raw)
	merging := mergeHeads(dir)
	facts, set, err := worktreeFacts(ctx, dir, st.Files, hashed)
	if err != nil {
		if ctx.Err() != nil {
			slog.Debug("git status canceled", "repo", logsafe.Field(dir), "cause", ctx.Err())
			return porcelainStatus{Branch: headBranch(dir)}, err
		}
		slog.Warn("git status: a changed path could not be read", "repo", logsafe.Field(dir), "error", logsafe.Field(err.Error()))
		return porcelainStatus{Branch: headBranch(dir)}, err
	}
	st.Snapshot = statusSnapshotID(raw, facts, merging) + hashedSuffix(set)
	return st, nil
}

// hashedSuffix spells the hashed set onto a snapshot token: "" for none, else "." and the indexes.
func hashedSuffix(set []int) string {
	if len(set) == 0 {
		return ""
	}
	parts := make([]string, len(set))
	for i, n := range set {
		parts[i] = strconv.Itoa(n)
	}
	return "." + strings.Join(parts, ",")
}

// hashedSetOf reads the hashed set back off a snapshot token; ok is false for a malformed one.
func hashedSetOf(snapshot string) (map[int]bool, bool) {
	_, list, found := strings.Cut(snapshot, ".")
	set := map[int]bool{}
	if !found {
		return set, true
	}
	for part := range strings.SplitSeq(list, ",") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, false
		}
		set[n] = true
	}
	return set, true
}

// mergeHeads are the commits MERGE_HEAD names, none outside a merge. git status reports no such
// header, so the snapshot reads them here.
func mergeHeads(dir string) []string {
	gd := gitDirOf(dir)
	if gd == "" {
		return nil
	}
	return strings.Fields(readSmallFile(filepath.Join(gd, "MERGE_HEAD")))
}

// worktreeLstat is os.Lstat. A var for tests, which answer an error no absent path gives.
var worktreeLstat = os.Lstat

// racyWindow is how close to the status read a file's mtime must be for its content to be read:
// a rewrite inside one tick of a coarse clock keeps every stat fact, as git's racy-git rule has it.
// A var for tests, which move the clock's reach instead of sleeping.
var racyWindow = 2 * time.Second

// worktreeFacts is what the worktree holds for each path with an unstaged change, which the status
// records do not carry: its size, modification and change times and inode, its content when hashed
// picks it (hashedSet), or that it is gone. A file edited again after a status read moves them, so
// the snapshot names the bytes the page showed. It answers the indexes it hashed. A stat failure
// other than the path's absence is an error.
func worktreeFacts(ctx context.Context, dir string, files []gitFile, hashed map[int]bool) (out []byte, set []int, err error) {
	var buf []byte // one read buffer for every hashed file
	now := time.Now()
	n := -1
	for i := range files {
		f := &files[i]
		if f.Staged {
			continue
		}
		n++
		out = append(out, f.Path...)
		out = append(out, 0)
		var hashedOne bool
		out, hashedOne, err = appendFileFact(ctx, out, filepath.Join(dir, f.Path), hashed, n, now, &buf) // #nosec G703 -- a path git status listed under dir
		if err != nil {
			return nil, nil, err
		}
		if hashedOne {
			set = append(set, n)
		}
	}
	return out, set, nil
}

// appendFileFact appends one listed path's facts (worktreeFacts) and reports whether it hashed
// the path's content.
func appendFileFact(ctx context.Context, out []byte, p string, hashed map[int]bool, n int, now time.Time, buf *[]byte) (facts []byte, hashedIt bool, err error) {
	info, err := worktreeLstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return append(out, '-'), false, nil
	}
	if err != nil {
		return nil, false, err
	}
	out = appendStatFacts(out, info)
	hash := hashed[n]
	if hashed == nil {
		hash = info.Mode().IsRegular() && now.Sub(info.ModTime()) <= racyWindow
	}
	if hash {
		fact, herr := contentFact(ctx, p, info, buf)
		if herr != nil {
			return nil, false, herr
		}
		out = append(append(out, ':'), fact...)
	}
	return append(out, 0), hash, nil
}

// appendStatFacts appends info's size, modification time, inode and change time.
func appendStatFacts(out []byte, info os.FileInfo) []byte {
	out = strconv.AppendInt(out, info.Size(), 10)
	out = append(out, ':')
	out = strconv.AppendInt(out, info.ModTime().UnixNano(), 10)
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		out = append(out, ':')
		out = strconv.AppendUint(out, sys.Ino, 10)
		// The change time moves on every write, even one that restores the mtime.
		out = append(out, ':')
		out = strconv.AppendInt(out, sys.Ctim.Nano(), 10)
	}
	return out
}

// contentFact is the hash of the whole regular file at p, info's file; "-" when it is no longer
// that file or cannot be opened. The open neither follows a link nor waits on a FIFO put in its
// place, and the read stops with ctx's error once ctx ends, which fails the status read. buf is the
// caller's read buffer, allocated on first use.
func contentFact(ctx context.Context, p string, info os.FileInfo, buf *[]byte) (string, error) {
	// git status lists no path with a .. component. The substring test is the guard form CodeQL's
	// go/path-injection recognises; a name merely holding ".." keeps its stat facts, ctime included.
	clean := filepath.Clean(p)
	if strings.Contains(clean, "..") {
		return "-", nil
	}
	f, err := os.OpenFile(clean, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0) // #nosec G304 -- a path git status listed
	if err != nil {
		return "-", nil
	}
	defer func() { _ = f.Close() }()
	if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() || !os.SameFile(fi, info) {
		return "-", nil
	}
	if *buf == nil {
		*buf = make([]byte, 32<<10)
	}
	sum := sha256.New()
	if _, err := io.CopyBuffer(sum, ctxReader{ctx, f}, *buf); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "-", nil
	}
	return hex.EncodeToString(sum.Sum(nil)[:16]), nil
}

// ctxReader stops a read once ctx ends. A bare Reader too, so io.CopyBuffer uses the caller's
// buffer rather than *os.File's WriteTo with a fresh one per file.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// statusSnapshotID names the tree one `git status` saw, from its raw bytes: HEAD's commit
// (`# branch.oid`) and branch, and every entry with its HEAD and index object names, so the
// index content, the changed and untracked paths and their kinds all move it, a path JSON cannot
// carry included; worktree holds worktreeFacts, so a further edit to a changed file moves it too. The upstream, ahead/behind and stash headers are left out, so a background fetch
// or a stash count never invalidates a claim. Every whole-tree action presents the one its page
// rendered (onClaim).
func statusSnapshotID(raw, worktree []byte, merging []string) string {
	sum := sha256.New()
	var prefix [24]byte
	write := func(rec []byte) {
		// Length-prefixed, so no two record lists hash alike.
		_, _ = sum.Write(append(strconv.AppendInt(prefix[:0], int64(len(rec)), 10), ':'))
		_, _ = sum.Write(rec)
	}
	records := bytes.Split(raw, []byte{0})
	for i := 0; i < len(records); i++ {
		rec := records[i]
		// A rename record's origin is the next NUL field whatever it reads, so it is hashed as
		// part of its record and never mistaken for a header.
		if len(rec) > 0 && rec[0] == '2' && i+1 < len(records) {
			write(rec)
			i++
			write(records[i])
			continue
		}
		if bytes.HasPrefix(rec, []byte("# branch.ab ")) || bytes.HasPrefix(rec, []byte("# branch.upstream ")) ||
			bytes.HasPrefix(rec, []byte("# stash ")) {
			continue
		}
		write(rec)
	}
	for _, m := range merging {
		write([]byte("merge " + m))
	}
	_, _ = sum.Write(worktree)
	var out [sha256.Size]byte
	return hex.EncodeToString(sum.Sum(out[:0])[:16])
}

// headRefPrefix is what .git/HEAD holds for a checked-out branch. Anything else
// is a detached HEAD (a bare object id) or not a HEAD document at all.
const headRefPrefix = "ref: refs/heads/"

// Both documents are one line, so this is purely the hostile-content bound.
const headDocMaxBytes = 4 << 10

// headBranch reads the checked-out branch straight off .git/HEAD, with no subprocess. Empty for a
// detached HEAD, and for anything it cannot read or recognise.
func headBranch(dir string) string {
	gd := gitDirOf(dir)
	if gd == "" {
		return ""
	}
	return parseHeadRef(readSmallFile(filepath.Join(gd, "HEAD")))
}

// gitDirOf is dir's git directory with no subprocess, "" when it has none it can read.
func gitDirOf(dir string) string {
	gitPath := filepath.Join(dir, gitDirName)
	info, err := os.Stat(gitPath) // #nosec G703 -- dir is resolved through repoDir, which refuses ".." and absolute paths
	if err != nil {
		return ""
	}
	if !info.IsDir() {
		// A linked worktree or submodule: .git is a FILE naming the real git directory.
		return resolveGitDirFile(dir, gitPath)
	}
	return gitPath
}

// Empty when the file is not a gitdir pointer.
func resolveGitDirFile(dir, gitFile string) string {
	target, ok := parseGitFile(readSmallFile(gitFile))
	if !ok {
		return ""
	}
	if filepath.IsAbs(target) {
		return target
	}
	return filepath.Join(dir, target)
}

// parseGitFile returns the path a gitfile's `gitdir:` line names.
func parseGitFile(raw string) (string, bool) {
	target, ok := strings.CutPrefix(strings.TrimSpace(raw), "gitdir:")
	target = strings.TrimSpace(target)
	return target, ok && target != ""
}

// readSmallFile reads at most headDocMaxBytes of path, answering "" for anything it
// cannot read. Capped rather than os.ReadFile so a file that is not the expected
// one-liner cannot be pulled into memory whole.
func readSmallFile(path string) string {
	f, err := os.Open(path) // #nosec G703 -- see headBranch; the value is only used when it parses as a HEAD document
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, headDocMaxBytes))
	if err != nil {
		return ""
	}
	return string(raw)
}

// parseHeadRef extracts the branch name from a .git/HEAD document, empty for a
// detached HEAD or any other content. The ref-name check is load-bearing: a `.git`
// file can point its `gitdir:` anywhere, so requiring the prefix AND a valid ref
// name keeps an unrelated file's first line off the dashboard.
func parseHeadRef(doc string) string {
	name, ok := strings.CutPrefix(strings.TrimSpace(doc), headRefPrefix)
	if !ok || !isValidGitRef(name) {
		return ""
	}
	return name
}

// Field counts of the three entry records, from gitstatus(1): the path is the last
// field of a SplitN at that count, so it keeps any spaces it contains.
//
//	1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
//	2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path>
//	u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
const (
	changedFields  = 9
	renamedFields  = 10
	unmergedFields = 11
)

// Pure, so the grammar is testable without git. NUL-separated records: the -z form never quotes a
// path, where the newline form C-quotes non-ASCII into strings git cannot match. Malformed records
// are skipped.
func parsePorcelainV2(raw []byte) porcelainStatus {
	var st porcelainStatus
	records := strings.Split(string(raw), "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 2 {
			continue
		}
		switch rec[0] {
		case '#':
			st.applyHeader(rec)
		case '1':
			st.appendEntry(rec, changedFields, "")
		case '2':
			// Consume the origin path even when the entry does not parse, or it would
			// be walked as its own entry next iteration.
			orig := ""
			if i+1 < len(records) {
				orig = records[i+1]
				i++
			}
			st.appendEntry(rec, renamedFields, orig)
		case 'u':
			st.Conflicted = true
			from := len(st.Files)
			st.appendEntry(rec, unmergedFields, "")
			// The <sub> field reads "N..." for a file and "S<c><m><u>" for a submodule.
			sub := strings.HasPrefix(rec, "u ") && len(rec) > 5 && rec[5] == 'S'
			for j := from; j < len(st.Files); j++ {
				st.Files[j].Conflicted = true
				st.Files[j].submodule = sub
			}
		case '?':
			// `? <path>` has no XY pair, so it carries v1's spelling of untracked.
			st.appendPath('?', '?', rec[2:], "")
		case '!':
			// Ignored files: only emitted with --ignored, which statusArgs omits.
		}
	}
	return st
}

func (st *porcelainStatus) applyHeader(rec string) {
	key, val, found := strings.Cut(strings.TrimPrefix(rec, "# "), " ")
	if !found {
		return
	}
	switch key {
	case "branch.head":
		// git spells a detached HEAD "(detached)"; the wire contract spells it empty.
		if val != "(detached)" {
			st.Branch = val
		}
	case "branch.ab":
		st.Ahead, st.Behind = parseAheadBehind(val)
	case "stash":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			st.Stashes = n
		}
	}
}

// appendEntry parses one changed, renamed or unmerged record and appends its
// rows. fields is the record's field count; orig is the rename origin, empty for
// every other record.
func (st *porcelainStatus) appendEntry(rec string, fields int, orig string) {
	parts := strings.SplitN(rec, " ", fields)
	if len(parts) < fields {
		return
	}
	xy := parts[1]
	if len(xy) != 2 {
		return
	}
	// v2 writes '.' where v1 writes a space for "unchanged on this side".
	st.appendPath(unchangedToSpace(xy[0]), unchangedToSpace(xy[1]), parts[fields-1], orig)
}

// appendPath appends the rows for one status pair through the shared row builder,
// which owns what a status letter means to the UI.
func (st *porcelainStatus) appendPath(x, y byte, path, orig string) {
	// A trailing "/" is a collapsed untracked tree, which -uall already prevents;
	// this guards a git that does not honour it.
	if path == "" || strings.HasSuffix(path, "/") {
		return
	}
	// Kept byte for byte, so the pull pre-flight and the dirty state see every path; the client
	// listing drops the rows JSON cannot carry (clientFiles).
	st.Files = appendStatusEntries(st.Files, x, y, path, orig)
}

// unchangedToSpace maps porcelain v2's '.' onto v1's space, so one row builder
// serves both spellings of "nothing changed on this side".
func unchangedToSpace(c byte) byte {
	if c == '.' {
		return ' '
	}
	return c
}

// parseAheadBehind parses a `# branch.ab` value ("+1 -2"), answering 0, 0 for
// anything that does not parse.
func parseAheadBehind(val string) (ahead, behind int) {
	parts := strings.Fields(val)
	if len(parts) != 2 {
		return 0, 0
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(parts[0], "+")); err == nil && n >= 0 {
		ahead = n
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(parts[1], "-")); err == nil && n >= 0 {
		behind = n
	}
	return ahead, behind
}
