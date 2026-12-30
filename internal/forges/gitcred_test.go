package forges

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/core/systembin"
	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/marotte/internal/testsupport"
)

func writeGitConfig(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("Setup: write %s: %v", path, err)
	}
}

func helperValuesFor(t *testing.T, url string) []string {
	t.Helper()
	have, err := registeredHelpers(t.Context())
	if err != nil {
		t.Fatalf("read credential.%s.helper: %v", url, err)
	}
	return have[url]
}

// reconcileOne reconciles url's helpers against git's current config.
func reconcileOne(t *testing.T, url, want, configDir string) error {
	t.Helper()
	have, err := registeredHelpers(t.Context())
	if err != nil {
		return err
	}
	return reconcileHelper(t.Context(), url, have[url], want, func(v string) bool { return ownsHelperValue(v, configDir) })
}

func mustHelperValue(t *testing.T, bin, configDir string) string {
	t.Helper()
	v, err := helperValue(bin, configDir, socketIn(configDir))
	if err != nil {
		t.Fatalf("helperValue(%q, %q): %v", bin, configDir, err)
	}
	return v
}

// answerGit serves m's answers to git at its socket, as marotte does. The returned func ends that.
func answerGit(t *testing.T, m *Manager) (stop func()) {
	t.Helper()
	ln, err := ownersock.Listen(ownersock.Config{Path: m.socket})
	if err != nil {
		t.Fatalf("Setup: listen for git: %v", err)
	}
	mux := http.NewServeMux()
	m.RegisterGit(mux)
	srv := &http.Server{Handler: mux, ConnContext: ownersock.ConnContext}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Serve(ln)
	}()
	stop = sync.OnceFunc(func() {
		_ = srv.Close()
		<-served
		_ = os.RemoveAll(filepath.Dir(m.socket))
	})
	t.Cleanup(stop)
	return stop
}

// askHelper runs the helper as git does, over the socket of the marotte in dir.
func askHelper(t *testing.T, dir, action, input string) (code int, out, diag string) {
	t.Helper()
	var o, d bytes.Buffer
	code = RunCredentialHelper(t.Context(), []string{"--config-dir", dir, "--socket", socketIn(dir), action}, strings.NewReader(input), &o, &d)
	return code, o.String(), d.String()
}

// question is what git asks for host, and with a path once it is told to send one.
func question(host, path string) string {
	q := "protocol=https\nhost=" + host + "\n"
	if path != "" {
		q += "path=" + path + "\n"
	}
	return q + "\n"
}

// gitAnswer is what git hears for host, "" for nothing.
func gitAnswer(t *testing.T, m *Manager, host string) string {
	t.Helper()
	defer answerGit(t, m)()
	code, out, _ := askHelper(t, m.configDir, "get", question(host, ""))
	if code != 0 {
		t.Fatalf("the credential helper exited %d", code)
	}
	return out
}

func TestHelperValue_LeadingSlashOutsideTheQuotes(t *testing.T) {
	bin := "/tmp/it's a dir/marotte"
	cfgDir := "/srv/my config"
	v := mustHelperValue(t, bin, cfgDir)

	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "'") || strings.HasPrefix(v, "!") {
		t.Fatalf("helperValue(%q, %q) = %q, want a value starting with / and never with a quote or !", bin, cfgDir, v)
	}
	sh, err := systembin.Command(t.Context(), "sh", "-c", `set -- `+v+` get; printf '%s\0' "$@"`)
	if err != nil {
		t.Skip("no system sh to split the value with")
	}
	out, err := sh.Output()
	if err != nil {
		t.Fatalf("sh splitting %q: %v", v, err)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	want := []string{bin, HelperCommand, "--config-dir", cfgDir, "--socket", socketIn(cfgDir), "get"}
	if !slices.Equal(got, want) {
		t.Errorf("the shell splits helperValue(%q, %q) = %q into %q, want %q", bin, cfgDir, v, got, want)
	}
}

