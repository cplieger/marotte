package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/workspace"
)

func (h *Handler) handleClone(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	if !decodePostBody(w, r, &body, "url required") {
		return
	}
	if body.URL == "" {
		httpreply.BadRequest(w, "url required")
		return
	}
	if !isAllowedRemoteScheme(body.URL) {
		slog.Warn("git clone: invalid scheme rejected", "url", urlform.LogURL(body.URL))
		httpreply.BadRequest(w, "only https:// and git@ URLs allowed")
		return
	}
	// `--` keeps the URL a positional argument against git argument-injection CVEs
	// (CVE-2017-1000117, CVE-2018-11235 and variants), on top of the scheme prefix.
	slog.Info("git clone", "url", urlform.LogURL(body.URL))
	// From here the response is NDJSON progress lines while git transfers, then one final
	// {output}/{error} line, so the client measures liveness rather than holding a wall-clock
	// timeout.
	w.Header().Set("Content-Type", "application/x-ndjson")
	rc := http.NewResponseController(w)
	lastSent := time.Time{}
	progress := func(line string) {
		if time.Since(lastSent) < progressInterval {
			return
		}
		lastSent = time.Now()
		writeCloneStreamLine(w, rc, map[string]string{"progress": progressPercent(line)})
	}
	out, err := h.clone(r.Context(), body.URL, progress)
	if err != nil {
		slog.Error("git clone: failed", "url", urlform.LogURL(body.URL), "error", err, "out", cloneLogOutput(out))
		writeCloneStreamLine(w, rc, map[string]string{"error": clientBlock(cmdFailure(out, err))})
		return
	}
	writeCloneStreamLine(w, rc, map[string]string{jsonKeyOutput: clientBlock(out)})
}

var addressInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S+`)

// cloneLogOutput is what git said of a clone as a log line carries it, each address in it as urlform.LogURL shows one:
// redactCredentials finds no password that holds a "/", a "#" or a "?".
func cloneLogOutput(out string) string {
	return logField(addressInText.ReplaceAllStringFunc(out, func(m string) string {
		address := strings.TrimRight(m, `'":,.`)
		return urlform.LogURL(address) + m[len(address):]
	}))
}

// progressPercent is the one thing a progress frame carries: the percent of a git progress record
// ("Receiving objects:  42% (21/50)"), or "" for any other line. git relays whatever the remote prints, so a percent
// is read only from the record's own position: a masked URL's `%25` is not progress.
func progressPercent(line string) string {
	if m := progressRecordPattern.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	return ""
}

var progressRecordPattern = regexp.MustCompile(`^(?:remote: )?[A-Z][a-z]*(?: [a-z]+)*: +(\d{1,3}%) \(\d+/\d+\)`)

// A var so the handler test does not have to pace a fake git in real time.
var progressInterval = 500 * time.Millisecond

// writeCloneStreamLine writes one NDJSON line of the clone response and
// flushes it, so the client sees each line as it happens rather than one
// buffered body at the end — the flush IS the liveness signal.
func writeCloneStreamLine(w http.ResponseWriter, rc *http.ResponseController, v map[string]string) {
	line, err := json.Marshal(v)
	if err != nil {
		return
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return
	}
	// A ResponseWriter with no Flusher underneath buffers until the handler
	// returns, which degrades to a single body; nothing to
	// repair from here.
	_ = rc.Flush()
}

