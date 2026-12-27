package git

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/pathinside"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/workspace"
	"golang.org/x/sync/errgroup"
)

// allRepoStatus is gitStatusResp plus the repo name, so the dashboard can group.
type allRepoStatus struct {
	Repo string `json:"repo"`
	gitStatusResp
}

// Scan budgets. perRepoBudget keeps one wedged repo to a partial row rather than a
// stalled dashboard. statusColdWait is the WHOLE scan budget, because a cold wait
// expiring first answers `{repos: []}` — a claim about the tree, not about the read.
const (
	statusScanBudget = 30 * time.Second
	perRepoBudget    = 10 * time.Second
	statusMaxAge     = 10 * time.Second
	statusColdWait   = statusScanBudget
	// statusScopedWait sits under the Changes tab's 15s read timeout, so a slow scan
	// answers with the older snapshot rather than an error.
	statusScopedWait = perRepoBudget
	// scanConcurrency bounds fork+exec pressure, not CPU: each repo is two
	// short-lived git subprocesses.
	scanConcurrency = 8
	// statusPathsMax caps one scoped read's paths; the excess is dropped, since a
	// scoped refresh exists to scan FEWER repos than a full one.
	statusPathsMax = 64
)

// handleStatusAll answers the multi-repo dashboard from the newest completed scan plus
// its age, and refreshes behind the answer (status_cache.go says why). Three reads
// wait: the FIRST read of a process, a POST, which fetches every remote first, and
// `?paths=`, which narrows the refresh to the repositories owning those paths,
// resolved server-side. A fetch writes refs and reaches the network, so it is never a
// GET: a link or a redirect can make a GET, and over plain HTTP no Fetch Metadata
// marks it.
func (h *Handler) handleStatusAll(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost:
	case r.Method == http.MethodGet && !r.URL.Query().Has("fetch"):
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	doFetch := r.Method == http.MethodPost
	key := statusKeyPoll
	if doFetch {
		key = statusKeyFetch
	}
	snap, running := h.statusCache.read(key)
	scoped, only := h.statusScope(r, snap)
	wait := h.coldWait(snap, doFetch)
	switch {
	case scoped && len(only) == 0:
		// Paths named but unowned: rescanning everything would be the opposite of the
		// request, so answer from the snapshot unchanged.
	case scoped:
		// The named repositories just moved, so the snapshot predates them.
		running = h.refreshStatus(r, key, doFetch, only)
		wait = statusScopedWait
	case doFetch || snap.stale(statusMaxAge):
		running = h.refreshStatus(r, key, doFetch, nil)
	}
	if wait > 0 {
		snap = h.awaitStatusAll(r, key, running, wait)
		_, running = h.statusCache.read(key)
	}
	httpserver.WriteJSON(w, statusAllResp{
		Repos:    snap.rows(),
		AgeMS:    snap.age().Milliseconds(),
		Scanning: running != nil,
	})
}

// scoped reports whether this read is a scoped one at all. A COLD read carrying paths is not
// scoped: publishing a two-repo result into no snapshot leaves a partial scan later reads cannot
// tell from a whole one. An unowned path is dropped.
func (h *Handler) statusScope(r *http.Request, snap *statusSnapshot) (scoped bool, only map[string]struct{}) {
	// One path per parameter, as written: a comma or a space can be part of a name.
	raw := r.URL.Query()["paths"]
	if len(raw) == 0 || snap == nil {
		return false, nil
	}
	repos := h.cachedDiscoverRepos(r.Context())
	only = make(map[string]struct{}, 4)
	seen := 0
	for _, p := range raw {
		if p == "" {
			continue
		}
		seen++
		if seen > statusPathsMax {
			break
		}
		// Checked before ownerOf, which would otherwise resolve `../elsewhere` to the
		// workspace-root repo — it owns every path no subdirectory repo claims.
		if pathinside.RelEscapes(p) {
			continue
		}
		// ownerOf answers for a path INSIDE a repository, so a repository's own
		// directory is matched here.
		if slices.ContainsFunc(repos, func(e repoEntry) bool { return e.Name == p }) {
			only[p] = struct{}{}
			continue
		}
		if repo, _, ok := h.ownerOf(r.Context(), p); ok {
			only[repo] = struct{}{}
		}
	}
	return true, only
}