// An older marotte registered the helper without a socket; its entry is this config folder's all the same.
func TestOwnsHelperValue(t *testing.T) {
	const dir = "/srv/config"
	for name, tc := range map[string]struct {
		value string
		want  bool
	}{
		"this marotte":            {mustHelperValue(t, "/opt/marotte/marotte", dir), true},
		"another place of it":     {mustHelperValue(t, "/old/marotte", dir), true},
		"registered before":       {"/'opt/marotte/marotte' git-credential --config-dir '/srv/config'", true},
		"another config folder":   {mustHelperValue(t, "/opt/marotte/marotte", "/srv/config-2"), false},
		"a person's own":          {"!/usr/bin/gh auth git-credential", false},
		"a folder it begins with": {"/'opt/marotte/marotte' git-credential --config-dir '/srv/config'x", false},
		"nothing":                 {"", false},
	} {
		if got := ownsHelperValue(tc.value, dir); got != tc.want {
			t.Errorf("%s: ownsHelperValue(%q) = %v, want %v", name, tc.value, got, tc.want)
		}
	}
}

func TestReconcileHelper_AppendsResetThenValueAfterForeignEntries(t *testing.T) {
	gitcfg := isolateGit(t)
	writeGitConfig(t, gitcfg, "[user]\n\tname = someone\n"+
		"[credential \"https://github.com\"]\n\thelper = \n\thelper = !/usr/bin/gh auth git-credential\n")
	cfgDir := t.TempDir()
	want := mustHelperValue(t, testHelperBin, cfgDir)

	if err := reconcileOne(t, githubOrigin, want, cfgDir); err != nil {
		t.Fatalf("reconcileHelper: %v", err)
	}
	got := helperValuesFor(t, githubOrigin)
	wantList := []string{"", "!/usr/bin/gh auth git-credential", "", want}
	if !slices.Equal(got, wantList) {
		t.Errorf("credential.https://github.com.helper = %q, want %q", got, wantList)
	}
	if name, err := runGitConfig(t.Context(), "--get", "user.name"); err != nil || strings.TrimSpace(string(name)) != "someone" {
		t.Errorf("user.name after reconcile = %q, %v; want the foreign key untouched", name, err)
	}
}

func addHelpers(t *testing.T, url string, values ...string) {
	t.Helper()
	for _, v := range values {
		if _, err := runGitConfig(t.Context(), "--add", "credential."+url+".helper", v); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}
}

func TestReconcileHelper_RewritesWhenTheBinaryMoved(t *testing.T) {
	isolateGit(t)
	cfgDir := t.TempDir()
	moved := mustHelperValue(t, "/new/marotte", cfgDir)
	addHelpers(t, "https://forge.test", "", "!gh auth git-credential", "", mustHelperValue(t, "/old place/marotte", cfgDir))

	if err := reconcileOne(t, "https://forge.test", moved, cfgDir); err != nil {
		t.Fatalf("reconcileHelper: %v", err)
	}
	if got, want := helperValuesFor(t, "https://forge.test"), []string{"", "!gh auth git-credential", "", moved}; !slices.Equal(got, want) {
		t.Errorf("after a relocation credential.https://forge.test.helper = %q, want %q", got, want)
	}
}

func TestReconcileHelper_DisconnectRemovesOnlyItsPair(t *testing.T) {
	isolateGit(t)
	cfgDir := t.TempDir()
	v := mustHelperValue(t, testHelperBin, cfgDir)
	for _, url := range []string{"https://forge.test", "https://other.test"} {
		addHelpers(t, url, "", "!gh auth git-credential", "", v)
	}

	if err := reconcileOne(t, "https://forge.test", "", cfgDir); err != nil {
		t.Fatalf("reconcileHelper(want empty): %v", err)
	}
	if got, want := helperValuesFor(t, "https://forge.test"), []string{"", "!gh auth git-credential"}; !slices.Equal(got, want) {
		t.Errorf("after disconnect credential.https://forge.test.helper = %q, want %q", got, want)
	}
	if got, want := helperValuesFor(t, "https://other.test"), []string{"", "!gh auth git-credential", "", v}; !slices.Equal(got, want) {
		t.Errorf("another origin's helpers = %q, want %q untouched", got, want)
	}
}