// clone runs the clone for handleClone, choosing a plain `git clone` or adoptDestination by what
// sits at the destination, and on failure restores the destination to its pre-clone state, so a
// killed clone leaves no half-written directory behind.
func (h *Handler) clone(ctx context.Context, remote string, onProgress func(string)) (string, error) {
	name := cloneDirName(remote)
	dir := filepath.Join(h.workDir, name)
	if dir == h.workDir {
		// No name: the destination is not predictable from this URL, so let git
		// derive it and report whatever it finds. No lock and no cleanup either: the
		// destination is unknown here for the same reason.
		own, done := h.detach(ctx, cloneCeiling)
		defer done()
		return runTransfer(own, h.workDir, onProgress, "clone", "--progress", "--", remote)
	}
	// One clone per destination at a time, and none beside a remove of it: each one's cleanup
	// would otherwise take back what the other created.
	ctx, unlock, lerr := h.lockAction(ctx, dir, cloneCeiling)
	if lerr != nil {
		return "", lerr
	}
	defer unlock()
	state, inspectErr := inspectCloneDest(ctx, dir)
	if inspectErr != nil {
		return "", inspectErr
	}
	switch state {
	case destRepo:
		return "", fmt.Errorf("%s already exists and is a git repository. Delete it to clone it again", name)
	case destOccupied:
		slog.Info("git clone: adopting an existing directory", "dir", name)
		out, created, err := adoptDestination(ctx, dir, remote, onProgress)
		if err != nil && created != nil {
			// The directory held the user's content before adoption; only the
			// .git this adoption created is ours to take back, and none when it made none.
			h.discardCloneDebris(dir, name, created)
		}
		return out, err
	case destEmpty:
		out, err := runTransfer(ctx, h.workDir, onProgress, "clone", "--progress", "--", remote)
		if err != nil {
			// The user created this directory, so it stays; everything git
			// put inside a previously-empty one is debris.
			h.discardCloneDebris(dir, name, nil)
		}
		return out, err
	case destForeign:
		// Whatever sits there predates the clone, so git reports it and a failure removes nothing.
		return runTransfer(ctx, h.workDir, onProgress, "clone", "--progress", "--", remote)
	case destAbsent:
	}
	// destAbsent: git created the directory, so a failure removes it whole.
	out, err := runTransfer(ctx, h.workDir, onProgress, "clone", "--progress", "--", remote)
	if err != nil {
		if rmErr := h.removeRepoDir(dir); rmErr != nil {
			slog.Warn("git clone: failed to remove the partial destination", "dir", name, "error", rmErr)
		}
	}
	return out, err
}

// discardCloneDebris removes what a failed clone or adoption left inside a destination that existed
// before: with no initGitDir every entry (it was empty, so all is git's), otherwise only the .git
// `git init` created, and only while it is still that directory (the user's content predates it).
func (h *Handler) discardCloneDebris(dir, name string, initGitDir fs.FileInfo) {
	root, err := os.OpenRoot(h.workDir)
	if err != nil {
		slog.Warn("git clone: cleanup could not open the workspace root", "dir", name, "error", err)
		return
	}
	defer func() { _ = root.Close() }()
	rel, err := workspace.RelPath(h.workDir, dir)
	if err != nil {
		slog.Warn("git clone: cleanup refused the destination path", "dir", name, "error", err)
		return
	}
	// Opening the destination through the root refuses a symlink component,
	// so the removals below cannot be redirected outside the workspace.
	sub, err := root.OpenRoot(rel)
	if err != nil {
		// Gone already (git cleaned up after itself) is the goal state.
		return
	}
	defer func() { _ = sub.Close() }()
	if initGitDir != nil {
		now, statErr := sub.Lstat(gitDirName)
		if statErr != nil || !os.SameFile(now, initGitDir) {
			slog.Warn("git clone: kept a .git this adoption did not create", "dir", name)
			return
		}
		if rmErr := sub.RemoveAll(gitDirName); rmErr != nil {
			slog.Warn("git clone: failed to remove the adopted .git", "dir", name, "error", rmErr)
		}
		return
	}
	f, err := sub.Open(".")
	if err != nil {
		slog.Warn("git clone: cleanup could not list the destination", "dir", name, "error", err)
		return
	}
	entries, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		slog.Warn("git clone: cleanup could not list the destination", "dir", name, "error", err)
		return
	}
	for _, entry := range entries {
		if err := sub.RemoveAll(entry); err != nil {
			slog.Warn("git clone: failed to remove clone debris", "dir", name, "entry", entry, "error", err)
		}
	}
}

type destState int

const (
	// destAbsent is nothing at the name: git creates the directory, so a failed clone removes it whole.
	destAbsent destState = iota
	// destForeign is a name that holds something other than a directory, or that could not be read. Git reports it,
	// and a failed clone removes nothing there.
	destForeign
	destEmpty
	destRepo
	destOccupied
)

