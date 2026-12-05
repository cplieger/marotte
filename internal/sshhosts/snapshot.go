package sshhosts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/cplieger/go/filesafe"
)

// configContext is the context a config file is read in: ssh resolves a relative Include against ~/.ssh in a user
// file and /etc/ssh in a system file, and an included file keeps its includer's.
type configContext uint8

const (
	ctxUser configContext = iota
	ctxSystem
)

const (
	systemConfig = "/etc/ssh/ssh_config"
	systemDir    = "/etc/ssh"
	// maxIncludeDepth is readconf.c's READCONF_MAX_DEPTH: a top file is depth 0 and a file at depth 17 is fatal.
	maxIncludeDepth = 16
)

// One operation's walk budget; the first charge past a limit stops the walk.
const (
	budgetDirs    = 1024
	budgetEntries = 65536
	budgetArgs    = 1024
	budgetFiles   = 256
	budgetMatches = 256
	budgetBytes   = 4 << 20
)

// The unsupported reasons beyond a directive marotte will not evaluate.
const (
	unsupportedTooLarge   = "too_large"
	unsupportedUnresolved = "unresolved"
	// unsupportedRelativePath is a source ssh opens against its caller's working directory, so no one answer holds.
	unsupportedRelativePath = "relative_path"
	// unsupportedPersonalShared is a ~/.ssh/known_hosts the global known-hosts list also reaches.
	unsupportedPersonalShared = "personal_shared"
)

var errConfigUnsupported = errors.New("your ssh config uses something marotte cannot evaluate without running it")

// errBadPermissions is ssh's own refusal of a config file: "Bad owner or permissions".
var errBadPermissions = errors.New("ssh refuses it: bad owner or permissions")

// unsupportedError is a config line marotte will not hand to ssh -G: a Match criterion other than the allow-list, an
// Include it cannot resolve as ssh would, or a closure past the walk budget.
type unsupportedError struct {
	Alias     string
	File      string
	Directive string
	Criterion string
	Reason    string
	Line      int
}

func (e *unsupportedError) Error() string {
	var b strings.Builder
	b.WriteString(errConfigUnsupported.Error())
	if e.File != "" {
		fmt.Fprintf(&b, ": %s line %d", e.File, e.Line)
	}
	fmt.Fprintf(&b, ": %s", e.Directive)
	if e.Criterion != "" {
		b.WriteString(" " + e.Criterion)
	}
	if e.Reason != "" {
		b.WriteString(" (" + e.Reason + ")")
	}
	return b.String()
}

func (e *unsupportedError) Unwrap() error { return errConfigUnsupported }

// unreadableFileError is a file of the closure that cannot be read, or that ssh's mode rule refuses.
type unreadableFileError struct {
	Cause error
	File  string
}

func (e *unreadableFileError) Error() string {
	return errConfigUnreadable.Error() + ": " + e.File + ": " + e.Cause.Error()
}

func (e *unreadableFileError) Unwrap() error { return errConfigUnreadable }

// snapFile is one file of the closure as read. Target is the regular file a symlinked Path resolved to, empty when
// Path is the file itself; Overlay marks the proposed bytes of a Save, which are not on disk yet.
type snapFile struct {
	Path    string
	Target  string
	Data    []byte
	Mtime   syscall.Timespec
	Size    int64
	Dev     uint64
	Ino     uint64
	UID     uint32
	GID     uint32
	Mode    uint32
	Sum     [sha256.Size]byte
	Context configContext
	Overlay bool
}

// snapDir is a directory an Include's glob read.
type snapDir struct {
	Path string
	Dev  uint64
	Ino  uint64
}

// snapInclude is one Include argument: the file and line it sits on, the absolute pattern it resolved to, the
// directories its glob read and the files it matched (indexes into snapshot.files), in glob order.
type snapInclude struct {
	Pattern string
	Dirs    []snapDir
	Matches []int
	File    int
	Line    int
}

// snapshot is the ssh config closure one operation evaluates.
type snapshot struct {
	files    []snapFile
	includes []snapInclude
	// The user and system top files' indexes into files, -1 when ssh found none.
	userTop, systemTop int
}

// nssFiles are the passwd and group databases ssh's getpwent and getgrgid read for this process.
type nssFiles struct {
	Passwd string
	Group  string
}