// statusAllResp is the dashboard's answer: the newest completed scan, how old it is,
// and whether one is running behind it. The age is what lets the answer be immediate.
type statusAllResp struct {
	Repos    []allRepoStatus `json:"repos"`
	AgeMS    int64           `json:"age_ms"`
	Scanning bool            `json:"scanning"`
}

// coldWait is how long this read may wait for the scan in flight: nothing for an
// ordinary poll with a snapshot, the cold budget for a process's first read, and the
// whole-scan budget for a forced refresh.
func (*Handler) coldWait(snap *statusSnapshot, doFetch bool) time.Duration {
	switch {
	case doFetch:
		return statusScanBudget
	case snap == nil:
		return statusColdWait
	default:
		return 0
	}
}

// refreshStatus starts a scan for key unless one is in flight and returns the channel that closes
// when it publishes, nil once Shutdown has begun. `only` names the repositories to scan (nil =
// all); a scoped result is merged. The scan keeps the request's values but not its cancellation,
// and Shutdown ends it.
func (h *Handler) refreshStatus(r *http.Request, key string, doFetch bool, only map[string]struct{}) chan struct{} {
	h.scanMu.Lock()
	defer h.scanMu.Unlock()
	// Checked before claim: a claim this call then could not run would hold the slot forever.
	if h.lifetime.Err() != nil {
		return nil
	}
	done, started := h.statusCache.claim(key, only)
	if !started {
		return done
	}
	parent := context.WithoutCancel(r.Context())
	h.scans.Go(func() {
		for scope, run := only, true; run; {
			ctx, cancel := context.WithTimeout(parent, statusScanBudget)
			stop := context.AfterFunc(h.lifetime, cancel)
			rows := h.scanRepos(ctx, doFetch, scope)
			stop()
			cancel()
			scope, run = h.statusCache.finish(key, rows)
		}
	})
	return done
}

// awaitStatusAll waits for the scan in flight to publish, bounded by budget and by
// the request going away, then returns whatever the holder has: a timeout answers
// from the older snapshot rather than holding the request open.
func (h *Handler) awaitStatusAll(r *http.Request, key string, running chan struct{}, budget time.Duration) *statusSnapshot {
	if running != nil {
		timer := time.NewTimer(budget)
		defer timer.Stop()
		select {
		case <-running:
		case <-r.Context().Done():
		case <-timer.C:
		}
	}
	snap, _ := h.statusCache.read(key)
	return snap
}

// scanRepos collects the status of every cloned repo under workDir, bounded per repo. A
// non-nil `only` narrows it, and the result is then a PARTIAL scan the caller must
// merge rather than publish.
func (h *Handler) scanRepos(ctx context.Context, doFetch bool, only map[string]struct{}) []allRepoStatus {
	repos := h.cachedDiscoverRepos(ctx)
	if only != nil {
		repos = slices.DeleteFunc(slices.Clone(repos), func(e repoEntry) bool {
			_, want := only[e.Name]
			return !want
		})
	}
	results := make([]allRepoStatus, len(repos))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(scanConcurrency)
	for i, e := range repos {
		g.Go(func() error {
			rctx, rcancel := context.WithTimeout(gctx, perRepoBudget)
			defer rcancel()
			st := collectStatus(rctx, e.Dir, h.timeouts, &h.fetchFlight, doFetch)
			results[i] = allRepoStatus{Repo: e.Name, gitStatusResp: st}
			return nil
		})
	}
	_ = g.Wait()
	return results
}

func (h *Handler) handleRepos(w http.ResponseWriter, r *http.Request) {
	discovered := h.cachedDiscoverRepos(r.Context())
	repos := make([]string, len(discovered))
	for i, d := range discovered {
		repos[i] = d.Name
	}
	httpserver.WriteJSON(w, map[string]any{jsonKeyRepos: repos})
}

