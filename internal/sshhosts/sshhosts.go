// Package sshhosts manages the OpenSSH client files in one SSH directory: key pairs, the host aliases of the
// marotte-owned include file config.d/marotte.conf, and host keys appended to known_hosts. It never rewrites
// the user's config beyond prepending one Include line, and no value it returns carries private key bytes.
package sshhosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cplieger/marotte/internal/httpreply"
	"golang.org/x/sys/unix"
)

// Refusals a mutation answers with; HTTP maps each to a status and code.
var (
	errAliasTaken   = errors.New("an SSH host already uses this alias")
	errHandWritten  = errors.New("this host is managed in ~/.ssh/config")
	errUnknownAlias = errors.New("no SSH host has this alias")
	errJumpInUse    = errors.New("other hosts jump through this host")
	errHostMoved    = errors.New("this host changed since it was loaded; reload Settings")
	// errRemoveUnverified is a removal that was published, after which marotte.conf no longer held what marotte
	// wrote.
	errRemoveUnverified = errors.New("marotte removed the host but marotte.conf changed right after; reload Settings")
	// errConfigUnreadable is a config file marotte must read before writing, which is not a regular file within
	// the size cap.
	errConfigUnreadable = errors.New("an ssh config file is not a regular file under 256 KiB")
	errConfigTooLarge   = errors.New("the ssh config file would be over 256 KiB")
)

// invalidError is a request refused field by field. No message echoes the refused value.
type invalidError struct {
	Fields []httpreply.FieldError
}

func (e *invalidError) Error() string {
	names := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		names = append(names, f.Field)
	}
	return "invalid " + strings.Join(names, ", ")
}

// inUseError is a host removal refused because other hosts jump through it; Err is the sentinel.
type inUseError struct {
	Err    error
	UsedBy []string
}

func (e *inUseError) Error() string { return e.Err.Error() + ": " + strings.Join(e.UsedBy, ", ") }

func (e *inUseError) Unwrap() error { return e.Err }

// hostMovedError is a replace or remove naming a revision other than the stored block's; Revision is the stored
// one. Nothing was written.
type hostMovedError struct {
	Revision string
}

func (e *hostMovedError) Error() string { return errHostMoved.Error() + ": now " + e.Revision }

func (e *hostMovedError) Unwrap() error { return errHostMoved }

// removeUnverifiedError is a published removal whose postcondition failed on the re-read File.
type removeUnverifiedError struct {
	File string
}

func (e *removeUnverifiedError) Error() string { return errRemoveUnverified.Error() + ": " + e.File }

func (e *removeUnverifiedError) Unwrap() error { return errRemoveUnverified }

// validRevision refuses anything but a block revision's 16 lowercase hex digits.
func validRevision(r string) error {
	if len(r) != revisionLen || strings.Trim(r, "0123456789abcdef") != "" {
		return errors.New("must be the host's 16-digit revision")
	}
	return nil
}

// Config is what New needs.
type Config struct {
	// Logger defaults to slog.Default().
	Logger *slog.Logger
	// OnChange runs after every successful mutation, outside the Service's lock.
	OnChange func(context.Context)
	// Runner defaults to execRunner.
	Runner Runner
	// Dir is the SSH directory object OpenDir opened and locked; the Service does not close it.
	Dir *Dir
	// PrivSeams replaces kernel calls of the private directory in tests.
	PrivSeams PrivSeams
	// fs defaults to osFS.
	fs fsx
	// system is the system ssh_config the walk reads, systemConfig by default; tests name a fixture.
	system string
	// afterPublish runs between a Save's publication and its verification, in tests.
	afterPublish func()
	// beforeRecheck runs just before each re-check, in tests.
	beforeRecheck func()
	// beforeVerify runs at the start of each displaced copy's verification job with its slot name, in tests.
	beforeVerify func(string)
	// nss defaults to processNSS().
	nss nssFiles
}

