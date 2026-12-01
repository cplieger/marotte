// Package sshhosts manages the OpenSSH client files in one SSH directory: key pairs, the host aliases of the
// marotte-owned include file config.d/marotte.conf, and host keys appended to known_hosts. It never rewrites
// the user's config beyond prepending one Include line, and no value it returns carries private key bytes.
package sshhosts

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/marotte/internal/httpreply"
)

// Refusals a mutation answers with; HTTP maps each to a status and code.
var (
	ErrAliasTaken   = errors.New("an SSH host already uses this alias")
	ErrHandWritten  = errors.New("this host is managed in ~/.ssh/config")
	ErrUnknownAlias = errors.New("no SSH host has this alias")
	ErrJumpInUse    = errors.New("other hosts jump through this host")
	// ErrConfigUnreadable is a config file marotte must read before writing, which is not a regular file within
	// the size cap.
	ErrConfigUnreadable = errors.New("an ssh config file is not a regular file under 256 KiB")
)

// InvalidError is a request refused field by field. No message echoes the refused value.
type InvalidError struct {
	Fields []httpreply.FieldError
}

func (e *InvalidError) Error() string {
	names := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		names = append(names, f.Field)
	}
	return "invalid " + strings.Join(names, ", ")
}

// InUseError is a removal refused because other hosts or keys depend on the subject; Err is the sentinel.
type InUseError struct {
	Err    error
	UsedBy []string
}

func (e *InUseError) Error() string { return e.Err.Error() + ": " + strings.Join(e.UsedBy, ", ") }

func (e *InUseError) Unwrap() error { return e.Err }

// Config is what New needs.
type Config struct {
	// Logger defaults to slog.Default().
	Logger *slog.Logger
	// OnChange runs after every successful mutation, outside the Service's lock.
	OnChange func(context.Context)
	// Runner defaults to ExecRunner.
	Runner Runner
	// Dir is the absolute SSH directory, the ~/.ssh that ssh itself reads.
	Dir string
}

// Service owns the SSH directory's marotte-managed files. Its methods are safe for concurrent use.
type Service struct {
	logger   *slog.Logger
	onChange func(context.Context)
	runner   Runner
	dir      string
	// mu serializes every write to the directory: keys, config, marotte.conf and known_hosts.
	mu sync.Mutex
}

// New returns a Service for cfg.Dir, which need not exist yet. It refuses a path ssh_config could not hold
// literally.
func New(cfg Config) (*Service, error) {
	if !dirRE.MatchString(cfg.Dir) || filepath.Clean(cfg.Dir) != cfg.Dir {
		return nil, fmt.Errorf("sshhosts: directory %q must be a clean absolute path of letters, digits and ._/+-", cfg.Dir)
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
		runner = ExecRunner{}
	}
	return &Service{dir: cfg.Dir, logger: logger, onChange: onChange, runner: runner}, nil
}

// openRoot opens the SSH directory, creating it at 0700 when create is set. A missing directory without create
// is (nil, nil).
func (s *Service) openRoot(create bool) (*os.Root, error) {
	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return nil, nil
		}
		if mkErr := os.Mkdir(s.dir, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return nil, mkErr
		}
		root, err = os.OpenRoot(s.dir)
	}
	return root, err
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

// unreadable is ErrConfigUnreadable when either config file could not be read, so a check over every host would
// miss some.
func (st *state) unreadable() error {
	switch {
	case st.managedErr != nil:
		return fmt.Errorf("%w: %s: %w", ErrConfigUnreadable, managedName, st.managedErr)
	case st.handErr != nil:
		return fmt.Errorf("%w: %s: %w", ErrConfigUnreadable, configName, st.handErr)
	}
	return nil
}

func (s *Service) view(ctx context.Context, root *os.Root, st *state) (View, error) {
	hosts := make([]Host, 0, len(st.managed)+len(st.hand))
	hosts = append(append(hosts, st.managed...), st.hand...)
	keys, err := s.listKeys(ctx, root, hosts)
	if err != nil {
		return View{}, err
	}
	return View{Keys: keys, Hosts: hosts, Problems: st.problems}, nil
}

// List reads the directory. A missing directory is an empty View.
func (s *Service) List(ctx context.Context) (View, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return View{}, err
	}
	if root != nil {
		defer root.Close()
	}
	st := s.load(ctx, root)
	return s.view(ctx, root, &st)
}

// SaveHost adds in as a managed host, or with in.Replace changes the managed host of that alias, and returns the
// new View. It answers *InvalidError, ErrAliasTaken, ErrHandWritten, ErrUnknownAlias or ErrConfigUnreadable.
func (s *Service) SaveHost(ctx context.Context, in *HostInput) (View, error) {
	s.mu.Lock()
	v, err := s.saveHostLocked(ctx, in)
	s.mu.Unlock()
	if err == nil {
		s.onChange(ctx)
	}
	return v, err
}

