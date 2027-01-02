package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/composition"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport/testchild"
)

// The command store describes the store a second time, so what the server saves can be what the command refuses to bring
// back. A person's way through it, over the built program.
func TestStoreCommand_BringsBackWhatTheServerSaved(t *testing.T) {
	for name, whole := range map[string]bool{"both files": true, "the settings alone": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProgram(t)
			p.serve(t, func(url string) { setDays(t, url, 30) })
			p.store(t, "backup")
			before := ""
			p.serve(t, func(url string) {
				setDays(t, url, 60)
				before = pushKey(t, url)
			})
			var names []string
			for line := range strings.Lines(p.store(t, "backups")) {
				name, rest, _ := strings.Cut(line, " ")
				if strings.HasSuffix(strings.TrimSpace(rest), "by_hand") && (whole || !strings.HasPrefix(name, "marotte-chats-")) {
					names = append(names, name)
				}
			}
			p.store(t, append([]string{"restore"}, names...)...)
			p.serve(t, func(url string) {
				if days, key := getDays(t, url), pushKey(t, url); days != 30 || key == before {
					t.Errorf("after the restore: %d days, the secret of before %v; want 30 and a new one", days, key == before)
				}
			})
			p.store(t, "back")
			p.serve(t, func(url string) {
				if days, key := getDays(t, url), pushKey(t, url); days != 60 || key != before {
					t.Errorf("after store back: %d days, the secret of before %v; want 60 and it", days, key == before)
				}
			})
		})
	}
}

// The data is gone and a backup is left. marotte says so at every start, and both ways on work: with nothing, for which it
// starts again by itself, and with the backup.
func TestLostStore_SaysSoUntilAPersonHasChosen(t *testing.T) {
	lost := func(t *testing.T) (*program, int) {
		t.Helper()
		p := newProgram(t)
		p.serve(t, func(url string) { setDays(t, url, 30) })
		p.store(t, "backup")
		before := p.count(t)
		if err := os.RemoveAll(filepath.Join(p.config, store.DirName)); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			p.serve(t, func(url string) {
				if why := unhealthy(t, url); !strings.Contains(why, "store_lost") {
					t.Errorf("/healthz = %s, want store_lost", why)
				}
				if code := post(t, url+"/api/command", `{"type":"create_chat"}`); code < 400 {
					t.Errorf("a new chat = %d, want it refused", code)
				}
			})
		}
		return p, before
	}
	t.Run("with nothing", func(t *testing.T) {
		t.Parallel()
		p, _ := lost(t)
		p.serve(t, func(url string) {
			if code := post(t, url+"/api/store/start-fresh", ""); code != http.StatusNoContent {
				t.Fatalf("start fresh = %d", code)
			}
			for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				if strings.Contains(unhealthy(t, url), `"status":"ok"`) {
					break
				}
				if time.Now().After(end) {
					t.Fatal("marotte does not start again")
				}
			}
			if days := getDays(t, url); days != 7 {
				t.Errorf("%d days after the fresh start, want the 7 of the start", days)
			}
			if code := post(t, url+"/api/command", `{"type":"create_chat"}`); code != http.StatusOK {
				t.Errorf("a new chat = %d", code)
			}
			if code := post(t, url+"/api/store/start-fresh", ""); code != http.StatusConflict {
				t.Errorf("start fresh over data = %d, want 409", code)
			}
		})
	})
	t.Run("from the backup of one alone", func(t *testing.T) {
		t.Parallel()
		p, _ := lost(t)
		for line := range strings.Lines(p.store(t, "backups")) {
			if name, _, _ := strings.Cut(line, " "); strings.HasPrefix(name, "marotte-chats-") {
				p.store(t, "restore", name)
				break
			}
		}
		p.serve(t, func(url string) {
			if days, why := getDays(t, url), unhealthy(t, url); days != 7 || strings.Contains(why, "store_lost") {
				t.Errorf("%d days, /healthz %s; want settings that start empty and no loss", days, why)
			}
		})
	})
	t.Run("from the backup", func(t *testing.T) {
		t.Parallel()
		p, before := lost(t)
		var names []string
		for line := range strings.Lines(p.store(t, "backups")) {
			if name, _, _ := strings.Cut(line, " "); strings.HasSuffix(strings.TrimSpace(line), "by_hand") {
				names = append(names, name)
			}
		}
		if len(names) != 2 || p.count(t) != before {
			t.Errorf("the backups by hand are %q, %d in all; want two, and the %d from before the loss", names, p.count(t), before)
		}
		p.store(t, append([]string{"restore"}, names...)...)
		p.serve(t, func(url string) {
			if days, why := getDays(t, url), unhealthy(t, url); days != 30 || strings.Contains(why, "store_lost") {
				t.Errorf("%d days, /healthz %s; want the 30 of the backup and no loss", days, why)
			}
		})
	})
}