// processNSS is the databases the process uses: nss_wrapper's when the identity mapping preloads it, else /etc's.
func processNSS() nssFiles {
	n := nssFiles{Passwd: "/etc/passwd", Group: "/etc/group"}
	if !strings.Contains(os.Getenv("LD_PRELOAD"), "libnss_wrapper") {
		return n
	}
	if p := os.Getenv("NSS_WRAPPER_PASSWD"); p != "" {
		n.Passwd = p
	}
	if g := os.Getenv("NSS_WRAPPER_GROUP"); g != "" {
		n.Group = g
	}
	return n
}

// nssDB is the passwd rows and each group's member list.
type nssDB struct {
	groups map[uint32][]string
	users  []nssUser
}

type nssUser struct {
	name string
	uid  int
	gid  uint32
}

// walkInput is what one walk reads: the user top file is Dir/config and the system top file System, Home is the
// passwd home that ~/, %d and ${HOME} name, and Overlay holds proposed bytes by absolute path.
type walkInput struct {
	Overlay   map[string][]byte
	NSS       nssFiles
	Home      string
	Dir       string
	System    string
	SystemDir string
	UID       int
}

type walker struct {
	ctx  context.Context
	in   *walkInput
	snap *snapshot
	db   *nssDB
	// The budget's charges so far.
	dirs, entries, args, files, bytes int
}

// walkSnapshot reads the closure ssh reads for in: the user top file, then the system top file, and every file
// their Include lines reach, active or not, since ssh opens and mode-checks an Include in an inactive block too.
func walkSnapshot(ctx context.Context, in *walkInput) (*snapshot, error) {
	if in.System == "" {
		in.System = systemConfig
	}
	if in.SystemDir == "" {
		in.SystemDir = systemDir
	}
	w := &walker{ctx: ctx, in: in, snap: &snapshot{userTop: -1, systemTop: -1}}
	if err := w.file(in.Dir+"/"+configName, ctxUser, 0, true); err != nil {
		return nil, err
	}
	if len(w.snap.files) > 0 {
		w.snap.userTop = 0
	}
	next := len(w.snap.files)
	// ssh.c reads the system file without CHECKPERM.
	if err := w.file(in.System, ctxSystem, 0, false); err != nil {
		return nil, err
	}
	if len(w.snap.files) > next {
		w.snap.systemTop = next
	}
	return w.snap, nil
}

func (w *walker) tooLarge(what string) error {
	return &unsupportedError{Directive: kwInclude, Reason: unsupportedTooLarge, Criterion: what}
}

func (w *walker) chargeFile(size int) error {
	w.files++
	w.bytes += size
	switch {
	case w.files > budgetFiles:
		return w.tooLarge("files")
	case w.bytes > budgetBytes:
		return w.tooLarge("bytes")
	}
	return nil
}

// file reads path and walks its lines. A missing top file is skipped, as ssh skips it.
func (w *walker) file(path string, cx configContext, depth int, checkPerm bool) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	rec, err := w.read(path, checkPerm)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	rec.Context = cx
	idx := len(w.snap.files)
	w.snap.files = append(w.snap.files, rec)
	for n, line := range strings.Split(string(rec.Data), "\n") {
		if err := w.line(idx, n+1, line, depth); err != nil {
			return err
		}
	}
	return nil
}

// line screens one line of file idx: a Match outside the allow-list refuses, and each Include argument is walked. A
// line ssh refuses to split is left to the -G on the copies, which reports it.
func (w *walker) line(idx, n int, line string, depth int) error {
	kw, args, ok := splitLine(line)
	if !ok {
		return nil
	}
	switch kw {
	case kwMatch:
		if crit, bad := checkMatch(args); bad {
			return &unsupportedError{File: w.snap.files[idx].Path, Line: n, Directive: kwMatch, Criterion: crit}
		}
	case kwInclude:
		for _, arg := range args {
			if err := w.include(idx, n, arg, depth); err != nil {
				return err
			}
		}
	}
	return nil
}