// handleShow serves a file's CONTENT at a git ref — the base side of the
// editor's diff-vs-HEAD pane, whose working-tree side comes from /api/file.
func (h *Handler) handleShow(w http.ResponseWriter, r *http.Request) {
	requested := r.URL.Query().Get("path")
	if requested == "" {
		httpreply.BadRequest(w, "path required")
		return
	}
	// Rejects traversal and the whole ASCII control range plus DEL, so no invisible byte reaches a
	// log sink or downstream tooling.
	if !validateFilePath(requested) {
		slog.Warn("git show: invalid path rejected", "repo", logsafe.Field(h.repoDir(repoFromQuery(r))), "path_len", len(requested))
		httpreply.BadRequest(w, "invalid path")
		return
	}
	ref := cmp.Or(r.URL.Query().Get("ref"), refHEAD)
	if !isValidGitRef(ref) {
		slog.Warn("git show: invalid ref rejected", "repo", logsafe.Field(h.repoDir(repoFromQuery(r))), "ref", ref)
		httpreply.BadRequest(w, "invalid ref")
		return
	}
	// An absent `repo` means resolve it: the caller knows nothing of repos, so its path
	// is workspace-relative.
	repo := repoFromQuery(r)
	file := requested
	if repo == "" {
		owner, inRepo, ok := h.ownerOf(r.Context(), requested)
		if !ok {
			// Not a failure: no committed revision to show, so the client renders an
			// all-add diff against an empty base.
			writeGitError(w, kindNotInRepo, "")
			return
		}
		repo, file = owner, inRepo
	}
	dir := h.repoDir(repo)
	// gitShowCmd carries --no-textconv, so the raw-blob pin is inherited here.
	blob, stderr, err := gitShowCmd(r.Context(), dir, ref, file, h.showMax)
	if err != nil {
		switch {
		case errors.Is(err, errPathNotInRef):
			// Absent at ref: empty content renders as an all-add diff, and the marker stops the
			// base pane being captioned with the ref. Emitted only here, so its presence is the
			// answer.
			httpserver.WriteJSON(w, ShowResponse{Absent: true})
		case errors.Is(err, errBlobTooLarge):
			httpserver.WriteJSONStatus(w, http.StatusRequestEntityTooLarge,
				ShowRefusal{Error: "revision too large to diff", Code: showTooLarge})
		default:
			slog.Warn("git show failed", "repo", logsafe.Field(dir), "ref", ref, "path", logsafe.Field(file), "error", logsafe.Field(err.Error()), "out", logField(stderr))
			writeGitError(w, kindShowFailed, clientBlock(stderr))
		}
		return
	}
	// Classified before it becomes a JSON string, which would turn a NUL-bearing or malformed
	// blob into U+FFFD text the diff pane cannot tell from the real bytes.
	switch {
	case bytes.IndexByte(blob[:min(len(blob), binarySniffN)], 0) >= 0:
		httpserver.WriteJSONStatus(w, http.StatusUnsupportedMediaType,
			ShowRefusal{Error: "binary revision", Code: showBinary})
	case !utf8.Valid(blob):
		httpserver.WriteJSONStatus(w, http.StatusUnsupportedMediaType,
			ShowRefusal{Error: "revision is not UTF-8 text", Code: showNotUTF8})
	default:
		httpserver.WriteJSON(w, ShowResponse{Content: string(blob)})
	}
}

// ShowResponse is GET /api/git/show's success reply. Absent marks a path the ref does not
// hold, whose Content is legitimately empty.
type ShowResponse struct {
	Content string `json:"content"`
	Absent  bool   `json:"absent,omitempty"`
}

// ShowRefusalCode is the machine-readable reason on a ShowRefusal.
type ShowRefusalCode string

const (
	// showTooLarge is a revision over the show cap, answered 413.
	showTooLarge ShowRefusalCode = "too_large"
	// showBinary is a revision with a NUL in its first 8 KiB, answered 415.
	showBinary ShowRefusalCode = "binary"
	// showNotUTF8 is a revision that is not valid UTF-8, answered 415.
	showNotUTF8 ShowRefusalCode = "not_utf8"
)