func TestReconcileHelper_WritesNothingWhenUnchanged(t *testing.T) {
	gitcfg := isolateGit(t)
	cfgDir := t.TempDir()
	v := mustHelperValue(t, testHelperBin, cfgDir)
	stat := func() os.FileInfo {
		t.Helper()
		if err := reconcileOne(t, "https://forge.test", v, cfgDir); err != nil {
			t.Fatalf("reconcileHelper: %v", err)
		}
		info, err := os.Stat(gitcfg)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	// git config replaces the file by rename on every write, so an unchanged inode is a write that did not happen.
	if before, after := stat(), stat(); !os.SameFile(before, after) {
		t.Error("reconcileHelper rewrote the git config although the helpers were already as wanted")
	}
}

func TestReconcileGit_HealsALostEntryAtLoadAndEachPass(t *testing.T) {
	r := checkManager(t, &whoSite{})
	want := []string{"", mustHelperValue(t, testHelperBin, r.dir)}
	for name, heal := range map[string]func(){
		"a Load": func() { r.m.Load(t.Context()) },
		"a pass": func() { NewKeeper(r.m).pass(t.Context()) },
	} {
		if _, err := runGitConfig(t.Context(), "--unset-all", "credential."+githubOrigin+".helper"); err != nil {
			t.Fatalf("Setup: remove the entry: %v", err)
		}
		heal()
		if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, want) {
			t.Errorf("credential.%s.helper after %s = %q, want %q restored", githubOrigin, name, got, want)
		}
	}
}

func TestReconcileGit_HelperFollowsUsableRows(t *testing.T) {
	gitcfg := isolateGit(t)
	const foreign = "!/usr/bin/gh auth git-credential"
	writeGitConfig(t, gitcfg, "[credential \""+githubOrigin+"\"]\n\thelper =\n\thelper = "+foreign+"\n")
	core := &whoSite{}
	r := managerWith(t, always(core), githubRecord())
	registered := []string{"", foreign, "", mustHelperValue(t, testHelperBin, r.dir)}
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, registered) {
		t.Fatalf("Setup: credential.%s.helper = %q, want %q", githubOrigin, got, registered)
	}

	core.answer(errForbidden)
	checkNow(t, r.m, ghID)
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, []string{"", foreign}) {
		t.Errorf("credential.%s.helper after a refusal = %q, want only the foreign pair", githubOrigin, got)
	}
	core.answer(nil)
	checkNow(t, r.m, ghID)
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, registered) {
		t.Errorf("credential.%s.helper after a revival = %q, want %q", githubOrigin, got, registered)
	}
}

// parkedOnGitMu reports whether a goroutine waits for gitMu inside reconcileGit.
func parkedOnGitMu() bool {
	return slices.ContainsFunc(testsupport.Goroutines(), func(g string) bool {
		return strings.Contains(g, "[sync.Mutex.Lock") && strings.Contains(g, ".(*Manager).reconcileGit(")
	})
}

// queuedReconcile starts reconcileGit on ctx while the test holds gitMu, and returns once it waits for the lock;
// release lets it run and waits for it.
func queuedReconcile(t *testing.T, ctx context.Context, m *Manager) (release func()) {
	t.Helper()
	m.gitMu.Lock()
	done := make(chan struct{})
	go func() {
		m.reconcileGit(ctx)
		close(done)
	}()
	release = sync.OnceFunc(func() {
		m.gitMu.Unlock()
		<-done
	})
	t.Cleanup(release)
	testsupport.Eventually(t, "the reconcile to wait for gitMu", parkedOnGitMu)
	return release
}

func TestReconcileGit_AQueuedReconcileReadsTheRowsItWaitedFor(t *testing.T) {
	m := checkManager(t, &whoSite{}).m
	release := queuedReconcile(t, t.Context(), m)

	added := specFor(KindGitea, "gitea.test")
	m.mu.Lock()
	c := *m.conns[ghID]
	c.spec, c.site = added, nil
	m.conns[added.ID] = &c
	m.mu.Unlock()
	release()

	want := []string{"", mustHelperValue(t, testHelperBin, m.configDir)}
	if got := helperValuesFor(t, added.webBase()); !slices.Equal(got, want) {
		t.Errorf("credential.%s.helper after a reconcile queued before the row was installed = %q, want %q",
			added.webBase(), got, want)
	}
}