// A symlink reads as destForeign deliberately: adopting one would write through it to a target the
// caller never named, so it stays git's error to report. An error, cancellation included, means
// the destination could not be told apart from a repository, so nothing may act on it.
func inspectCloneDest(ctx context.Context, dir string) (destState, error) {
	if err := ctx.Err(); err != nil {
		return destForeign, err
	}
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return destAbsent, nil
	case err != nil || !fi.IsDir():
		return destForeign, nil
	}
	_, err = os.Stat(filepath.Join(dir, gitDirName))
	switch {
	case err == nil:
		return destRepo, nil
	case !errors.Is(err, fs.ErrNotExist):
		return destForeign, fmt.Errorf("cannot tell whether %s is a git repository: %w", filepath.Base(dir), err)
	}
	ents, err := os.ReadDir(dir)
	switch {
	case err != nil:
		return destForeign, nil
	case len(ents) == 0:
		return destEmpty, nil
	}
	return destOccupied, nil
}

// adoptDestination clones remote into an existing non-empty directory, which plain `git clone`
// refuses: `git init`, add origin, fetch, then check out origin/HEAD. Needed because code
// intelligence writes <workspace>/.kiro/settings/lsp.json into a directory before its repo is
// cloned. initGitDir is the .git its `git init` left, nil when it left none.
func adoptDestination(ctx context.Context, dir, remote string, onProgress func(string)) (out string, initGitDir fs.FileInfo, err error) {
	out, err = adoptInto(ctx, dir, remote, onProgress, func() {
		if fi, statErr := os.Lstat(filepath.Join(dir, gitDirName)); statErr == nil {
			initGitDir = fi
		}
	})
	return out, initGitDir, err
}

// adoptionStarting runs before adoption makes the .git. A var for tests, which make one there as
// another writer could.
var adoptionStarting = func(string) {}

// adoptInto runs adoptDestination's steps, calling afterInit once its .git exists.
func adoptInto(ctx context.Context, dir, remote string, onProgress func(string), afterInit func()) (string, error) {
	var combined strings.Builder
	run := func(args ...string) (string, error) {
		out, err := gitCmd(ctx, dir, args...)
		if out != "" {
			combined.WriteString(out)
			combined.WriteString("\n")
		}
		return out, err
	}
	report := func() string { return strings.TrimSpace(combined.String()) }

	// The .git is made here, exclusively, so one another writer made since the destination was
	// inspected refuses the adoption and is never taken back as this clone's.
	adoptionStarting(dir)
	if err := os.Mkdir(filepath.Join(dir, gitDirName), 0o777); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return report(), fmt.Errorf("%s became a git repository while the clone started; nothing was changed", filepath.Base(dir))
		}
		return report(), err
	}
	afterInit()
	if _, initErr := run("init", "--quiet"); initErr != nil {
		return report(), initErr
	}
	// `--` barrier for the same reason handleClone passes one.
	if _, err := run(subRemote, "add", remoteOrigin, "--", remote); err != nil {
		return report(), err
	}
	// The fetch is the adoption's transfer leg — the only step that moves
	// data over the network — so it runs under the same progress-driven
	// liveness the plain clone gets (--progress instead of --quiet).
	if out, err := runTransfer(ctx, dir, onProgress, subFetch, "--progress", "--no-tags", remoteOrigin); err != nil {
		if out != "" {
			combined.WriteString(out)
			combined.WriteString("\n")
		}
		return report(), err
	}
	// A remote with no commits has no origin/HEAD; the repository is initialised and tracked with
	// nothing to check out. An ended ctx fails here too, and is no such answer.
	if _, err := run(subRemote, "set-head", remoteOrigin, "--auto"); err != nil {
		return report(), ctx.Err()
	}
	head, err := run("symbolic-ref", "--short", "refs/remotes/"+remoteOrigin+"/HEAD")
	if err != nil {
		return report(), ctx.Err()
	}
	// --short answers "origin/<branch>"; the local branch is what remains.
	branch := strings.TrimPrefix(strings.TrimSpace(head), remoteOrigin+"/")
	if !isValidGitRef(branch) {
		return report(), fmt.Errorf("remote HEAD is not a usable branch name: %q", branch)
	}
	// A tracking branch by DWIM, exactly what clone would have left behind.
	if _, err := run(subCheckout, branch); err != nil {
		return report(), err
	}
	return report(), nil
}

// isAllowedRemoteScheme reports whether url uses a transport scheme
// permitted for clone: https:// or scp-style (git@). Restricted to those
// two to prevent the UI from accidentally driving insecure transports
// (http://) or remote helpers (ext::).
func isAllowedRemoteScheme(url string) bool {
	return strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "git@")
}