// Values lists ShowRefusalCode's wire members in declaration order.
func (ShowRefusalCode) Values() []string {
	return []string{string(showTooLarge), string(showBinary), string(showNotUTF8)}
}

// ShowRefusal is a refused GET /api/git/show's body; it carries no content.
type ShowRefusal struct {
	Error string          `json:"error"`
	Code  ShowRefusalCode `json:"code"`
}

// binarySniffN is the NUL-sniff window, the same 8 KiB the file routes read.
const binarySniffN = 8192

func (h *Handler) handleLog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dir := h.repoDir(repoFromQuery(r))
	ref := refHEAD
	if branch, err := gitCmd(ctx, dir, "branch", "--show-current"); err == nil && branch != "" {
		if _, err := gitCmd(ctx, dir, "rev-parse", "--verify", "origin/"+branch); err == nil {
			ref = "origin/" + branch
		}
	}
	out, err := gitCmd(ctx, dir, "log", ref, "--oneline", "-20", "--no-decorate")
	if err != nil {
		slog.Debug("git log failed", "repo", logsafe.Field(dir), "ref", ref, "error", logsafe.Field(err.Error()), "out", logField(out))
		httpserver.WriteJSON(w, map[string]any{"entries": []string{}, "remote": "", "behind": 0, "commit_url_prefix": ""})
		return
	}
	// Not pinned to []string{} the way `branches` is: a successful git log means at
	// least one line, and a no-commits repo takes the error path above.
	var lines []string
	for line := range strings.SplitSeq(out, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	remote, rErr := gitCmd(ctx, dir, subRemote, "get-url", remoteOrigin)
	if rErr != nil {
		slog.Debug("git remote get-url failed during log", "repo", logsafe.Field(dir), "error", logsafe.Field(rErr.Error()))
	}
	// Two values from one string: the commit prefix is PARSED, so it takes redaction alone; the
	// "remote" field is read by a human and takes the single-line bound too.
	parsedRemote := redactCredentials(remote)
	remote = clientLine(remote)
	behind := 0
	if ab, err := gitCmd(ctx, dir, "rev-list", "--left-right", "--count", "HEAD...@{upstream}"); err == nil {
		parts := strings.Fields(ab)
		if len(parts) == 2 {
			if n, berr := strconv.Atoi(parts[1]); berr == nil {
				behind = n
			}
		}
	}
	httpserver.WriteJSON(w, map[string]any{
		"entries":           lines,
		"remote":            remote,
		"behind":            behind,
		"commit_url_prefix": commitURLPrefix(parsedRemote),
	})
}

// maxBranchCommits caps the subjects GET /api/git/branch-commits returns: a wrong base can put a
// whole history in range, and the list is a starting point for a PR body, not an audit.
const maxBranchCommits = 100

// handleBranchCommits answers GET /api/git/branch-commits?repo=&base=&head= with the subjects of
// head's commits that base lacks, oldest first, merges excluded, at most maxBranchCommits (the
// newest). head defaults to HEAD. A range git cannot resolve (a ref still being typed) answers an
// empty list; a malformed ref is a 400.
func (h *Handler) handleBranchCommits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	base, head := q.Get("base"), q.Get("head")
	if head == "" {
		head = refHEAD
	}
	if !isValidGitRef(base) || !isValidGitRef(head) {
		httpreply.BadRequest(w, "invalid branch name")
		return
	}
	dir := h.repoDir(repoFromQuery(r))
	rng := pullRequestRef(ctx, dir, base) + ".." + pullRequestRef(ctx, dir, head)
	// --topo-order: commits a rebase stamped in one second tie on date, and a merged line would
	// interleave with its target's.
	out, err := gitCmd(ctx, dir, "log", "--no-merges", "--topo-order", "--reverse", "--format=%s",
		"-n"+strconv.Itoa(maxBranchCommits), rng)
	subjects := []string{}
	if err != nil {
		slog.Debug("git branch commits failed", "repo", logsafe.Field(dir), "range", logsafe.Field(rng), "error", logsafe.Field(err.Error()), "out", logField(out))
		httpserver.WriteJSON(w, map[string]any{"subjects": subjects})
		return
	}
	for line := range strings.SplitSeq(out, "\n") {
		if line != "" {
			// A subject is upstream text: git keeps whatever bytes the author wrote.
			subjects = append(subjects, clientLine(line))
		}
	}
	httpserver.WriteJSON(w, map[string]any{"subjects": subjects})
}

