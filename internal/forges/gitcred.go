package forges

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/go/core/systembin"
	"github.com/cplieger/go/ownersock"
)

// HelperCommand is the first argument that runs the binary as git's
// credential helper instead of the server.
const HelperCommand = "git-credential"

const (
	// helperBudget is how long git waits: a token that is due is renewed first, for which the library takes three seconds.
	helperBudget    = 10 * time.Second
	gitConfigBudget = 10 * time.Second
	// helperBytes bounds what git says and what it hears.
	helperBytes = 64 << 10
	helperRoute = "POST /git-credential/{action}"
)

// helperAnswer is what the running marotte says to one question of git.
type helperAnswer struct {
	Out  []byte `json:"out"`
	Diag []byte `json:"diag"`
}

// RunCredentialHelper answers one git credential-helper invocation, args being
// everything after [HelperCommand]: --config-dir <dir>, --socket <path> and
// git's action. It passes git's question to the marotte that listens at the
// socket, which alone may renew a token. When none answers it writes one line to
// diag and exits 0, so git's later helpers and prompting still run. dir only says
// whose registration it is (ownsHelperValue). It returns the process exit code.
func RunCredentialHelper(ctx context.Context, args []string, in io.Reader, out, diag io.Writer) int {
	flags := flag.NewFlagSet(HelperCommand, flag.ContinueOnError)
	// The flag package's own refusal quotes the unknown flag or the refused value.
	flags.SetOutput(io.Discard)
	flags.String("config-dir", "", "the config directory of the marotte that runs")
	socket := flags.String("socket", "", "where that marotte listens for its own user")
	if err := flags.Parse(args); err != nil || *socket == "" || flags.NArg() != 1 {
		_, _ = fmt.Fprintf(diag, "usage: marotte %s --config-dir <dir> --socket <path> <get|store|erase>\n", HelperCommand)
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, helperBudget)
	defer cancel()
	answer, err := askMarotte(ctx, *socket, flags.Arg(0), in)
	if err != nil {
		_, _ = fmt.Fprintf(diag, "marotte git credential helper: marotte did not answer (%s), so it handed git no credential\n", unanswered(err))
		return 0
	}
	_, _ = diag.Write(answer.Diag)
	if _, err := out.Write(answer.Out); err != nil {
		return 1
	}
	return 0
}

