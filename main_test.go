package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/marotte/internal/composition"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport/testchild"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/web-terminal-engine/v6/osc52copy"
)

// serveVar has a test's child run as the server, which takes no argument.
const serveVar = "MAROTTE_TEST_SERVE"

// TestMain runs runMain when invoked with a command, as git, Docker and a person do, or as kiro-cli's clipboard tool, so
// the tests drive the real argv dispatch.
func TestMain(m *testing.M) {
	if os.Getenv(serveVar) != "" || slices.Contains(osc52copy.Names(), filepath.Base(os.Args[0])) ||
		len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(runMain())
	}
	os.Exit(testhome.Main(m))
}

// A second marotte on the same folders is what "marotte backup" must not start.
func TestAnUnknownCommandStartsNothing(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const word = "backup-of-a-secret"
	cmd := exec.CommandContext(t.Context(), self, word)
	cmd.Env = testchild.Env()
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	exit, _ := errors.AsType[*exec.ExitError](cmd.Run())
	if exit == nil || exit.ExitCode() != 2 || out.Len() != 0 {
		t.Errorf("exit %v, stdout %q, want exit 2 and nothing else", exit, out.String())
	}
	if text := diag.String(); !strings.Contains(text, composition.StoreCommand) || strings.Contains(text, word) || strings.Count(text, "\n") != 1 {
		t.Errorf("stderr %q, want one line that names the commands and not the word", text)
	}
}

// runHelper runs the built binary as git runs its credential helper of the marotte over cfgDir that listens at socket,
// with git's question about host.
func runHelper(t *testing.T, cfgDir, socket, host string) (stdout, stderr string, err error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, forges.HelperCommand, "--socket", socket, "get")
	cmd.Env = testchild.Env("MAROTTE_BUNDLED_TOOLS=" + filepath.Join(cfgDir, "absent.json"))
	cmd.Stdin = strings.NewReader("protocol=http\nhost=" + host + "\n\n")
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	err = cmd.Run()
	return out.String(), diag.String(), err
}

// signedInMarotte serves git's questions at socket as the running marotte over cfgDir does, with an account at a made-up
// GitHub, and answers that site's host.
func signedInMarotte(t *testing.T, cfgDir, socket string) (host string) {
	t.Helper()
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-GitHub-Request-Id", "1")
		switch r.URL.Path {
		case "/api/v3/user":
			_, _ = io.WriteString(w, `{"login":"alice","id":1,"type":"User"}`)
		case "/api/v3/user/orgs":
			_, _ = io.WriteString(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(site.Close)
	db, err := store.Open(t.Context(), cfgDir, "test", forges.Part)
	if err != nil {
		t.Fatalf("Setup: open the store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	m := forges.NewManager(cfgDir, socket, db.Setup(), db.Keys(), func(context.Context, forges.Change) {})
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.Load(t.Context())

	host = strings.TrimPrefix(site.URL, "http://")
	page := http.NewServeMux()
	forges.NewHTTPHandler(m).RegisterRoutes(page)
	rec := httptest.NewRecorder()
	page.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/forges/login", strings.NewReader(
		`{"kind":"github","host":"`+host+`","web_base_url":"`+site.URL+`","token":"made-up-token","plaintext_http":true,"private_addresses":true}`,
	)))
	if rec.Code != http.StatusOK {
		t.Fatalf("Setup: sign in = %d %s", rec.Code, rec.Body)
	}

	ln, err := ownersock.Listen(ownersock.Config{Path: socket})
	if err != nil {
		t.Fatalf("Setup: listen: %v", err)
	}
	admin := http.NewServeMux()
	m.RegisterGit(admin)
	srv := &http.Server{Handler: admin, ConnContext: ownersock.ConnContext, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return host
}

// Git shows a helper's stderr to the person, so the helper says nothing there but why it has no answer, and goes out with
// 0 all the same: git then asks its next helper or the person.
func TestRunMain_HelperAsksTheRunningMarotte(t *testing.T) {
	dir, err := os.MkdirTemp("", "sock") // a test's own folder can be too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "admin", "admin.sock")
	cfgDir := t.TempDir()

	t.Run("no marotte runs", func(t *testing.T) {
		stdout, stderr, err := runHelper(t, cfgDir, socket, "forge.test")
		if err != nil || stdout != "" {
			t.Errorf("the helper = %v, stdout %q; want exit 0 and nothing", err, stdout)
		}
		if !strings.HasPrefix(stderr, "marotte git credential helper: marotte did not answer (") || strings.Count(stderr, "\n") != 1 ||
			strings.Contains(stderr, dir) {
			t.Errorf("stderr = %q, want one sentence that marotte did not answer, without the socket's path", stderr)
		}
	})

	host := signedInMarotte(t, cfgDir, socket)
	t.Run("an account of the asked site", func(t *testing.T) {
		stdout, stderr, err := runHelper(t, cfgDir, socket, host)
		if err != nil || stderr != "" {
			t.Errorf("the helper = %v, stderr %q; want exit 0 and nothing with the bundled-tools file absent", err, stderr)
		}
		if !strings.Contains(stdout, "\npassword=made-up-token\n") || !strings.HasPrefix(stdout, "username=") {
			t.Errorf("stdout = %q, want a user name and the account's token", stdout)
		}
	})
	t.Run("another site", func(t *testing.T) {
		stdout, stderr, err := runHelper(t, cfgDir, socket, "forge.test")
		if err != nil || stderr != "" || stdout != "" {
			t.Errorf("the helper = %v, stdout %q, stderr %q; want exit 0 and nothing", err, stdout, stderr)
		}
	})
}

// A running server holds the instance lock on its folders, so a healthcheck that took it, or did
// any other boot work, would be refused or would write into them.
func TestRunMain_HealthBranchProbesWhileTheServerHoldsItsFolders(t *testing.T) {
	cfgDir, home := t.TempDir(), t.TempDir()
	held, err := os.Open(cfgDir)
	if err != nil {
		t.Fatalf("Setup: open config dir: %v", err)
	}
	t.Cleanup(func() { _ = held.Close() })
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("Setup: lock config dir as a running server does: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, composition.HealthCommand)
	cmd.Env = testchild.Env(
		"LISTEN_ADDR="+srv.Listener.Addr().String(),
		"KIRO_CONFIG_DIR="+cfgDir,
		"MAROTTE_TOOLS_DIR="+filepath.Join(home, "tools"),
		"HOME="+home,
		"KIRO_HOME="+filepath.Join(home, ".kiro"),
		"MAROTTE_BUNDLED_TOOLS="+filepath.Join(home, "absent.json"),
	)
	var diag bytes.Buffer
	cmd.Stderr = &diag
	if err := cmd.Run(); err != nil {
		t.Errorf("marotte %s against a healthy server exited with %v; stderr %q", composition.HealthCommand, err, diag.String())
	}
	for _, dir := range []string{cfgDir, home} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		if len(entries) != 0 {
			t.Errorf("marotte %s wrote into %s: %v, want nothing", composition.HealthCommand, dir, entries)
		}
	}
}