// pullRequestRef is the commit a forge compares for ref: origin's copy when one exists, since the
// pull request is opened against the remote, else the local ref. HEAD stays HEAD, because
// origin/HEAD names the remote's default branch, not this checkout.
func pullRequestRef(ctx context.Context, dir, ref string) string {
	if ref == refHEAD {
		return ref
	}
	remote := remoteOrigin + "/" + ref
	if _, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", remote+"^{commit}"); err == nil {
		return remote
	}
	return ref
}

// branchFormat lists each branch as its full refname, HEAD marker and git's own short name,
// NUL-separated. git forbids control characters in a refname, so a newline ends a record and a NUL
// ends a field. The short name is git's, which tells a local origin/main (heads/origin/main) from
// the remote-tracking one.
const branchFormat = "--format=%(refname)%00%(HEAD)%00%(refname:short)"

func (h *Handler) handleBranches(w http.ResponseWriter, r *http.Request) {
	dir := h.repoDir(repoFromQuery(r))
	// Read byte for byte, never trimmed: a refname may end in a no-break space.
	raw, err := gitExec(r.Context(), dir, "branch", "-a", branchFormat).Output()
	if err = gitWaitErr(err); err != nil {
		httpserver.WriteJSON(w, map[string]any{"branches": []any{}, "current": ""})
		return
	}
	branches := parseBranches(raw)
	labelCollisions(branches)
	// current names the checked-out branch, as each row's own flag does.
	current := ""
	for _, b := range branches {
		if b.Current {
			current = b.Name
		}
	}
	httpserver.WriteJSON(w, map[string]any{"branches": branches, "current": current})
}

type branchEntry struct {
	Name    string `json:"name"`
	Ref     string `json:"ref"`
	short   string
	Current bool `json:"current"`
}

// parseBranches reads branchFormat's records. A detached HEAD lists as "(HEAD detached at …)",
// no ref; a ref a switch would refuse, or that JSON cannot carry byte for byte, is left out too.
func parseBranches(raw []byte) []branchEntry {
	branches := []branchEntry{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) != 3 || !switchable(fields[0]) || !utf8.ValidString(fields[2]) {
			continue
		}
		// A refname comes back FROM git, so it is upstream text: git forbids ASCII controls in
		// refnames but not Unicode format characters such as bidi controls. name is for display
		// and capped, so two long refs can share it; ref is the whole refname, which the picker
		// keys its rows by and switches to.
		branches = append(branches, branchEntry{
			Name: clientLine(fields[2]), Ref: fields[0], short: fields[2], Current: fields[1] == "*",
		})
	}
	return branches
}

// labelCollisions gives the branches whose capped names collide labels that tell them apart
// (distinctLabel).
func labelCollisions(branches []branchEntry) {
	groups := map[string][]int{}
	for i := range branches {
		groups[branches[i].Name] = append(groups[branches[i].Name], i)
	}
	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		shorts := make([]string, len(group))
		for k, i := range group {
			shorts[k] = branches[i].short
		}
		for k, i := range group {
			branches[i].Name = distinctLabel(shorts, k)
		}
	}
	// One window cannot tell apart refs that differ in two places far apart, so a label still shared
	// is told apart by its ref.
	counts := map[string]int{}
	for i := range branches {
		counts[branches[i].Name]++
	}
	for i := range branches {
		if counts[branches[i].Name] > 1 {
			sum := sha256.Sum256([]byte(branches[i].Ref))
			branches[i].Name += " · " + hex.EncodeToString(sum[:4])
		}
	}
}