// read opens path as ssh's fopen does, following a symlink to its regular target, and records what it read. The
// overlay's bytes stand in for a path marotte is about to publish.
func (w *walker) read(path string, checkPerm bool) (snapFile, error) {
	if data, ok := w.in.Overlay[path]; ok {
		if err := w.chargeFile(len(data)); err != nil {
			return snapFile{}, err
		}
		return snapFile{
			Path: path, Data: data, Size: int64(len(data)), Sum: sha256.Sum256(data), Overlay: true,
			UID: uint32(w.in.UID), Mode: 0o600, //nolint:gosec // a uid fits uint32
		}, nil
	}
	rec, st, err := w.readDisk(path)
	if err != nil || !checkPerm {
		return rec, err
	}
	ok, err := w.permOK(st.Uid, st.Gid, st.Mode)
	if err != nil {
		return rec, &unreadableFileError{File: path, Cause: err}
	}
	if !ok {
		return rec, &unreadableFileError{File: path, Cause: errBadPermissions}
	}
	return rec, nil
}

// readDisk opens path, following a symlink once to its regular target, and records the bytes and the target.
func (w *walker) readDisk(path string) (snapFile, *syscall.Stat_t, error) {
	rec := snapFile{Path: path}
	open := path
	lst, err := os.Lstat(path)
	if err != nil {
		return rec, nil, w.openErr(path, err)
	}
	if lst.Mode()&fs.ModeSymlink != 0 {
		// Read-only resolution: the link is followed once and its target opened without following further, and
		// both are recorded for the re-check.
		if open, err = filepath.EvalSymlinks(path); err != nil {
			return rec, nil, w.openErr(path, err)
		}
		rec.Target = open
	}
	f, fi, err := filesafe.OpenRegularNoFollow(open)
	if err != nil {
		return rec, nil, w.openErr(path, err)
	}
	defer f.Close()
	if fi.Size() > maxConfigBytes {
		return rec, nil, &unsupportedError{File: path, Directive: kwInclude, Reason: unsupportedTooLarge}
	}
	if cerr := w.chargeFile(int(fi.Size())); cerr != nil {
		return rec, nil, cerr
	}
	data, err := filesafe.ReadBoundedFile(w.ctx, f, maxConfigBytes)
	if err != nil {
		return rec, nil, &unreadableFileError{File: path, Cause: err}
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return rec, nil, &unreadableFileError{File: path, Cause: errors.New("no stat")}
	}
	rec.Data, rec.Size, rec.Sum = data, int64(len(data)), sha256.Sum256(data)
	rec.Dev, rec.Ino, rec.Mtime = st.Dev, st.Ino, st.Mtim
	rec.UID, rec.GID, rec.Mode = st.Uid, st.Gid, st.Mode&0o7777
	return rec, st, nil
}

// openErr keeps a missing file (a dangling link included) as fs.ErrNotExist and makes any other failure the
// file's refusal.
func (w *walker) openErr(path string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fs.ErrNotExist
	}
	return &unreadableFileError{File: path, Cause: err}
}

// permOK is Debian's secure_permissions (misc.c, user-group-modes patch) for the process uid: owned by the uid or
// root, never world-writable, and group-writable only when the group's single member is the file's owner, by
// every passwd row's primary gid and by the group's member list.
func (w *walker) permOK(uid, gid, mode uint32) (bool, error) {
	if uid != 0 && int(uid) != w.in.UID {
		return false, nil
	}
	if mode&0o002 != 0 {
		return false, nil
	}
	if mode&0o020 == 0 {
		return true, nil
	}
	if w.db == nil {
		db, err := readNSS(w.ctx, w.in.NSS)
		if err != nil {
			return false, err
		}
		w.db = db
	}
	return w.db.privateGroup(uid, gid, w.in.UID), nil
}

// privateGroup reports whether gid's only member is owner, the process uid, counting every passwd row whose
// primary group it is and the group's member list.
func (db *nssDB) privateGroup(owner, gid uint32, uid int) bool {
	grp, ok := db.groups[gid]
	if !ok {
		return false
	}
	members := 0
	for _, pw := range db.users {
		if pw.gid != gid {
			continue
		}
		if pw.uid != uid {
			return false
		}
		members++
	}
	if len(grp) == 0 {
		return members > 0
	}
	u, ok := db.byUID(owner)
	return ok && len(grp) == 1 && grp[0] == u.name
}