func askMarotte(ctx context.Context, socket, action string, in io.Reader) (answer helperAnswer, err error) {
	question, err := io.ReadAll(io.LimitReader(in, helperBytes+1))
	if err != nil {
		return answer, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://marotte/git-credential/"+url.PathEscape(action), bytes.NewReader(question))
	if err != nil {
		return answer, err
	}
	res, err := ownersock.Client(socket).Do(req)
	if err != nil {
		return answer, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return answer, fmt.Errorf("it answered %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 4*helperBytes))
	if err != nil {
		return answer, err
	}
	err = json.Unmarshal(body, &answer)
	return answer, err
}

// unanswered words why the helper got no answer, without the address the client's error names.
func unanswered(err error) string {
	if e, ok := errors.AsType[*ownersock.Error](err); ok {
		if e.Code == ownersock.CodeUnavailable {
			return "it is not running, or its socket is missing"
		}
		return strings.TrimSuffix(e.Hint, ".")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "it took too long"
	}
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err
	}
	return oneLine(err.Error())
}

func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

// RegisterGit serves git's questions on mux, which only the owner's socket may serve.
func (m *Manager) RegisterGit(mux *http.ServeMux) {
	h := gitcred.New(m.gitSources, forgeapi.WithLogger(slog.Default().With("component", "forges")))
	h.PassOn = true
	mux.HandleFunc(helperRoute, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := ownersock.Peer(r.Context()); !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), helperBudget)
		defer cancel()
		var out, diag bytes.Buffer
		if err := h.Serve(ctx, r.PathValue("action"), r.Body, &out, &diag); err != nil {
			slog.Warn("forges: a question of git was not answered", "error", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(helperAnswer{Out: out.Bytes(), Diag: diag.Bytes()})
	})
}

// gitSources answers the source of every connection, one that cannot be used as a source that has no token: without it a
// wider connection's token could go to its address.
func (m *Manager) gitSources(context.Context) ([]*creds.StoredSource, error) {
	m.mu.RLock()
	problem := m.problem()
	conns := make([]*connection, 0, len(m.conns))
	for _, c := range m.conns {
		conns = append(conns, c)
	}
	m.mu.RUnlock()
	if problem != "" {
		return nil, errConnectionUnusable
	}
	sources := make([]*creds.StoredSource, 0, len(conns))
	for _, c := range conns {
		src, err := m.gitSource(c)
		if err != nil {
			return nil, err
		}
		sources = append(sources, src)
	}
	return sources, nil
}

func (m *Manager) gitSource(c *connection) (*creds.StoredSource, error) {
	usable := c.status.kind.usable()
	if c.src != nil && usable {
		return c.src, nil
	}
	// Under binding 0 it asks for a sign-in, also for a token that only the check knows the site to refuse.
	binding := int64(0)
	if usable {
		binding = c.binding // no check has connected it yet
	}
	opts := slices.Concat(m.shared, c.options())
	src, err := m.custody.Source(c.connection(), c.ID, binding, opts...)
	if err != nil {
		// The library refuses its settings. It has no token then, and its address is no other's all the same.
		conn := forgeapi.Connection{WebBaseURL: c.webBase(), Family: c.Kind.family()}
		return m.custody.Source(conn, c.ID, 0, opts...)
	}
	return src, nil
}

// resolvedExecutable is the running binary's path with symlinks resolved, the
// path git is told to run.
func resolvedExecutable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// helperValue is the credential.<url>.helper value that runs bin as the helper of the marotte over configDir. Git
// runs a value through the shell only when it passes is_absolute_path, so the leading slash stays
// outside the quotes: a value starting with a quote is taken as a helper name and run as git
// credential-'<path>', which never reaches bin.
func helperValue(bin, configDir, socket string) (string, error) {
	if !filepath.IsAbs(bin) {
		return "", fmt.Errorf("forges: helper binary path %q is not absolute", bin)
	}
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return "", err
	}
	return "/" + shellQuote(bin[1:]) + helperArgs(dir) + " --socket " + shellQuote(socket), nil
}

func helperArgs(absConfigDir string) string {
	return " " + HelperCommand + " --config-dir " + shellQuote(absConfigDir)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ownsHelperValue reports whether value is a helper this config directory's
// Marotte registered, from any binary location.
func ownsHelperValue(value, configDir string) bool {
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return false
	}
	_, rest, ours := strings.Cut(value, helperArgs(dir))
	return strings.HasPrefix(value, "/") && ours && (rest == "" || rest[0] == ' ')
}

// reconcileGit makes git's credential helper registrations follow the usable
// connections: for each one's origin "" then this binary's helper after any
// foreign entries, and for every other origin no value this config directory
// owns. It does nothing while no row can be used, when no row's usability
// is known and a reconcile would strip every helper. A git config failure is
// logged and retried by the next keeper pass, and is silent once ctx has
// ended, when the caller left rather than git failing.
func (m *Manager) reconcileGit(ctx context.Context) {
	// The origins are read under gitMu: a reconcile that waited holding an
	// older read would undo the reconcile of the change that superseded it.
	m.gitMu.Lock()
	defer m.gitMu.Unlock()
	wanted, healthy := m.helperOrigins()
	if !healthy {
		return
	}
	have, err := registeredHelpers(ctx)
	if err != nil {
		warnGit(ctx, "forges: git credential helpers not read", "error", err)
		return
	}
	want, err := m.currentHelperValue()
	if err != nil {
		slog.Warn("forges: cannot build the git credential helper value", "error", err)
		return
	}
	owned := func(v string) bool { return ownsHelperValue(v, m.configDir) }
	for origin := range wanted {
		if err := reconcileHelper(ctx, origin, have[origin], want, owned); err != nil {
			warnGit(ctx, "forges: git credential helper not registered", "origin", origin, "error", err)
		}
	}
	for origin, values := range have {
		if wanted[origin] || !slices.ContainsFunc(values, owned) {
			continue
		}
		if err := reconcileHelper(ctx, origin, values, "", owned); err != nil {
			warnGit(ctx, "forges: git credential helper not removed", "origin", origin, "error", err)
		}
	}
}