// Service owns the SSH directory's marotte-managed files. Its methods are safe for concurrent use.
type Service struct {
	runner   Runner
	fs       fsx
	logger   *slog.Logger
	onChange func(context.Context)
	// afterPublish and beforeRecheck are Config's, no-ops by default.
	afterPublish, beforeRecheck func()
	d                           *Dir
	priv                        *privDir
	// keyCache is each pair's derived status, keyed by both halves' identity.
	keyCache map[statusCacheKey]KeyStatus
	// displacedFull is the slot usage the last Include write refused at the Bound, until one is admitted.
	displacedFull *slotUsage
	dir           string
	system        string
	nss           nssFiles
	// recovered is what start-up recovery left for the person under .marotte.
	recovered []recoveryIssue
	checks    backupChecks
	// mu serializes every write to the directory: keys, config, marotte.conf and known_hosts.
	mu         sync.Mutex
	keyCacheMu sync.Mutex
	uid        int
	// keysUnsupported is set when the storage cannot publish a key in one rename; Generate and Import then refuse.
	keysUnsupported bool
}

// New returns a Service on cfg.Dir: it establishes ~/.ssh/.marotte, runs start-up recovery and probes whether a
// key can be published. It refuses a path ssh_config could not hold literally.
func New(cfg *Config) (*Service, error) {
	if cfg.Dir == nil {
		return nil, errors.New("sshhosts: no SSH directory")
	}
	if !dirRE.MatchString(cfg.Dir.Path) || filepath.Clean(cfg.Dir.Path) != cfg.Dir.Path {
		return nil, fmt.Errorf("sshhosts: directory %q must be a clean absolute path of letters, digits and ._/+-", cfg.Dir.Path)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	onChange := cfg.OnChange
	if onChange == nil {
		onChange = func(context.Context) {}
	}
	runner := cfg.Runner
	if runner == nil {
		runner = execRunner{}
	}
	fsys := cfg.fs
	if fsys == nil {
		fsys = osFS{}
	}
	priv, err := openPrivate(cfg.Dir, os.Getuid(), cfg.PrivSeams)
	if err != nil {
		return nil, err
	}
	s := &Service{
		d: cfg.Dir, priv: priv, fs: fsys, dir: cfg.Dir.Path, logger: logger, onChange: onChange, runner: runner,
		keyCache: map[statusCacheKey]KeyStatus{}, system: cfg.system, nss: cfg.nss, uid: os.Getuid(),
		afterPublish: cfg.afterPublish, beforeRecheck: cfg.beforeRecheck,
		checks: newBackupChecks(cfg.beforeVerify),
	}
	s.defaults()
	s.recovered = priv.recoverPrivate(cfg.Dir, fsys)
	for _, issue := range s.recovered {
		logger.Warn("ssh: recovery left data under .marotte", "subject", issue.subject, "detail", issue.detail)
	}
	if perr := priv.probePublish(cfg.Dir, fsys); perr != nil {
		s.keysUnsupported = true
		logger.Warn("ssh: key generation and import disabled", "reason", ReasonKeyStorageUnsupported, "error", perr)
	}
	return s, nil
}

// defaults fills the seams Config left zero.
func (s *Service) defaults() {
	if s.afterPublish == nil {
		s.afterPublish = func() {}
	}
	if s.beforeRecheck == nil {
		s.beforeRecheck = func() {}
	}
	if s.system == "" {
		s.system = systemConfig
	}
	if s.nss == (nssFiles{}) {
		s.nss = processNSS()
	}
}

// Close waits for the running verification jobs and releases the private directory's descriptors. The SSH
// directory object stays its opener's.
func (s *Service) Close() error {
	s.checks.jobs.Wait()
	return s.priv.Close()
}

// openRoot is an os.Root on the locked directory object, reached through its descriptor so a renamed ~/.ssh is
// never followed by name.
func (s *Service) openRoot() (*os.Root, error) {
	return os.OpenRoot("/proc/self/fd/" + strconv.Itoa(int(s.d.f.Fd())))
}

// state is the directory's host lists as parsed.
type state struct {
	// managedErr is why marotte.conf could not be read; a write refuses rather than replace a file it never read.
	managedErr error
	// handErr is why config could not be read, which leaves its hosts unknown.
	handErr  error
	managed  []Host
	hand     []Host
	problems []Problem
}

func (s *Service) load(ctx context.Context, root *os.Root) state {
	st := state{problems: []Problem{}}
	if root == nil {
		return st
	}
	if data, _, err := readConfigFile(ctx, root, managedName); err != nil {
		st.managedErr = err
		st.problems = append(st.problems, Problem{Code: ProblemConfigUnreadable, Subject: managedName})
	} else {
		var skipped []string
		st.managed, skipped = parseManaged(data, s.dir)
		for _, alias := range skipped {
			s.logger.Warn("ssh: managed host block skipped", "alias", alias)
			st.problems = append(st.problems, Problem{Code: ProblemManagedBlockSkipped, Subject: alias})
		}
	}
	data, _, err := readConfigFile(ctx, root, configName)
	if err != nil {
		st.handErr = err
		st.problems = append(st.problems, Problem{Code: ProblemConfigUnreadable, Subject: configName})
		return st
	}
	// The Include sits at the top of config, so ssh resolves a managed alias before a hand-written duplicate.
	hand := parseHandWritten(data)
	for i := range hand {
		if _, dup := findAlias(st.managed, hand[i].Alias); !dup {
			st.hand = append(st.hand, hand[i])
		}
	}
	return st
}

func findAlias(hosts []Host, alias string) (int, bool) {
	i := slices.IndexFunc(hosts, func(h Host) bool { return h.Alias == alias })
	return i, i >= 0
}

// unreadable is errConfigUnreadable when either config file could not be read, so a check over every host would
// miss some.
func (st *state) unreadable() error {
	switch {
	case st.managedErr != nil:
		return fmt.Errorf("%w: %s: %w", errConfigUnreadable, managedName, st.managedErr)
	case st.handErr != nil:
		return fmt.Errorf("%w: %s: %w", errConfigUnreadable, configName, st.handErr)
	}
	return nil
}

// view answers st with backups and backupProblems, the inventory taken under s.mu.
func (s *Service) view(ctx context.Context, st *state, backups []Backup, backupProblems []Problem) (View, error) {
	hosts := make([]Host, 0, len(st.managed)+len(st.hand))
	hosts = append(append(hosts, st.managed...), st.hand...)
	for i := range hosts {
		if hosts[i].Key != "" {
			hosts[i].KeyStatus, _ = s.keyStatus(ctx, hosts[i].Key)
		}
	}
	s.setMappings(ctx, hosts)
	keys, err := s.listKeys(ctx, hosts)
	if err != nil {
		return View{}, err
	}
	problems := append(slices.Clone(st.problems), backupProblems...)
	for _, issue := range s.recovered {
		// Reported until the person moves the kept data away.
		var fst unix.Stat_t
		dup := slices.ContainsFunc(problems, func(p Problem) bool {
			return p.Code == ProblemRecoveryNeeded && p.Subject == issue.subject
		})
		if !dup && unix.Fstatat(int(s.d.f.Fd()), issue.subject, &fst, unix.AT_SYMLINK_NOFOLLOW) == nil {
			problems = append(problems, Problem{Code: ProblemRecoveryNeeded, Subject: issue.subject, Detail: issue.detail})
		}
	}
	if s.keysUnsupported {
		problems = append(problems, Problem{Code: ProblemKeyStorageUnsupported, Subject: keysDirName})
	}
	if u := s.displacedFull; u != nil {
		problems = append(problems, Problem{
			Code: ProblemDisplacedFull, Subject: privDirName + "/" + privDisplaced, Count: u.Count, Bytes: u.Bytes,
		})
	}
	return View{Keys: keys, Hosts: hosts, Problems: problems, Backups: backups}, nil
}

// list reads the directory. A missing directory is an empty View.
func (s *Service) list(ctx context.Context) (View, error) {
	root, err := s.openRoot()
	if err != nil {
		return View{}, err
	}
	if root != nil {
		defer root.Close()
	}
	st := s.load(ctx, root)
	s.mu.Lock()
	backups, problems := s.inventoryLocked()
	s.mu.Unlock()
	return s.view(ctx, &st, backups, problems)
}

// SaveHost adds in as a managed host, or with in.Replace changes the managed host of that alias whose stored block
// has in.Revision, and returns the new View with the published tree's verification. It answers *invalidError,
// errAliasTaken, errHandWritten, errUnknownAlias, a *hostMovedError or errConfigUnreadable.
func (s *Service) SaveHost(ctx context.Context, in *HostInput) (Save, error) {
	s.mu.Lock()
	v, err := s.saveHostLocked(ctx, in)
	s.mu.Unlock()
	if err == nil {
		s.onChange(ctx)
	}
	return v, err
}

func (s *Service) saveHostLocked(ctx context.Context, in *HostInput) (Save, error) {
	root, err := s.openRoot()
	if err != nil {
		return Save{}, err
	}
	defer root.Close()
	st := s.load(ctx, root)
	if st.managedErr != nil {
		return Save{}, fmt.Errorf("%w: %s: %w", errConfigUnreadable, managedName, st.managedErr)
	}
	h, fields := s.checkHost(ctx, in, &st)
	if len(fields) > 0 {
		return Save{}, &invalidError{Fields: fields}
	}
	i, err := placeHost(h.Alias, in.Replace, &st)
	if err != nil {
		return Save{}, err
	}
	if i >= 0 && st.managed[i].Revision != in.Revision {
		return Save{}, &hostMovedError{Revision: st.managed[i].Revision}
	}
	if kerr := s.keyUsable(ctx, h.Key); kerr != nil {
		return Save{}, kerr
	}
	data, err := renderManaged(withHost(st.managed, i, &h))
	if err != nil {
		return Save{}, err
	}
	b0, fi, err := readConfigFile(ctx, root, configName)
	if err != nil {
		return Save{}, fmt.Errorf("%w: %s: %w", errConfigUnreadable, configName, err)
	}
	t, err := s.proposedConfig(b0)
	if err != nil {
		return Save{}, err
	}
	overlay := s.proposedOverlay(data, t)
	snap, cerr := s.checkProposed(ctx, &h, overlay)
	if cerr != nil {
		return Save{}, cerr
	}
	if perr := s.publishSave(ctx, root, snap, overlay); perr != nil {
		return Save{}, perr
	}
	if t != nil {
		if ierr := s.writeInclude(b0, fi != nil, configMode(fi)); ierr != nil {
			s.raceMapping(ctx, &h, ierr)
			return Save{}, ierr
		}
	}
	s.afterPublish()
	verification := s.verifySaved(ctx, &h)
	st = s.load(ctx, root)
	backups, problems := s.inventoryLocked()
	v, err := s.view(ctx, &st, backups, problems)
	return Save{View: v, Verification: verification}, err
}

// publishSave re-checks the tree and publishes marotte.conf; when overlay also holds config, it re-checks again
// before the caller's Include write, which must come after: an Include written first could activate an older
// marotte.conf.
func (s *Service) publishSave(ctx context.Context, root *os.Root, snap *snapshot, overlay map[string][]byte) error {
	if err := s.recheck(ctx, snap, overlay); err != nil {
		return err
	}
	if err := s.publishManaged(overlay[s.dir+"/"+managedName]); err != nil {
		return err
	}
	if len(overlay) == 1 {
		return nil
	}
	return s.recheckPublished(ctx, root, snap, overlay)
}

// proposedConfig is the config bytes T a Save publishes when b0 lacks the top Include line, or nil when it has it.
func (s *Service) proposedConfig(b0 []byte) ([]byte, error) {
	if hasTopInclude(b0, s.dir) {
		return nil, nil
	}
	t := includeBlock(b0)
	if len(t) > maxConfigBytes {
		return nil, &configTooLargeError{File: configName}
	}
	return t, nil
}

// withHost is a copy of hosts with h at index i, or appended when i is negative.
func withHost(hosts []Host, i int, h *Host) []Host {
	out := slices.Clone(hosts)
	if i >= 0 {
		out[i] = *h
		return out
	}
	return append(out, *h)
}

// configMode is config's permission bits, or 0600 for the file marotte creates.
func configMode(fi os.FileInfo) uint32 {
	if fi == nil {
		return 0o600
	}
	return uint32(fi.Mode().Perm())
}

// placeHost returns the index in st.managed a save of alias replaces, or -1 to append it.
func placeHost(alias string, replace bool, st *state) (int, error) {
	i, managed := findAlias(st.managed, alias)
	_, hand := findAlias(st.hand, alias)
	switch {
	case !replace && (managed || hand):
		return 0, errAliasTaken
	case replace && !managed && hand:
		return 0, errHandWritten
	case replace && !managed:
		return 0, errUnknownAlias
	}
	return i, nil
}

// checkHost validates every field of in, collecting one error per refused field.
func (s *Service) checkHost(ctx context.Context, in *HostInput, st *state) (Host, []httpreply.FieldError) {
	var fields []httpreply.FieldError
	add := func(field string, err error) {
		if err != nil {
			fields = append(fields, httpreply.FieldError{Field: field, Error: err.Error()})
		}
	}
	add("alias", validAlias(in.Alias))
	hostname, err := parseHostName(in.HostName)
	add("hostname", err)
	add("user", validUser(in.User))
	add("port", validPort(in.Port))
	add("key", s.checkKeyListed(ctx, in, st))
	add("proxy_jump", checkJump(in.Alias, in.ProxyJump, st))
	add("note", validNote(in.Note))
	if in.Replace {
		add("revision", validRevision(in.Revision))
	}
	return Host{
		Alias: in.Alias, HostName: hostname, User: in.User, Port: in.Port, Key: in.Key,
		IdentityFile: s.dir + "/" + in.Key, ProxyJump: in.ProxyJump, Note: in.Note,
	}, fields
}

// checkKeyListed refuses a ref naming no listed key, unless it is the ref the replaced host already stores, whose
// missing files keyUsable refuses instead.
func (s *Service) checkKeyListed(ctx context.Context, in *HostInput, st *state) error {
	if err := validKeyRef(in.Key); err != nil {
		return err
	}
	if _, listed := s.keyStatus(ctx, in.Key); listed {
		return nil
	}
	if i, ok := findAlias(st.managed, in.Alias); ok && in.Replace && st.managed[i].Key == in.Key {
		return nil
	}
	return errors.New("no such key")
}

// keyUsable answers a *keyUnusableError unless ref's pair is usable.
func (s *Service) keyUsable(ctx context.Context, ref string) error {
	if st, _ := s.keyStatus(ctx, ref); st != KeyUsable {
		return &keyUnusableError{Ref: ref, Status: st}
	}
	return nil
}

// checkJump refuses a ProxyJump that names no listed alias or whose managed chain leads back to alias.
func checkJump(alias, jump string, st *state) error {
	if jump == "" {
		return nil
	}
	if strings.EqualFold(jump, reservedJump) {
		return errNoneReserved
	}
	_, managed := findAlias(st.managed, jump)
	_, hand := findAlias(st.hand, jump)
	if (!managed && !hand && jump != alias) || !plainTokenRE.MatchString(jump) {
		return errors.New("unknown alias")
	}
	seen := map[string]bool{}
	for cur := jump; cur != "" && !seen[cur]; {
		if cur == alias {
			return fmt.Errorf("jumps back to %s", alias)
		}
		seen[cur] = true
		i, ok := findAlias(st.managed, cur)
		if !ok {
			break
		}
		cur = st.managed[i].ProxyJump
	}
	return nil
}

// publishManaged runs Save step 3: data is staged as tx/<id>/marotte.conf.new and synced, renamed over
// config.d/marotte.conf in one step, then config.d is synced. The staging is removed whatever happens.
func (s *Service) publishManaged(data []byte) error {
	err := s.publishManagedTx(data)
	if err != nil {
		s.logger.Error("ssh: managed hosts write failed", "path", managedName, "error", err)
		return fmt.Errorf("write %s: %w", managedName, err)
	}
	return nil
}

func (s *Service) publishManagedTx(data []byte) error {
	id, err := newTxID()
	if err != nil {
		return err
	}
	txfd := int(s.priv.tx.Fd())
	if err = s.fs.Mkdirat(txfd, id, 0o700); err != nil {
		return fmt.Errorf("mkdir tx/%s: %w", id, err)
	}
	defer func() {
		_ = s.fs.Unlinkat(txfd, id, unix.AT_REMOVEDIR)
		_ = s.fs.Fsync(txfd)
	}()
	tx, err := openDirAt(s.fs, s.priv.tx, id)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Close() }()
	if err = s.fs.Fsync(txfd); err != nil {
		return fmt.Errorf("sync tx: %w", err)
	}
	if err = writeSynced(s.fs, tx, txManagedNew, data, 0o600); err != nil {
		_ = s.fs.Unlinkat(int(tx.Fd()), txManagedNew, 0)
		return err
	}
	confd, err := ensurePublicDir(s.fs, s.d, confDirName)
	if err != nil {
		_ = s.fs.Unlinkat(int(tx.Fd()), txManagedNew, 0)
		return err
	}
	defer func() { _ = confd.Close() }()
	if err := s.fs.Renameat2(int(tx.Fd()), txManagedNew, int(confd.Fd()), path.Base(managedName), 0); err != nil {
		_ = s.fs.Unlinkat(int(tx.Fd()), txManagedNew, 0)
		return fmt.Errorf("publish %s: %w", managedName, err)
	}
	if err := s.fs.Fsync(int(confd.Fd())); err != nil {
		return fmt.Errorf("sync %s: %w", confDirName, err)
	}
	return nil
}