func (s *Service) saveHostLocked(ctx context.Context, in *HostInput) (View, error) {
	root, err := s.openRoot(true)
	if err != nil {
		return View{}, err
	}
	defer root.Close()
	st := s.load(ctx, root)
	if st.managedErr != nil {
		return View{}, fmt.Errorf("%w: %s: %w", ErrConfigUnreadable, managedName, st.managedErr)
	}
	h, fields := s.checkHost(ctx, root, in, &st)
	if len(fields) > 0 {
		return View{}, &InvalidError{Fields: fields}
	}
	i, err := placeHost(h.Alias, in.Replace, &st)
	if err != nil {
		return View{}, err
	}
	hosts := slices.Clone(st.managed)
	if i >= 0 {
		hosts[i] = h
	} else {
		hosts = append(hosts, h)
	}
	// The Include goes first: a marotte.conf nothing includes would be a silent no-op.
	if err := ensureInclude(ctx, root, s.dir); err != nil {
		if !errors.Is(err, ErrConfigUnreadable) {
			s.logger.Error("ssh: config write failed", "path", configName, "error", err)
		}
		return View{}, err
	}
	if err := s.writeManaged(ctx, root, hosts); err != nil {
		return View{}, err
	}
	st = s.load(ctx, root)
	return s.view(ctx, root, &st)
}

// placeHost returns the index in st.managed a save of alias replaces, or -1 to append it.
func placeHost(alias string, replace bool, st *state) (int, error) {
	i, managed := findAlias(st.managed, alias)
	_, hand := findAlias(st.hand, alias)
	switch {
	case !replace && (managed || hand):
		return 0, ErrAliasTaken
	case replace && !managed && hand:
		return 0, ErrHandWritten
	case replace && !managed:
		return 0, ErrUnknownAlias
	}
	return i, nil
}

// checkHost validates every field of in, collecting one error per refused field.
func (s *Service) checkHost(ctx context.Context, root *os.Root, in *HostInput, st *state) (Host, []httpreply.FieldError) {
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
	add("key", checkKeyListed(ctx, root, in.Key))
	add("proxy_jump", checkJump(in.Alias, in.ProxyJump, st))
	add("note", validNote(in.Note))
	return Host{
		Alias: in.Alias, HostName: hostname, User: in.User, Port: in.Port, Key: in.Key,
		IdentityFile: s.dir + "/" + in.Key, ProxyJump: in.ProxyJump, Note: in.Note,
	}, fields
}

func checkKeyListed(ctx context.Context, root *os.Root, name string) error {
	if err := validKeyName(name); err != nil {
		return err
	}
	if _, ok := readKey(ctx, root, name); !ok {
		return errors.New("no such key")
	}
	return nil
}

// checkJump refuses a ProxyJump that names no listed alias or whose managed chain leads back to alias.
func checkJump(alias, jump string, st *state) error {
	if jump == "" {
		return nil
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

func (s *Service) writeManaged(ctx context.Context, root *os.Root, hosts []Host) error {
	_, err := filesafe.WriteFileInRoot(ctx, root, managedName, renderManaged(hosts),
		filesafe.WithMode(0o600), filesafe.WithMkdirMode(0o700))
	if err != nil {
		s.logger.Error("ssh: managed hosts write failed", "path", managedName, "error", err)
		return fmt.Errorf("write %s: %w", managedName, err)
	}
	return nil
}

// RemoveHost drops a managed host. It answers ErrHandWritten, ErrUnknownAlias, an *InUseError wrapping
// ErrJumpInUse, or ErrConfigUnreadable.
func (s *Service) RemoveHost(ctx context.Context, alias string) error {
	s.mu.Lock()
	err := s.removeHostLocked(ctx, alias)
	s.mu.Unlock()
	if err == nil {
		s.onChange(ctx)
	}
	return err
}

func (s *Service) removeHostLocked(ctx context.Context, alias string) error {
	root, err := s.openRoot(false)
	if err != nil {
		return err
	}
	if root == nil {
		return ErrUnknownAlias
	}
	defer root.Close()
	st := s.load(ctx, root)
	if st.managedErr != nil {
		return fmt.Errorf("%w: %s: %w", ErrConfigUnreadable, managedName, st.managedErr)
	}
	i, ok := findAlias(st.managed, alias)
	if !ok {
		if _, hand := findAlias(st.hand, alias); hand {
			return ErrHandWritten
		}
		return ErrUnknownAlias
	}
	var usedBy []string
	for j := range st.managed {
		if st.managed[j].ProxyJump == alias {
			usedBy = append(usedBy, st.managed[j].Alias)
		}
	}
	if len(usedBy) > 0 {
		return &InUseError{Err: ErrJumpInUse, UsedBy: usedBy}
	}
	return s.writeManaged(ctx, root, slices.Delete(slices.Clone(st.managed), i, i+1))
}

// Hosts lists every alias ssh resolves, managed ones first, reading files only. A missing directory is none.
func (s *Service) Hosts(ctx context.Context) ([]Host, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return nil, err
	}
	if root != nil {
		defer root.Close()
	}
	st := s.load(ctx, root)
	return append(append(make([]Host, 0, len(st.managed)+len(st.hand)), st.managed...), st.hand...), nil
}