// branchPartBytes is each of the three parts a colliding branch name keeps (its head, the part
// where it first differs from the names it collides with, and its tail), so the three fit the cap.
const branchPartBytes = maxRemoteURLBytes / 3

// distinctLabel is shorts[k] shown so the person choosing can tell it from the other names it caps
// to: its head, the part from where it first differs from the closest of them, and its tail.
func distinctLabel(shorts []string, k int) string {
	s := shorts[k]
	differ := 0
	for j, other := range shorts {
		if j == k {
			continue
		}
		n := 0
		for n < len(s) && n < len(other) && s[n] == other[n] {
			n++
		}
		differ = max(differ, n)
	}
	from := max(0, differ-branchPartBytes/4)
	for from > 0 && !utf8.RuneStart(s[from]) {
		from--
	}
	mid := textsafe.CapBytes(s[from:], branchPartBytes)
	return clientLine(textsafe.CapBytes(s, branchPartBytes)) + " … " + clientLine(mid) + " … " +
		clientLine(textsafe.CapBytesTail(s, branchPartBytes))
}

// switchable reports whether ref is a full branch ref a switch accepts: valid UTF-8, a valid ref,
// under refs/, and with the name switchArgs hands git valid too, so a ref such as refs/heads/-Cx
// never reaches git as an option.
func switchable(ref string) bool {
	if !strings.HasPrefix(ref, "refs/") || !utf8.ValidString(ref) || !isValidGitRef(ref) {
		return false
	}
	return validSwitchTarget(ref)
}

// switchName is the name a switch hands git for a listed ref: a remote-tracking ref itself (it
// detaches at the commit that ref names, resolveSwitch), a local branch without refs/heads/.
func switchName(ref string) string {
	if strings.HasPrefix(ref, "refs/remotes/") {
		return ref
	}
	return strings.TrimPrefix(ref, "refs/heads/")
}

// validSwitchTarget reports whether the name a switch hands git for branch is a valid ref, so a
// ref such as refs/heads/-Cx never reaches git as an option.
func validSwitchTarget(branch string) bool {
	return isValidGitRef(switchName(branch))
}

// flagNoOverwriteIgnore keeps an ignored local file a switch's target tracks.
const flagNoOverwriteIgnore = "--no-overwrite-ignore"

// errNoSuchBranch is a switch to a branch the repository no longer has.
var errNoSuchBranch = errors.New("that branch no longer exists; reopen the list to see the branches now")

// resolveSwitch is the `git switch` that moves HEAD to branch, resolved against the refs as they
// are now: a remote-tracking ref detaches at the commit `show-ref --verify` names for exactly
// that ref, so a tag spelling the same name never stands in; a local branch switches by name with
// --no-guess, so a missing one is never created; a short name a client sends without refs/ is a
// local branch when one exists, else the remote-tracking ref of that name. No arm takes a path,
// so a branch gone since the list was shown fails rather than restoring a same-named file, and
// --no-overwrite-ignore keeps an ignored local file the target tracks.
func resolveSwitch(ctx context.Context, dir, branch string) ([]string, error) {
	detach := func(ref string) ([]string, error) {
		sha, err := gitCmd(ctx, dir, "show-ref", "--verify", "--hash", ref)
		if err != nil || sha == "" {
			return nil, errNoSuchBranch
		}
		return []string{subSwitch, flagNoOverwriteIgnore, "--detach", sha}, nil
	}
	// A short name git lists (heads/origin/main beside remotes/origin/main) stands for that ref.
	if !strings.HasPrefix(branch, "refs/") {
		if ref, ok := listedRef(ctx, dir, branch); ok {
			branch = ref
		}
	}
	if strings.HasPrefix(branch, "refs/remotes/") {
		return detach(branch)
	}
	name := strings.TrimPrefix(branch, "refs/heads/")
	if _, err := gitCmd(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+name); err == nil {
		return []string{subSwitch, flagNoOverwriteIgnore, "--no-guess", name}, nil
	}
	if !strings.HasPrefix(branch, "refs/") {
		return detach("refs/remotes/" + branch)
	}
	return nil, errNoSuchBranch
}