// include resolves one Include argument of file idx and walks each file it matches, in glob order.
func (w *walker) include(idx, line int, arg string, depth int) error {
	path, cx := w.snap.files[idx].Path, w.snap.files[idx].Context
	w.args++
	if w.args > budgetArgs {
		return w.tooLarge("include arguments")
	}
	if depth+1 > maxIncludeDepth {
		return &unsupportedError{File: path, Line: line, Directive: kwInclude, Reason: "depth"}
	}
	pattern, ok := w.expandInclude(arg, cx)
	if !ok {
		return &unsupportedError{File: path, Line: line, Directive: kwInclude, Reason: unsupportedUnresolved}
	}
	inc := snapInclude{File: idx, Line: line, Pattern: pattern}
	matches, err := w.glob(pattern, &inc)
	if err != nil {
		return err
	}
	if len(matches) > budgetMatches {
		return w.tooLarge("matches")
	}
	at := len(w.snap.includes)
	w.snap.includes = append(w.snap.includes, inc)
	for _, m := range matches {
		next := len(w.snap.files)
		if err := w.file(m, cx, depth+1, true); err != nil {
			return err
		}
		if len(w.snap.files) > next {
			w.snap.includes[at].Matches = append(w.snap.includes[at].Matches, next)
		}
	}
	return nil
}

// expandInclude resolves an Include argument as ssh does (P15, P37): ~/ and %d are the home, ${HOME} the home,
// %% a percent; a relative path is under ~/.ssh in user context and under /etc/ssh in system context. Any other
// token, ~user, or ~ in system context is not resolved.
func (w *walker) expandInclude(arg string, cx configContext) (string, bool) {
	if strings.HasPrefix(arg, "~") {
		if cx == ctxSystem || (len(arg) > 1 && arg[1] != '/') {
			return "", false
		}
		arg = w.in.Home + arg[1:]
	}
	p, ok := expandTokens(arg, w.in.Home)
	if !ok {
		return "", false
	}
	if !strings.HasPrefix(p, "/") {
		base := w.in.Dir
		if cx == ctxSystem {
			base = w.in.SystemDir
		}
		p = base + "/" + p
	}
	return p, true
}