func TestReconcileGit_AnEndedCallerLogsNoWarning(t *testing.T) {
	noWarning := func(t *testing.T, logs *capture.Recorder) {
		t.Helper()
		for _, r := range logs.Records() {
			if r.Level >= slog.LevelWarn {
				t.Errorf("a reconcile whose caller left logged %s %q, want no warning: git did not fail", r.Level, r.Message)
			}
		}
	}

	t.Run("cancelled while it waits for the lock", func(t *testing.T) {
		m := checkManager(t, &whoSite{}).m
		logs := capture.Default(t)
		ctx, cancel := context.WithCancel(t.Context())
		release := queuedReconcile(t, ctx, m)
		cancel()
		release()
		noWarning(t, logs)
	})

	t.Run("cancelled during the rewrite", func(t *testing.T) {
		m := checkManager(t, &whoSite{}).m
		if _, err := runGitConfig(t.Context(), "--unset-all", "credential."+githubOrigin+".helper"); err != nil {
			t.Fatalf("Setup: remove the entry: %v", err)
		}
		addHelpers(t, "https://stale.test", "", mustHelperValue(t, testHelperBin, m.configDir))
		logs := capture.Default(t)
		ctx, cancel := context.WithCancel(t.Context())
		m.executable = func() (string, error) {
			cancel()
			return testHelperBin, nil
		}
		m.reconcileGit(ctx)
		noWarning(t, logs)
	})
}

func TestRunGitConfig_AFailureCarriesNoGitOutput(t *testing.T) {
	isolateGit(t)
	const marker = "made-up-place"
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join("/proc", marker, ".gitconfig"))
	_, err := runGitConfig(t.Context(), "--add", "credential.https://forge.test.helper", "")
	if err == nil {
		t.Fatal("runGitConfig with an unwritable global config = nil, want a failure")
	}
	if strings.Contains(err.Error(), marker) || !strings.Contains(err.Error(), "exit status") {
		t.Errorf("runGitConfig error = %q, want git's exit status without its path-bearing output", err)
	}
}

// The user names are what each site takes for a token: GitHub x-access-token, GitLab oauth2, and Gitea the account's.
func TestGitHelper_AnswersTheAccountOfTheAddress(t *testing.T) {
	isolateGit(t)
	r := newRig(t, t.TempDir(), always(&fakeSite{}))
	for host, kind := range map[string]Kind{"github.test": KindGitHub, "gitlab.test": KindGitLab, "gitea.test": KindGitea} {
		s := specFor(kind, host)
		saveRow(t, r.m, s, staticCredential(&s, "carol", "made-up-"+host))
	}
	loadConnected(t, r.m)
	answerGit(t, r.m)

	for host, want := range map[string]string{
		"github.test": "username=x-access-token\npassword=made-up-github.test\n",
		"gitlab.test": "username=oauth2\npassword=made-up-gitlab.test\n",
		"gitea.test":  "username=carol\npassword=made-up-gitea.test\n",
		"other.test":  "",
	} {
		code, out, diag := askHelper(t, r.dir, "get", question(host, ""))
		if code != 0 || out != want || diag != "" {
			t.Errorf("get %s = %d, out %q, diag %q; want 0, %q, no diag", host, code, out, diag, want)
		}
	}
	for _, q := range []string{"protocol=http\nhost=github.test\n\n", "protocol=https\nhost=github.test:8443\n\n"} {
		if _, out, _ := askHelper(t, r.dir, "get", q); out != "" {
			t.Errorf("get %q = %q, want nothing: another scheme or port is another address", q, out)
		}
	}
}

func TestGitHelper_StoreAndEraseChangeNothing(t *testing.T) {
	m := checkManager(t, &fakeSite{}).m
	answerGit(t, m)
	for _, action := range []string{"store", "erase"} {
		if code, out, diag := askHelper(t, m.configDir, action, "protocol=https\nhost=github.com\nusername=x-access-token\npassword=other\n\n"); code != 0 || out != "" || diag != "" {
			t.Errorf("%s = %d, out %q, diag %q; want 0 and nothing", action, code, out, diag)
		}
	}
	if _, out, _ := askHelper(t, m.configDir, "get", question("github.com", "")); !strings.Contains(out, "password="+testToken) {
		t.Errorf("get after store and erase = %q; want the connection's own token still answered", out)
	}
}