// listedRef is the full ref of the one branch git lists by the short name short; ok is false
// when none or several do.
func listedRef(ctx context.Context, dir, short string) (string, bool) {
	raw, err := gitRaw(ctx, dir, "branch", "-a", branchFormat)
	if err != nil {
		return "", false
	}
	ref := ""
	for _, b := range parseBranches(raw) {
		if b.short != short {
			continue
		}
		if ref != "" {
			return "", false
		}
		ref = b.Ref
	}
	return ref, ref != ""
}

func (h *Handler) handleCheckout(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		repoBody

		Branch string `json:"branch"`
		Create bool   `json:"create"`
	}
	if !decodePostBody(w, r, &body, "branch required") {
		return
	}
	if body.Branch == "" {
		httpreply.BadRequest(w, "branch required")
		return
	}
	// `git switch` takes a branch, never a path, but a leading dash would still read as an
	// option, so the name git receives must be validated, not only the ref.
	if !isValidGitRef(body.Branch) || (!body.Create && !validSwitchTarget(body.Branch)) {
		slog.Warn("git checkout: invalid branch rejected", "repo", body.Repo, "branch", body.Branch)
		httpreply.BadRequest(w, "invalid branch name")
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	args := []string{subSwitch, flagNoOverwriteIgnore, "--create", body.Branch}
	if !body.Create {
		var err error
		if args, err = resolveSwitch(r.Context(), dir, body.Branch); err != nil {
			httpserver.WriteJSON(w, httpreply.ErrorJSON(err.Error()))
			return
		}
	}
	slog.Info("git checkout", "repo", body.Repo, "branch", body.Branch, "create", body.Create)
	out, err := gitCmd(r.Context(), dir, args...)
	writeCmdResult(w, out, err)
}

// handleRemove deletes a listed repository's local copy, and only the one whose local work its
// confirm showed (handleLocalWork): a token naming another inventory refuses with status_changed.
func (h *Handler) handleRemove(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		repoBody

		Token string `json:"token"`
	}
	if !decodePostBody(w, r, &body, "repo name required (cannot remove workspace root)") {
		return
	}
	ctx := r.Context()
	e, ok := h.listedRepo(ctx, body.Repo)
	if !ok {
		httpreply.BadRequest(w, errNotListedRepo.Error()+"; that path is not a repository it can remove")
		return
	}
	unlock, locked := h.lockRepo(w, r, e.Dir)
	if !locked {
		return
	}
	defer unlock()
	if lw, err := readLocalWork(ctx, e.Dir); err != nil || body.Token == "" || lw.Token != body.Token {
		writeStatusChanged(w)
		return
	}
	if err := h.removeRepoDir(e.Dir); err != nil {
		if errors.Is(err, errUnsafeRepoPath) {
			slog.Warn("git remove: refused", "repo", body.Repo, "error", err)
			httpreply.BadRequest(w, "that repo path is not inside the workspace")
			return
		}
		slog.Error("git remove: failed", "repo", body.Repo, "error", err)
		httpserver.WriteJSON(w, httpreply.ErrorJSON("remove failed"))
		return
	}
	slog.Info("git remove", "repo", body.Repo)
	httpserver.OK(w)
}

// removeRepoDir unlinks dir through a parent pinned inside a confined root on the workspace, never
// by name, so a checked directory later replaced by a symlink cannot redirect the delete. A repo
// the user symlinked in stays removable.
func (h *Handler) removeRepoDir(dir string) error {
	root, err := os.OpenRoot(h.workDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	rel, err := workspace.RelPath(h.workDir, dir)
	if err != nil {
		return fmt.Errorf("%w: %w", errUnsafeRepoPath, err)
	}
	parent, base, err := filesafe.OpenParentInRoot(root, rel)
	if err != nil {
		// A gone parent is the same answer as a gone path. Only not-exist: a component
		// refused for being a symlink or non-directory is a real failure.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%w: %w", errUnsafeRepoPath, err)
	}
	defer func() { _ = parent.Close() }()
	return parent.RemoveAll(base)
}