// count is how many backups there are.
func (p *program) count(t *testing.T) int {
	t.Helper()
	return strings.Count(p.store(t, "backups"), ".db ")
}

func post(t *testing.T, url, body string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin") // as marotte's page
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

// unhealthy is what /healthz says, "" when nobody answers.
func unhealthy(t *testing.T, url string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/healthz", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = res.Body.Close() }()
	said, _ := io.ReadAll(res.Body)
	return string(said)
}

// The manual's way to the settings of another marotte: its backup of them alone.
func TestStoreCommand_TakesTheSettingsToAnotherMarotte(t *testing.T) {
	from, to := newProgram(t), newProgram(t)
	from.serve(t, func(url string) { setDays(t, url, 30) })
	name, _, _ := strings.Cut(slices.Collect(strings.Lines(from.store(t, "backup")))[1], " ")
	to.serve(t, func(url string) { setDays(t, url, 60) })
	if err := os.CopyFS(filepath.Join(to.config, "from"), os.DirFS(filepath.Join(from.config, "backups"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(to.config, "from", name), filepath.Join(to.config, "backups", name)); err != nil {
		t.Fatal(err)
	}
	if said := to.store(t, "restore", name); !strings.Contains(said, `"chat_retention_days":30`) {
		t.Errorf("restore says %s, want it to end with the settings that count", said)
	}
	to.serve(t, func(url string) {
		if days := getDays(t, url); days != 30 {
			t.Errorf("%d days, want the 30 of the other marotte", days)
		}
	})
	to.store(t, "back")
	to.serve(t, func(url string) {
		if days := getDays(t, url); days != 60 {
			t.Errorf("%d days after store back, want its own 60", days)
		}
	})
}

// program is the built program on folders of its own.
type program struct {
	self, config string
	env          []string
}

func newProgram(t *testing.T) *program {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	// Nothing of a marotte whose shell runs this test.
	env := slices.DeleteFunc(testchild.Env(), func(v string) bool {
		return strings.HasPrefix(v, "MAROTTE_") || strings.HasPrefix(v, "KIRO_") || strings.HasPrefix(v, "ADMIN_SOCKET=")
	})
	// Without a kiro-cli on the PATH.
	env = append(env, "LISTEN_ADDR="+free.Addr().String(), "PATH=/usr/bin:/bin")
	for name, dir := range map[string]string{"KIRO_CONFIG_DIR": "config", "KIRO_WORK_DIR": "work", "HOME": "home", "KIRO_HOME": "home/.kiro"} {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		env = append(env, name+"="+path)
	}
	return &program{self: self, env: env, config: filepath.Join(root, "config")}
}

func (p *program) store(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), p.self, append([]string{composition.StoreCommand}, args...)...)
	cmd.Env = p.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("store %v: %v: %s", args, err, out)
	}
	return string(out)
}

// serve runs the server for as long as do takes.
func (p *program) serve(t *testing.T, do func(url string)) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), p.self)
	cmd.Env = append(slices.Clone(p.env), serveVar+"=1")
	log, err := cmd.StdoutPipe()
	cmd.Stderr = cmd.Stdout
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }() // do can end the test
	var said strings.Builder
	url := ""
	for lines := bufio.NewScanner(log); url == "" && lines.Scan(); {
		fmt.Fprintln(&said, lines.Text())
		if _, at, found := strings.Cut(lines.Text(), "addr=127.0.0.1:"); found {
			port, _, _ := strings.Cut(at, " ")
			url = "http://127.0.0.1:" + port
		}
	}
	go func() { _, _ = io.Copy(io.Discard, log) }()
	if url != "" {
		do(url)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil || url == "" {
		t.Fatalf("the server: %v\n%s", err, said.String())
	}
}

func setDays(t *testing.T, url string, days int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, url+"/api/settings", strings.NewReader(fmt.Sprintf(`{"chat_retention_days": %d}`, days)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("PATCH = %d", res.StatusCode)
	}
}

func getDays(t *testing.T, url string) int {
	t.Helper()
	var s struct {
		Days int `json:"chat_retention_days"`
	}
	getJSON(t, url+"/api/settings", &s)
	return s.Days
}

// pushKey names the key pair for notifications, whose private half is sealed.
func pushKey(t *testing.T, url string) string {
	t.Helper()
	var s struct{ PublicKey string }
	getJSON(t, url+"/api/push/vapid-key", &s)
	return s.PublicKey
}

func getJSON(t *testing.T, url string, to any) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if err := json.NewDecoder(res.Body).Decode(to); err != nil {
		t.Fatalf("GET %s = %d: %v", url, res.StatusCode, err)
	}
}