// git asks for an address and not for an account, so a new account at an address takes the place of the old one there,
// and a token of the kind of site beside it is never given for it.
func TestGitHelper_ANewAccountAtTheAddressAnswersFromThenOn(t *testing.T) {
	h := newHarness(t)
	f := h.net.gitea(t, "git.test", forgeapi.ProductGitea)
	h.signedIn(t, KindGitea, "git.test", "made-up-alice", "")
	answerGit(t, h.m)
	if _, out, _ := askHelper(t, h.dir, "get", question("git.test", "")); out != "username=alice\npassword=made-up-alice\n" {
		t.Fatalf("get as alice = %q", out)
	}
	f.SetUser(&giteaUser)
	h.signedIn(t, KindGitea, "git.test", "made-up-carol", "")
	if _, out, _ := askHelper(t, h.dir, "get", question("git.test", "")); out != "username=carol\npassword=made-up-carol\n" {
		t.Errorf("get after carol signed in at the same address = %q, want hers", out)
	}
}

// A row below a path belongs to that path alone: another repository of the host gets nothing, and a wider account there
// never answers for it.
func TestGitHelper_ASiteBelowAPath(t *testing.T) {
	isolateGit(t)
	r := newRig(t, t.TempDir(), always(&fakeSite{}))
	wide, below := specFor(KindGitea, "git.test"), specFor(KindGitLab, "git.test")
	below.WebBaseURL = "https://git.test/lab"
	saveRow(t, r.m, wide, staticCredential(&wide, "carol", "made-up-wide"))
	saveRow(t, r.m, below, staticCredential(&below, "dave", "made-up-below"))
	loadConnected(t, r.m)
	answerGit(t, r.m)
	ask := func(path string) string {
		_, out, _ := askHelper(t, r.dir, "get", question("git.test", path))
		return out
	}

	if out := ask("lab/group/app.git"); out != "username=oauth2\npassword=made-up-below\n" {
		t.Errorf("get below the path = %q, want the account below it", out)
	}
	if out := ask("alice/app.git"); out != "username=carol\npassword=made-up-wide\n" {
		t.Errorf("get beside the path = %q, want the account of the host", out)
	}

	dropCredential(t, r.m, below.ID)
	if out := ask("lab/group/app.git"); strings.Contains(out, "password=") {
		t.Errorf("get below the path of an account to reconnect = %q, want no token: the wider account's is not its", out)
	}
}

// The site has refused the token, so git gets none and asks the person's next helper: no quit in the answer.
func TestGitHelper_AnAccountThatCannotBeUsedPassesGitOn(t *testing.T) {
	for name, answer := range map[string]error{"the site refuses the token": errUnauthorized, "the site refuses the account": errForbidden} {
		t.Run(name, func(t *testing.T) {
			core := &whoSite{}
			m := checkManager(t, core).m
			answerGit(t, m)
			if _, out, _ := askHelper(t, m.configDir, "get", question("github.com", "")); !strings.Contains(out, "password="+testToken) {
				t.Fatalf("Setup: get = %q", out)
			}
			core.answer(answer)
			checkNow(t, m, ghID)
			code, out, diag := askHelper(t, m.configDir, "get", question("github.com", ""))
			if code != 0 || strings.Contains(out, "password") || strings.Contains(out, "quit") {
				t.Errorf("get = %d %q, want no token and no quit", code, out)
			}
			if strings.Count(diag, "\n") != 1 || strings.Contains(diag, testToken) {
				t.Errorf("the person reads %q, want one line that says why", diag)
			}
		})
	}
}

// Before the first check nothing has opened the account's client, and git asks at once after a start.
func TestGitHelper_AnswersBeforeTheFirstCheck(t *testing.T) {
	isolateGit(t)
	r := newRig(t, t.TempDir(), always(&fakeSite{}))
	seed(t, r.m, "bob", githubRecord())
	r.m.Load(t.Context())
	if out := gitAnswer(t, r.m, "github.com"); !strings.Contains(out, "password="+testToken) {
		t.Errorf("get right after a start = %q, want the token", out)
	}
}