// expandTokens replaces %d and ${HOME} with home and %% with a percent; any other token is unresolved.
func expandTokens(arg, home string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(arg); i++ {
		switch c := arg[i]; {
		case c == '%':
			if i+1 == len(arg) {
				return "", false
			}
			switch arg[i+1] {
			case '%':
				b.WriteByte('%')
			case 'd':
				b.WriteString(home)
			default:
				return "", false
			}
			i++
		case c == '$' && i+1 < len(arg) && arg[i+1] == '{':
			end := strings.IndexByte(arg[i:], '}')
			if end < 0 || arg[i+2:i+end] != "HOME" {
				return "", false
			}
			b.WriteString(home)
			i += end
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

// glob is glob(3) in the C locale over pattern: each component with *, ? or [...] is matched against its
// directory's entries, dotfiles only by a component starting with '.', and the result sorted by byte order. A
// missing directory matches nothing. The overlay's paths are entries of their directory.
func (w *walker) glob(pattern string, inc *snapInclude) ([]string, error) {
	cands := []string{""}
	for part := range strings.SplitSeq(strings.TrimPrefix(pattern, "/"), "/") {
		var next []string
		for _, c := range cands {
			m, err := w.component(c, part, inc)
			if err != nil {
				return nil, err
			}
			next = append(next, m...)
		}
		cands = next
	}
	out := slices.DeleteFunc(cands, func(p string) bool { return !w.exists(p) })
	slices.Sort(out)
	return out, nil
}

// component is the paths under dir that one pattern component names.
func (w *walker) component(dir, part string, inc *snapInclude) ([]string, error) {
	if !hasGlobMagic(part) {
		return []string{dir + "/" + part}, nil
	}
	names, err := w.readDir(dir, inc)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range names {
		if name[0] == '.' && part[0] != '.' {
			continue
		}
		if ok, _ := filepath.Match(globToGo(part), name); ok {
			out = append(out, dir+"/"+name)
		}
	}
	return out, nil
}

// exists is glob's final lstat: a dangling link is a match, which read then skips as ssh's fopen does.
func (w *walker) exists(p string) bool {
	if _, ok := w.in.Overlay[p]; ok {
		return true
	}
	_, err := os.Lstat(p)
	return err == nil
}

// readDir lists dir under the budget, page by page, with the overlay's names in it. A missing directory or a
// non-directory is no names; any other error refuses the walk.
func (w *walker) readDir(dir string, inc *snapInclude) ([]string, error) {
	path := dir
	if path == "" {
		path = "/"
	}
	var names []string
	for p := range w.in.Overlay {
		if filepath.Dir(p) == path {
			names = append(names, filepath.Base(p))
		}
	}
	w.dirs++
	if w.dirs > budgetDirs {
		return nil, w.tooLarge("directories")
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return names, nil
	}
	if err != nil {
		return nil, &unreadableFileError{File: path, Cause: err}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, &unreadableFileError{File: path, Cause: err}
	}
	if !fi.IsDir() {
		return names, nil
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		inc.Dirs = append(inc.Dirs, snapDir{Path: path, Dev: st.Dev, Ino: st.Ino})
	}
	return w.readPages(f, names)
}

// readPages appends f's entries to names 256 at a time, charging each page to the budget before reading the next.
func (w *walker) readPages(f *os.File, names []string) ([]string, error) {
	for {
		page, err := f.ReadDir(256)
		w.entries += len(page)
		if w.entries > budgetEntries {
			return nil, w.tooLarge("directory entries")
		}
		for _, e := range page {
			if !slices.Contains(names, e.Name()) {
				names = append(names, e.Name())
			}
		}
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return nil, &unreadableFileError{File: f.Name(), Cause: err}
		}
	}
}

func hasGlobMagic(s string) bool { return strings.ContainsAny(s, "*?[") }

// globToGo writes glob(3)'s bracket negation "[!" as filepath.Match's "[^".
func globToGo(p string) string { return strings.ReplaceAll(p, "[!", "[^") }

// checkMatch parses a Match line's words with readconf.c's match_cfg_line grammar and reports the first criterion
// outside the allow-list (all alone; host, originalhost, user, localuser with an argument), or a syntax ssh refuses.
func checkMatch(args []string) (criterion string, bad bool) {
	if len(args) == 0 {
		return "", true
	}
	if len(args) == 1 && strings.EqualFold(args[0], "all") {
		return "", false
	}
	for i := 0; i < len(args); i++ {
		word := strings.TrimPrefix(args[i], "!")
		crit, arg, joined := strings.Cut(word, "=")
		crit = strings.ToLower(crit)
		if !matchCriteria[crit] {
			return crit, true
		}
		if !joined {
			if i+1 == len(args) {
				return crit, true
			}
			i++
			arg = args[i]
		}
		if arg == "" || strings.HasPrefix(arg, "=") {
			return crit, true
		}
	}
	return "", false
}

// matchCriteria are the Match criteria that select only by the host and user names -G is given.
var matchCriteria = map[string]bool{"host": true, "originalhost": true, kwUser: true, "localuser": true}

func (db *nssDB) byUID(uid uint32) (nssUser, bool) {
	i := slices.IndexFunc(db.users, func(u nssUser) bool { return u.uid == int(uid) })
	if i < 0 {
		return nssUser{}, false
	}
	return db.users[i], true
}

func readNSS(ctx context.Context, n nssFiles) (*nssDB, error) {
	pw, err := filesafe.ReadBounded(ctx, n.Passwd, 4<<20)
	if err != nil {
		return nil, err
	}
	gr, err := filesafe.ReadBounded(ctx, n.Group, 4<<20)
	if err != nil {
		return nil, err
	}
	return &nssDB{users: parsePasswd(pw), groups: parseGroup(gr)}, nil
}

func parsePasswd(pw []byte) []nssUser {
	var users []nssUser
	for line := range bytes.SplitSeq(pw, []byte("\n")) {
		f := strings.Split(string(line), ":")
		if len(f) < 4 {
			continue
		}
		uid, uerr := strconv.Atoi(f[2])
		gid, gerr := strconv.ParseUint(f[3], 10, 32)
		if uerr != nil || gerr != nil {
			continue
		}
		users = append(users, nssUser{name: f[0], uid: uid, gid: uint32(gid)})
	}
	return users
}

// parseGroup is each gid's member list; the first row of a gid wins, as getgrgid returns it.
func parseGroup(gr []byte) map[uint32][]string {
	groups := map[uint32][]string{}
	for line := range bytes.SplitSeq(gr, []byte("\n")) {
		f := strings.Split(string(line), ":")
		if len(f) < 4 {
			continue
		}
		gid, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			continue
		}
		var members []string
		if f[3] != "" {
			members = strings.Split(f[3], ",")
		}
		if _, seen := groups[uint32(gid)]; !seen {
			groups[uint32(gid)] = members
		}
	}
	return groups
}