// writeSynced creates name in dir O_EXCL with mode perm (fchmod, so the umask cannot narrow it), writes data and
// fsyncs it.
func writeSynced(fs fsx, dir *os.File, name string, data []byte, perm uint32) error {
	fd, err := fs.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	if err = fs.Fchmod(fd, perm); err == nil {
		_, err = fs.Write(fd, data)
	}
	if err == nil {
		err = fs.Fsync(fd)
	}
	if cerr := fs.Close(fd); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

// removeHost drops the managed host alias whose stored block has revision. It answers errHandWritten,
// errUnknownAlias, a *hostMovedError, an *inUseError wrapping errJumpInUse, errConfigUnreadable, a
// *configTooLargeError, or after publication a *removeUnverifiedError.
func (s *Service) removeHost(ctx context.Context, alias, revision string) error {
	s.mu.Lock()
	err := s.removeHostLocked(ctx, alias, revision)
	s.mu.Unlock()
	if errors.Is(err, errRemoveUnverified) {
		s.logger.Warn("ssh: marotte.conf changed right after a host removal", "alias", alias)
	}
	// A removeUnverifiedError comes after the publication, so the change happened.
	if err == nil || errors.Is(err, errRemoveUnverified) {
		s.onChange(ctx)
	}
	return err
}

func (s *Service) removeHostLocked(ctx context.Context, alias, revision string) error {
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	if root == nil {
		return errUnknownAlias
	}
	defer root.Close()
	st := s.load(ctx, root)
	if st.managedErr != nil {
		return fmt.Errorf("%w: %s: %w", errConfigUnreadable, managedName, st.managedErr)
	}
	i, ok := findAlias(st.managed, alias)
	if !ok {
		if _, hand := findAlias(st.hand, alias); hand {
			return errHandWritten
		}
		return errUnknownAlias
	}
	if st.managed[i].Revision != revision {
		return &hostMovedError{Revision: st.managed[i].Revision}
	}
	var usedBy []string
	for j := range st.managed {
		if st.managed[j].ProxyJump == alias {
			usedBy = append(usedBy, st.managed[j].Alias)
		}
	}
	if len(usedBy) > 0 {
		return &inUseError{Err: errJumpInUse, UsedBy: usedBy}
	}
	data, err := renderManaged(slices.Delete(slices.Clone(st.managed), i, i+1))
	if err != nil {
		return err
	}
	overlay := s.proposedOverlay(data, nil)
	snap, err := s.walkProposed(ctx, overlay)
	if err != nil {
		return err
	}
	if err := s.recheck(ctx, snap, overlay); err != nil {
		return err
	}
	if err := s.publishManaged(data); err != nil {
		return err
	}
	return removedPostcondition(ctx, root, data)
}

// removedPostcondition is Remove step 5: the re-read marotte.conf must hold exactly the blocks of want, the bytes
// published, each byte for byte. What ssh -G prints for the removed alias is not checked: a wildcard block of the
// person's config can still resolve it.
func removedPostcondition(ctx context.Context, root *os.Root, want []byte) error {
	got, _, err := readConfigFile(ctx, root, managedName)
	if err != nil {
		return &removeUnverifiedError{File: managedName}
	}
	gb, wb := scanManagedBlocks(got), scanManagedBlocks(want)
	if !slices.EqualFunc(gb, wb, func(a, b *managedBlock) bool { return bytes.Equal(a.raw, b.raw) }) {
		return &removeUnverifiedError{File: managedName}
	}
	return nil
}

// Hosts lists every alias ssh resolves, managed ones first, reading files only. A missing directory is none.
func (s *Service) Hosts(ctx context.Context) ([]Host, error) {
	root, err := s.openRoot()
	if err != nil {
		return nil, err
	}
	if root != nil {
		defer root.Close()
	}
	st := s.load(ctx, root)
	return append(append(make([]Host, 0, len(st.managed)+len(st.hand)), st.managed...), st.hand...), nil
}