// While no row can be read nobody knows whose an address is, so git hears nothing rather than a wrong token.
func TestGitHelper_UnreadableRowsAnswerNothing(t *testing.T) {
	m := checkManager(t, &fakeSite{}).m
	defer breakStore(t, m)()
	if out := gitAnswer(t, m, "github.com"); strings.Contains(out, "password") {
		t.Errorf("get = %q, want no token", out)
	}
}

func TestRunCredentialHelper_MarotteNotRunning(t *testing.T) {
	dir := t.TempDir()
	code, out, diag := askHelper(t, dir, "get", question("github.com", ""))
	if code != 0 || out != "" {
		t.Errorf("the helper with no marotte = %d, out %q; want 0 and nothing, so that git goes on", code, out)
	}
	if strings.Count(diag, "\n") != 1 || !strings.Contains(diag, "marotte did not answer (it is not running, or its socket is missing)") || strings.Contains(diag, dir) {
		t.Errorf("the person reads %q, want one line that it is not running, without the folder's name", diag)
	}
}

func TestRunCredentialHelper_AWrongCallIsRefusedWithoutItsWords(t *testing.T) {
	const marker = "made-up-word"
	for name, args := range map[string][]string{
		"an unknown flag": {"--" + marker, "get"},
		"no socket":       {"--config-dir", marker, "get"},
		"no action":       {"--config-dir", marker, "--socket", marker},
	} {
		var out, diag bytes.Buffer
		code := RunCredentialHelper(t.Context(), args, strings.NewReader(""), &out, &diag)
		if code != 2 || !strings.Contains(diag.String(), "usage:") || strings.Contains(diag.String(), marker) {
			t.Errorf("%s = %d, diag %q; want 2 and the usage line alone", name, code, diag.String())
		}
	}
}

// Only the owner's socket says who asks; the same route on any other listener gives nothing.
func TestRegisterGit_OnlyOverTheOwnersSocket(t *testing.T) {
	m := checkManager(t, &fakeSite{}).m
	mux := http.NewServeMux()
	m.RegisterGit(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/git-credential/get", strings.NewReader(question("github.com", ""))))
	if rec.Code != http.StatusForbidden || rec.Body.Len() != 0 {
		t.Errorf("a question over TCP = %d %q, want 403 and nothing", rec.Code, rec.Body)
	}
}

// git asks while a token is due: it hears the new one, and the row has it for the next start.
func TestGitHelper_RenewsATokenThatIsDue(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth()
	seedRotating(t, h.m, time.Minute)
	h.m.Load(t.Context())

	if out := gitAnswer(t, h.m, "github.com"); !strings.Contains(out, "password=ghu_made-up-2\n") {
		t.Errorf("get with a due token = %q, want the renewed one", out)
	}
	if n := len(o.requests("/login/oauth/access_token")); n != 1 {
		t.Errorf("the site was asked for %d renewals, want 1", n)
	}
	if got := storedCredential(t, h.m, ghID); got.Token.Reveal() != "ghu_made-up-2" || got.RefreshToken.Reveal() != "ghr_made-up-2" {
		t.Error("the renewed pair is not saved")
	}
}

// rotatingCredential is a sign-in by code whose token ends in expiresIn.
func rotatingCredential(expiresIn time.Duration) creds.Record {
	now := time.Now().Truncate(time.Second)
	return creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_made-up-1"), Issued: now.Add(-8 * time.Hour),
		Expiry: now.Add(expiresIn), RefreshToken: masked.NewSecret("ghr_made-up-1"), RefreshExpiry: now.Add(30 * 24 * time.Hour),
		ClientID: githubOAuthClientID, Account: "alice", AccountID: 7,
	}
}

func seedRotating(t *testing.T, m *Manager, expiresIn time.Duration) {
	t.Helper()
	saveRow(t, m, githubRecord(), rotatingCredential(expiresIn))
}