// warnGit logs a git config failure unless ctx has ended: exec refuses or
// kills a command whose ctx ended, so that failure names no fault in git.
func warnGit(ctx context.Context, msg string, args ...any) {
	if ctx.Err() == nil {
		slog.Warn(msg, args...)
	}
}

// helperOrigins is the web origin of every usable connection, and whether the rows can be used, read under one hold of mu.
func (m *Manager) helperOrigins() (wanted map[string]bool, healthy bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wanted = map[string]bool{}
	for _, c := range m.conns {
		if c.status.kind.usable() {
			wanted[c.webBase()] = true
		}
	}
	return wanted, m.problem() == ""
}

func (m *Manager) currentHelperValue() (string, error) {
	bin, err := m.executable()
	if err != nil {
		return "", err
	}
	return helperValue(bin, m.configDir, m.socket)
}

// Git consults helpers in order and an empty value resets the list, so a connected origin gets ""
// then want after whatever precedes it; every owned value goes with the empty value before it, and
// want empty removes the pair.
func reconcileHelper(ctx context.Context, origin string, have []string, want string, owned func(string) bool) error {
	key := "credential." + origin + ".helper"
	next := withoutOwned(have, owned)
	if want != "" {
		next = append(next, "", want)
	}
	if slices.Equal(have, next) {
		return nil
	}
	return writeHelperValues(ctx, key, len(have) > 0, next)
}

// withoutOwned drops every owned value and the empty value directly before it.
func withoutOwned(have []string, owned func(string) bool) []string {
	next := make([]string, 0, len(have)+2)
	for _, v := range have {
		if !owned(v) {
			next = append(next, v)
			continue
		}
		if n := len(next); n > 0 && next[n-1] == "" {
			next = next[:n-1]
		}
	}
	return next
}

func writeHelperValues(ctx context.Context, key string, exists bool, values []string) error {
	if exists {
		if _, err := runGitConfig(ctx, "--unset-all", key); err != nil {
			return err
		}
	}
	for _, v := range values {
		if _, err := runGitConfig(ctx, "--add", key, v); err != nil {
			return err
		}
	}
	return nil
}

// registeredHelpers is every credential.<url>.helper value in git's global
// config, by url, in git's order, from one read.
func registeredHelpers(ctx context.Context) (map[string][]string, error) {
	out, err := runGitConfig(ctx, "-z", "--get-regexp", `^credential\..*\.helper$`)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return map[string][]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	have := map[string][]string{}
	for entry := range strings.SplitSeq(string(out), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		rest, prefixed := strings.CutPrefix(key, "credential.")
		origin, suffixed := strings.CutSuffix(rest, ".helper")
		if prefixed && suffixed && origin != "" {
			have[origin] = append(have[origin], value)
		}
	}
	return have, nil
}

func runGitConfig(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitConfigBudget)
	defer cancel()
	cmd, err := systembin.Command(ctx, "git", append([]string{"config", "--global"}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("forges: %w", err)
	}
	// git's stderr names the config file's path, which the operator's
	// GIT_CONFIG_GLOBAL or HOME chose; the exit status alone is reported.
	cmd.Stderr = io.Discard
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git config %s: %w", args[0], err)
	}
	return out, nil
}
