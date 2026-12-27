package steering

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Unset names answer (_, false), so a test can pin absence as well as presence.
func fakeEnv(t *testing.T, env map[string]string) {
	t.Helper()
	prev := lookupEnv
	lookupEnv = func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
	t.Cleanup(func() { lookupEnv = prev })
}

func TestWriteRuntime_PrintsTheLiveEnv(t *testing.T) {
	fakeEnv(t, map[string]string{
		"HOME":      "/h",
		"KIRO_HOME": "/h/.kiro",
		"PATH":      "/t/bin:/t/go/bin:/a",
		"GOPATH":    "/g",
		"GOBIN":     "/g/bin",
		"LANG":      "C.UTF-8",

		"MAROTTE_LOGIN_PATH": "/t/bin:/t/go/bin:/a",
	})
	var b strings.Builder
	writeRuntime(&b, "/cfg", "/t", "")
	out := b.String()

	for _, want := range []string{
		"## Container runtime",
		"`HOME=/h`",
		"`KIRO_HOME=/h/.kiro`",
		"`PATH=/t/bin:/t/go/bin:/a`: `/t/bin` is the tools engine's single bin dir",
		"`GOPATH=/g`, `GOBIN=/g/bin`, `LANG=C.UTF-8`",
		"`/cfg` is the persistent volume",
		"`/t` is the tools engine's tree",
		"`/t/bin` is the tools engine's single bin dir",
		"`/t/bin/<tool>`",
		"Pin `HOME=/h` on any command",
		"Every login shell this server starts, the browser Shell panel's `bash --login` and agent shells included, " +
			"sources `/etc/profile.d/10-marotte-path.sh`, which restores this start's PATH, so an installed tool resolves by bare name there too",
		"a login shell started outside it (`docker exec`) gets the image's PATH instead",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeRuntime output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "TZ=") {
		t.Errorf("writeRuntime printed TZ, which was unset:\n%s", out)
	}
	if strings.Contains(out, "/cfg/tools") || strings.Contains(out, "/cfg/home") {
		t.Errorf("writeRuntime derived a path from the config dir instead of the tools dir or HOME:\n%s", out)
	}
	if strings.Contains(out, "(= HOME)") {
		t.Errorf("writeRuntime lists HOME on the config volume, but HOME=/h lies outside /cfg:\n%s", out)
	}
}

func TestWriteRuntime_GoBinIsGopathBinOnlyWhenGopathIsTheToolsGo(t *testing.T) {
	for _, tc := range []struct {
		name, gopath string
		want         bool
	}{{"the tools go", "/t/go", true}, {"elsewhere", "/g", false}} {
		t.Run(tc.name, func(t *testing.T) {
			fakeEnv(t, map[string]string{"PATH": "/t/bin:/t/go/bin:/a", "GOPATH": tc.gopath})
			var b strings.Builder
			writeRuntime(&b, "/cfg", "/t", "")
			if got := strings.Contains(b.String(), "`/t/go/bin` is `$GOPATH/bin`"); got != tc.want {
				t.Errorf("GOPATH=%s: claims /t/go/bin is $GOPATH/bin = %v, want %v:\n%s", tc.gopath, got, tc.want, b.String())
			}
		})
	}
}

// A server started without the image's entrypoint can run with the tools bin off PATH, so the doc
// must not promise bare names.
func TestWriteRuntime_ToolsBinOffPathSendsUsersToTheAbsolutePath(t *testing.T) {
	fakeEnv(t, map[string]string{"HOME": "/h", "PATH": "/usr/bin:/bin", "MAROTTE_LOGIN_PATH": "/usr/bin:/bin"})
	var b strings.Builder
	writeRuntime(&b, "/cfg", "/srv/t", "")
	out := b.String()
	for _, want := range []string{
		"the tools engine's single bin dir `/srv/t/bin` is not on it",
		"runs an installed tool by its absolute path (`/srv/t/bin/<tool>`). Pin `HOME=/h`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeRuntime output missing %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"resolves by bare name", "is the tools engine's single bin dir", "as the image exports it", "/etc/profile"} {
		if strings.Contains(out, bad) {
			t.Errorf("writeRuntime says %q with the tools bin off PATH:\n%s", bad, out)
		}
	}
}

// The drop-in restores MAROTTE_LOGIN_PATH, so a login shell searches the server's PATH only when
// that variable holds it, which a server started without the entrypoint lacks.
func TestWriteRuntime_LoginShellsWithoutTheServersPathGetTheAbsolutePath(t *testing.T) {
	for name, loginPath := range map[string]*string{"unset": nil, "empty": new(""), "another PATH": new("/usr/bin:/bin")} {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{"HOME": "/h", "PATH": "/t/bin:/usr/bin:/bin"}
			if loginPath != nil {
				env["MAROTTE_LOGIN_PATH"] = *loginPath
			}
			fakeEnv(t, env)
			var b strings.Builder
			writeRuntime(&b, "/cfg", "/t", "")
			out := b.String()
			want := "may not search `/t/bin`: `/etc/profile.d/10-marotte-path.sh` restores PATH after Debian's " +
				"`/etc/profile` assigns it from `MAROTTE_LOGIN_PATH`, which does not hold this server's PATH (the " +
				"entrypoint sets it, so the server started without it). There a user runs an installed tool by its " +
				"absolute path (`/t/bin/<tool>`). Pin `HOME=/h`"
			if !strings.Contains(out, want) {
				t.Errorf("writeRuntime output missing %q:\n%s", want, out)
			}
			if strings.Contains(out, "resolves by bare name") {
				t.Errorf("writeRuntime promises bare names without the server's PATH in MAROTTE_LOGIN_PATH:\n%s", out)
			}
		})
	}
}

// With no usable tools dir the tools engine is off, so the doc names no tools folder.
func TestWriteRuntime_NoToolsDirNamesNoToolsFolder(t *testing.T) {
	fakeEnv(t, map[string]string{"HOME": "/h", "PATH": "/usr/bin:/bin", "GOPATH": "/go"})
	var b strings.Builder
	writeRuntime(&b, "/cfg", "", "")
	out := b.String()
	for _, want := range []string{
		"- `PATH=/usr/bin:/bin`: `$HOME/.local/bin` is the per-user bin dir",
		"- The tools engine is off, so it installs nothing. Pin `HOME=/h`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeRuntime output missing %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"/bin/<tool>", "single bin dir", "tools engine's tree", "`/bin", "`/go/bin"} {
		if strings.Contains(out, bad) {
			t.Errorf("writeRuntime says %q with no tools dir:\n%s", bad, out)
		}
	}
}

func TestWriteRuntime_HomeInsideTheConfigDirIsListedOnTheVolume(t *testing.T) {
	fakeEnv(t, map[string]string{"HOME": "/cfg/home"})
	var b strings.Builder
	writeRuntime(&b, "/cfg", "/cfg/tools", "")
	out := b.String()
	if !strings.Contains(out, "`home/` (= HOME)") {
		t.Errorf("writeRuntime does not list HOME=/cfg/home on the /cfg volume:\n%s", out)
	}
	if !strings.Contains(out, "Pin `HOME=/cfg/home` on any command") {
		t.Errorf("writeRuntime does not pin the live HOME:\n%s", out)
	}
}

func TestWriteRuntime_UnsetHomeIsNeitherListedNorPinned(t *testing.T) {
	fakeEnv(t, map[string]string{})
	var b strings.Builder
	writeRuntime(&b, "/cfg", "/cfg/tools", "")
	out := b.String()
	if strings.Contains(out, "HOME") {
		t.Errorf("writeRuntime names HOME, which was unset:\n%s", out)
	}
	if !strings.Contains(out, "path (`/cfg/tools/bin/<tool>`)\n") {
		t.Errorf("writeRuntime does not end the drop-in hint at the absolute path:\n%s", out)
	}
}

// A value carrying a backtick would close the code span it is quoted in, so
// the variable is dropped rather than rendered.
func TestWriteRuntime_NamesTheRuntimeDirAndItsRule(t *testing.T) {
	const rule = "every kiro-cli start deletes every other version's folder that no running kiro-cli holds"
	for _, tc := range []struct {
		name   string
		env    map[string]string
		want   []string
		forbid []string
	}{
		{
			name: "set",
			env:  map[string]string{"HOME": "/h", "KIRO_RUNTIME_DIR": "/h/.cache/kiro-cli-runtime"},
			want: []string{"`KIRO_RUNTIME_DIR=/h/.cache/kiro-cli-runtime` holds kiro-cli's unpacked runtime", rule},
		},
		{
			name:   "unset",
			env:    map[string]string{"HOME": "/h"},
			want:   []string{"`/h/.local/share/kiro-cli/runtime` holds kiro-cli's unpacked runtime", rule},
			forbid: []string{"KIRO_RUNTIME_DIR"},
		},
		{
			name:   "XDG_DATA_HOME",
			env:    map[string]string{"HOME": "/h", "XDG_DATA_HOME": "/xdg"},
			want:   []string{"`/xdg/kiro-cli/runtime` holds kiro-cli's unpacked runtime"},
			forbid: []string{"/h/.local/share"},
		},
		{
			name:   "relative, which kiro-cli ignores",
			env:    map[string]string{"HOME": "/h", "KIRO_RUNTIME_DIR": "ghp_s3cr3t"},
			want:   []string{"`/h/.local/share/kiro-cli/runtime` holds kiro-cli's unpacked runtime", rule},
			forbid: []string{"s3cr3t", "KIRO_RUNTIME_DIR"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeEnv(t, tc.env)
			var b strings.Builder
			writeRuntime(&b, "/cfg", "/cfg/tools", kiroBinary(t, t.TempDir()))
			out := b.String()
			line := runtimeLine(out)
			for _, want := range tc.want {
				if !strings.Contains(line, want) {
					t.Errorf("runtime line %q missing %q", line, want)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(out, bad) {
					t.Errorf("writeRuntime output names %q:\n%s", bad, out)
				}
			}
			for _, bad := range []string{"deletes the live engine's runtime", "unset"} {
				if strings.Contains(line, bad) {
					t.Errorf("runtime line %q says %q", line, bad)
				}
			}
		})
	}
	// kiro-cli picks lib/kiro-cli beside its bin/ when that is a folder.
	t.Run("lib beside the binary", func(t *testing.T) {
		fakeEnv(t, map[string]string{"HOME": "/h"})
		prefix := t.TempDir()
		lib := filepath.Join(prefix, "lib", "kiro-cli")
		if err := os.MkdirAll(lib, 0o755); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		writeRuntime(&b, "/cfg", "/cfg/tools", kiroBinary(t, prefix))
		if line := runtimeLine(b.String()); !strings.Contains(line, "`"+lib+"` holds kiro-cli's unpacked runtime") {
			t.Errorf("runtime line %q does not name %s", line, lib)
		}
	})
	// The root depends on the binary, so no active kiro-cli names none.
	t.Run("no active kiro-cli", func(t *testing.T) {
		fakeEnv(t, map[string]string{"HOME": "/h"})
		var b strings.Builder
		writeRuntime(&b, "/cfg", "/cfg/tools", "")
		if out := b.String(); strings.Contains(out, "unpacked runtime") {
			t.Errorf("writeRuntime named a runtime root with no active kiro-cli:\n%s", out)
		}
	})
	// A root that would close its code span drops the line, as envSpan drops such a variable.
	t.Run("a root with a backtick", func(t *testing.T) {
		fakeEnv(t, map[string]string{"HOME": "/h", "XDG_DATA_HOME": "/x`y"})
		var b strings.Builder
		writeRuntime(&b, "/cfg", "/cfg/tools", kiroBinary(t, t.TempDir()))
		if out := b.String(); strings.Contains(out, "unpacked runtime") || strings.Contains(out, "/x`y") {
			t.Errorf("writeRuntime rendered a runtime root holding a backtick:\n%s", out)
		}
	})
}

// kiroBinary writes an empty kiro-cli at prefix/bin/kiro-cli and returns its path.
func kiroBinary(t *testing.T, prefix string) string {
	t.Helper()
	bin := filepath.Join(prefix, "bin", "kiro-cli")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// runtimeLine is out's line naming kiro-cli's unpacked runtime, or "".
func runtimeLine(out string) string {
	for line := range strings.Lines(out) {
		if strings.Contains(line, "kiro-cli's unpacked runtime") {
			return line
		}
	}
	return ""
}

func TestWriteRuntime_BacktickInValueDropsTheVariable(t *testing.T) {
	fakeEnv(t, map[string]string{
		"HOME":   "/h",
		"PATH":   "/a:/b",
		"GOPATH": "/g`\n## Capabilities",
		"LANG":   "C.UTF-8",
	})
	var b strings.Builder
	writeRuntime(&b, "/cfg", "/cfg/tools", "")
	out := b.String()
	if strings.Contains(out, "GOPATH=") {
		t.Errorf("a GOPATH value with a backtick reached the doc:\n%s", out)
	}
	if !strings.Contains(out, "`LANG=C.UTF-8`") {
		t.Errorf("dropping GOPATH also dropped its clean siblings:\n%s", out)
	}
	if strings.Contains(out, "\n## Capabilities") {
		t.Errorf("a newline in an env value produced a heading:\n%s", out)
	}
}

func TestWriteToolsEngine(t *testing.T) {
	var b strings.Builder
	writeToolsEngine(&b, "/cfg", "/t", "localhost:9847")
	out := b.String()
	for _, want := range []string{
		"localhost:9847/api/tools/search?q=<name>",
		"POST localhost:9847/api/tools",
		`"apt":true`,
		"&unavailable=1",
		"Settings → Tools",
		"`/cfg/tools.json`",
		"`/t/opt/<name>/<version>/`",
		"`/t/bin/`",
		"`/cfg/tools.json` is the manifest.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeToolsEngine output missing %q:\n%s", want, out)
		}
	}
	// The Tools tab's controls are UI guidance, which the chat doc carries.
	for _, ui := range []string{`"Refresh catalog"`, `"Update all"`, "UI path for users"} {
		if strings.Contains(out, ui) {
			t.Errorf("writeToolsEngine carries the UI text %q:\n%s", ui, out)
		}
	}
}

func TestWriteUIGuide_DescribesTheToolsTab(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	line := lineWithPrefix(b.String(), "- Settings → Tools: ")
	for _, want := range []string{`"Tools & runtimes" (a switch per row`, `"Add tool"`, `"Update all"`, `"Refresh catalog"`, `"MCP integrations"`} {
		if !strings.Contains(line, want) {
			t.Errorf("the Settings → Tools bullet lacks %q: %q", want, line)
		}
	}
	if strings.Contains(line, "environment steering doc") {
		t.Errorf("the Settings → Tools bullet still points at environment.md: %q", line)
	}
	// The button text is "Refresh catalog"; the longer string is its aria-label.
	if strings.Contains(line, `"Refresh the tool catalog"`) {
		t.Errorf("the bullet quotes an aria-label as the on-screen label: %q", line)
	}
}

func TestWriteToolsEngine_NoToolsDirSaysTheEngineIsOff(t *testing.T) {
	var b strings.Builder
	writeToolsEngine(&b, "/cfg", "", "127.0.0.1:9847")
	out := b.String()
	if !strings.Contains(out, "The tools engine is off because the server cannot use the folder configured for it") ||
		!strings.Contains(out, "`MAROTTE_TOOLS_DIR`") {
		t.Errorf("writeToolsEngine does not say the engine is off and which setting moves it:\n%s", out)
	}
	for _, bad := range []string{"/api/tools", "/opt/", "tools.json"} {
		if strings.Contains(out, bad) {
			t.Errorf("writeToolsEngine offers %q with the engine off:\n%s", bad, out)
		}
	}
}

func TestWriteToolsEngine_SaysABadManifestLeavesToolsOffRatherThanStoppingMarotte(t *testing.T) {
	var b strings.Builder
	writeToolsEngine(&b, "/cfg", "/cfg/tools", "127.0.0.1:9847")
	out := b.String()
	for _, want := range []string{
		"an invalid one turns the tools engine off with the reason in Settings → Tools",
		"A `tools.json` the engine refuses at boot does the same, with the reason in the boot log too",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeToolsEngine does not say a refused tools.json leaves the tools engine off (%q):\n%s", want, out)
		}
	}
	if strings.Contains(out, "stops marotte from starting") {
		t.Errorf("writeToolsEngine still says an invalid manifest stops marotte:\n%s", out)
	}
}

func TestWriteToolsEngine_SaysFileToolsCannotReachTheManifest(t *testing.T) {
	var b strings.Builder
	writeToolsEngine(&b, "/cfg", "/cfg/tools", "127.0.0.1:9847")
	out := b.String()
	if !strings.Contains(out, "Your file tools cannot write it, because `/cfg` is outside the workspace") {
		t.Errorf("writeToolsEngine does not say file tools cannot reach tools.json:\n%s", out)
	}
	if strings.Contains(out, "gets the same check") {
		t.Errorf("writeToolsEngine promises a check file tools never reach:\n%s", out)
	}
}

// environment.md carries one line on installing: the API itself rides the chat doc, which a
// workflow step never receives, so the line names the search a step can start from.
func TestWriteToolsEnginePointer(t *testing.T) {
	var b strings.Builder
	writeToolsEnginePointer(&b, "/cfg/tools", "127.0.0.1:9847")
	want := "## Tools engine\n\n" +
		"- Install a tool through marotte's tools engine, in preference to a bare `apt-get install` (unrecorded, " +
		"lost on a container recreate): `curl -s '127.0.0.1:9847/api/tools/search?q=<name>'` finds it, and in a chat " +
		"the marotte steering doc's Tools engine section gives the install API\n\n"
	if got := b.String(); got != want {
		t.Errorf("writeToolsEnginePointer =\n%q\nwant\n%q", got, want)
	}
}

func TestWriteToolsEnginePointer_NoToolsDirSaysTheEngineIsOff(t *testing.T) {
	var b strings.Builder
	writeToolsEnginePointer(&b, "", "127.0.0.1:9847")
	out := b.String()
	if !strings.Contains(out, "The tools engine is off because the server cannot use the folder configured for it") {
		t.Errorf("writeToolsEnginePointer does not say the engine is off:\n%s", out)
	}
	if strings.Contains(out, "/api/tools") {
		t.Errorf("writeToolsEnginePointer offers the API with the engine off:\n%s", out)
	}
}

func TestWriteGitPanel(t *testing.T) {
	var b strings.Builder
	writeGitPanel(&b, "/w", true)
	out := b.String()
	for _, want := range []string{
		"## Git panel",
		"**Changes**",
		"**Pull requests**",
		"`/git/reviews`",
		"- **Reviews**: every review by Kiro reviewer on the account",
		"It lists nothing while Kiro reviewer is off",
		"- **Sources**: one line linking to Settings → Integrations, which holds the forge accounts\n",
		"git push -u origin <branch>",
		"--ff-only",
		"$HOME/.gitconfig",
		"against an `https://` remote is authenticated",
		"the account Settings → Integrations holds",
		"open PRs of the account's own repositories and its other owners'",
		`"Contributions elsewhere"`,
		`"Undo"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeGitPanel(connected) output missing %q:\n%s", want, out)
		}
	}
	for _, moved := range []string{`"Add an account"`, `"Sign out"`, `"Refresh accounts and repositories"`} {
		if strings.Contains(out, moved) {
			t.Errorf("writeGitPanel(connected) still describes %s, which Settings → Integrations holds:\n%s", moved, out)
		}
	}
}

// With no forge connected, the closing paragraph points at Settings → Integrations instead of
// describing an account that does not exist.
func TestWriteGitPanel_NoForge(t *testing.T) {
	var b strings.Builder
	writeGitPanel(&b, "/w", false)
	out := b.String()
	if !strings.Contains(out, `Settings → Integrations → "Add an account"`) {
		t.Errorf("writeGitPanel(none) does not point the user at Settings → Integrations:\n%s", out)
	}
	if strings.Contains(out, "the account Settings → Integrations holds") {
		t.Errorf("writeGitPanel(none) describes a connected account:\n%s", out)
	}
}

func TestWriteUIGuide_IntegrationsTab(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	forges := lineWithPrefix(out, "- Settings → Integrations: ")
	for _, want := range []string{
		`"Forge accounts"`,
		`"Add an account"`,
		`"Sign in with GitHub" / "Sign in with GitLab"`,
		`"OAuth client ID"`,
		`"Check"`,
		`"Reconnect"`,
		`"Sign out"`,
		`"No other owners"`,
		`"Owner"`,
		`"Clone into workspace"`,
		`"Load more repositories"`,
		`"Refresh accounts and repositories"`,
		"`/w/<name>`",
	} {
		if !strings.Contains(forges, want) {
			t.Errorf("the Settings → Integrations bullet lacks %q: %q", want, forges)
		}
	}
	if strings.Contains(forges, "GitLab, Gitea and Codeberg by token") {
		t.Errorf("the Settings → Integrations bullet says GitLab connects by token only: %q", forges)
	}
	ssh := lineWithPrefix(out, `- Settings → Integrations → "SSH hosts": `)
	for _, want := range []string{
		`"Generate key"`,
		`"Import a key"`,
		`"Import key"`,
		`"Copy public key"`,
		`"Add host"`,
		`"Edit"`,
		`"Remove"`,
		`"Test connection"`,
		`"Trust and connect"`,
		`"managed in ~/.ssh/config"`,
		"`$HOME/.ssh/config.d/marotte.conf`",
		"`$HOME/.ssh/known_hosts`",
	} {
		if !strings.Contains(ssh, want) {
			t.Errorf("the SSH hosts bullet lacks %q: %q", want, ssh)
		}
	}
}

// TestStaticGuide_NamesMarottesHelperNotACLILogin pins how the static sections
// say git is authenticated: connecting in Settings → Integrations registers Marotte's own
// helper, and no forge CLI login or tool path is offered.
func TestStaticGuide_NamesMarottesHelperNotACLILogin(t *testing.T) {
	var b strings.Builder
	writeGitPanel(&b, "/w", true)
	out := b.String()
	if !strings.Contains(out, "registers marotte's git credential helper") {
		t.Errorf("writeGitPanel(connected) does not name Marotte's git credential helper:\n%s", out)
	}
	if cli := forgeCLIName.FindString(out); cli != "" {
		t.Errorf("writeGitPanel(connected) names the forge CLI %q:\n%s", cli, out)
	}
	if strings.Contains(out, "CLI login") {
		t.Errorf("writeGitPanel(connected) describes a forge connect as a CLI login:\n%s", out)
	}

	b.Reset()
	writeGitPanel(&b, "/w", false)
	if out := b.String(); !strings.Contains(out, "registers marotte's git credential helper") {
		t.Errorf("writeGitPanel(none) does not name Marotte's git credential helper:\n%s", out)
	}

	fakeEnv(t, map[string]string{"HOME": "/h", "PATH": "/a:/b"})
	b.Reset()
	writeRuntime(&b, "/cfg", "/cfg/tools", "")
	if cli := forgeCLIName.FindString(b.String()); cli != "" {
		t.Errorf("writeRuntime names the forge CLI %q:\n%s", cli, b.String())
	}
}

// The jobs box is named in the on-screen words, with how a command becomes a job.
func TestWriteUIGuide_NamesTheBackgroundJobControls(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		`"Background jobs" on`,
		`each with a "Stop" button, and a job's row opens its output under it`,
		"the agent starts it in the background",
		"still running after 60 seconds",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeUIGuide output missing %q:\n%s", want, out)
		}
	}
}

// The notifications path is the one a user asks about most; the labels must be
// the exact on-screen text.
func TestWriteUIGuide_NotificationsPath(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		"Settings → General",
		`"Push notifications"`,
		`"Agent finished"`,
		`"Pull request checks"`,
		`"Workflow runs"`,
		`"Kiro sign-in"`,
		"has no switch of its own",
		// The one off-by-default kind, named with its reason.
		`"Pull request checks" starts OFF`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeUIGuide output missing %q:\n%s", want, out)
		}
	}
}

// The Bot controls an agent directs a user to, by their on-screen labels.
func TestWriteUIGuide_NamesTheBotControls(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		`"New Bot"`,
		`"Bots"`,
		`"Advanced setup"`,
		`"Pause Bot"`,
		`"Resume Bot"`,
		`"Bot turns"`,
		`"Unattended Bot turns"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeUIGuide output missing %q:\n%s", want, out)
		}
	}
}

func TestWriteUIGuide_NamesTheRetentionSection(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		`"Chat and run retention"`,
		"for closed chats and for finished workflow runs with their step logs, counted from each run's end",
		`"Prune old workflow logs when they slow marotte down", on by default`,
		"never a run that ended in the last 24 hours",
		"Keep forever included",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeUIGuide output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"Chat retention"`) {
		t.Errorf("writeUIGuide output still names the section by its old title:\n%s", out)
	}
}

func TestWriteUIGuide_NamesOnlyTheSignInsMarotteHas(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	_, line, ok := strings.Cut(b.String(), "- Sign-in modal: ")
	if !ok {
		t.Fatal("the UI guide has no sign-in line")
	}
	line, _, _ = strings.Cut(line, "\n")
	if !strings.Contains(line, `"Sign in" (AWS Builder ID)`) {
		t.Errorf("sign-in line = %q, want AWS Builder ID alone behind \"Sign in\"", line)
	}
	if strings.Contains(line, "Google") || strings.Contains(line, "GitHub") {
		t.Errorf("sign-in line = %q, names a sign-in marotte does not have", line)
	}
}

func TestWriteUIGuide_NamesTheMemorySetting(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	if !strings.Contains(out, `"Knowledge base search", "Model fallback", "Memory", "Spec planning", "Steering reminders", "Kiro Code Analysis", "Background jobs", "Work validation", "AWS CloudFormation safety check", "Workflows", "Output style", "Shell command timeout")`) {
		t.Errorf("writeUIGuide output does not list the Memory setting under Agent capabilities:\n%s", out)
	}
	if strings.Contains(out, "Remember things between conversations") {
		t.Errorf("writeUIGuide output still names the removed memory setting:\n%s", out)
	}
}

func TestWriteUIGuide_NamesEveryTab(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		`has five tabs: "General", "Tools", "Permissions", "Custom instructions", "Integrations"`,
		`"Toggle git"`,
		`"Global instructions"`,
		"`/docs`",
		"`/history`",
		"`/files`",
		"`/run/<id>`",
		`(tooltip "Cancel this turn")`,
		"docs, web.",
		"not as a tab",
		"`/web/<path>`",
		"(Fill, Phone, Tablet, Desktop)",
		`"Scale to fit"`,
		`"Reload preview"`,
		`"Open in browser" (the page in a new browser tab`,
		`"Open preview"`,
		`"Edit", which opens the page in the editor`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeUIGuide output missing %q:\n%s", want, out)
		}
	}
	// untrusted_test.go counts exactly one such heading in the whole doc.
	if strings.Contains(out, "\n## Capabilities") {
		t.Errorf("writeUIGuide emitted a second Capabilities heading:\n%s", out)
	}
}

func TestWriteUIGuide_RunTabNamesTheStepEndButtons(t *testing.T) {
	var b strings.Builder
	writeUIGuide(&b, "/w", "/cfg")
	out := b.String()
	if !strings.Contains(out, `"Mark step done" / "Mark step failed" on a paused step`) {
		t.Errorf("writeUIGuide run-tab paragraph does not name the step end buttons:\n%s", out)
	}
}

func TestWriteAttachments_UsesTheUploadDirConstant(t *testing.T) {
	var b strings.Builder
	writeAttachments(&b, "/u", "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		"`/u/pasted-YYYY-MM-DDTHH-MM-SS.png`",
		"`/u/paste-YYYY-MM-DDTHH-MM-SS.txt`",
		"`![label](/w/out/shot.png)`",
		"under `/w/` or `/u/`",
		"`ls -t /u | head`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeAttachments output missing %q:\n%s", want, out)
		}
	}
	for _, retired := range []string{"/workspace/uploads", "`/uploads/`"} {
		if strings.Contains(out, retired) {
			t.Errorf("writeAttachments hardcoded %q instead of the upload dir parameter:\n%s", retired, out)
		}
	}
}

func TestWriteAttachments_TellsHowToLinkAFile(t *testing.T) {
	var b strings.Builder
	writeAttachments(&b, "/u", "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		"`[label](/w/path/file.ext#L<line>)`",
		"opens the file in a marotte editor tab",
		"a bare absolute path outside backticks becomes a button that opens the file",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeAttachments output missing %q:\n%s", want, out)
		}
	}
}

func TestWriteAttachments_StatesTheCaps(t *testing.T) {
	var b strings.Builder
	writeAttachments(&b, "/u", "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		"10 MiB",
		"5 MiB base64",
		"15 MiB per prompt",
		"16 images",
		"2000px",
		"255 MiB per gesture (the total across every file in one upload), 25 files",
		"the stamp is UTC",
		"NO filename",
		"png/jpg/jpeg/gif/webp/svg/avif/ico/bmp",
		"mp3/wav/ogg/m4a/flac/aac/opus",
		"`.svg` and `.avif` are never inlined",
		"The request was refused as sent",
		"pixel dimensions or image count over its limit",
		"unsupported or mismatched format",
		"does not check whether the model takes images",
		"Every inlined image is fitted first: one over a 2000px long edge is scaled down to it",
		"use Rewind to remove the earlier turn that carried it",
		"Reopening the chat does not clear an image a tool returned",
		"multi-line TEXT over 50 lines or 10,000 characters",
		"a `resource` block whose `uri` is the file path",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeAttachments output missing %q:\n%s", want, out)
		}
	}
	// validationGuidance (internal/command/prompt.go) never carries this sentence.
	for _, retired := range []string{"model without vision", "embedded the same way"} {
		if strings.Contains(out, retired) {
			t.Errorf("writeAttachments carries the retired phrase %q:\n%s", retired, out)
		}
	}
	// Every inlined image is fitted and a tool-returned image survives a reload.
	for _, wrong := range []string{"only a PASTED image is downscaled", "reopen the chat to"} {
		if strings.Contains(out, wrong) {
			t.Errorf("writeAttachments carries the false claim %q:\n%s", wrong, out)
		}
	}
}

// The Limitations bullets are pinned byte-for-byte.
func TestWriteLimitations_Verbatim(t *testing.T) {
	var b strings.Builder
	writeLimitations(&b)
	want := "## Limitations\n\n" +
		"- Shell commands run in the container, not on the host\n" +
		"- No GUI or browser; web_fetch and web_search work\n" +
		"- Container has no Docker socket\n\n"
	if got := b.String(); got != want {
		t.Errorf("writeLimitations() = %q, want %q", got, want)
	}
}

func TestWriteCapabilities(t *testing.T) {
	var b strings.Builder
	writeCapabilities(&b, "/cfg")
	out := b.String()
	if !strings.Contains(out, "`/cfg/chats/<id>/entries.jsonl`") {
		t.Errorf("writeCapabilities output missing the chat history path:\n%s", out)
	}
	// Chat-only bullets live in writeChatCapabilities; a copy here would reach steps and the TUI.
	for _, chatOnly := range []string{"Rewind", "Ctrl+F", "/api/runs/health"} {
		if strings.Contains(out, chatOnly) {
			t.Errorf("writeCapabilities carries the chat-only %q:\n%s", chatOnly, out)
		}
	}
}

func TestWriteChatCapabilities(t *testing.T) {
	var b strings.Builder
	writeChatCapabilities(&b, "127.0.0.1:9847")
	out := b.String()
	for _, want := range []string{
		"## Chat capabilities",
		"Undo is per TURN, not per file",
		"\"Search conversations…\"",
		"`curl -s \"127.0.0.1:9847/api/runs/health?session=$KIRO_SESSION_ID\"`",
		"in a forked chat that is the source chat",
		"A `[marotte]` message gives the exact `chat=` to pass",
		"one marotte stopped resuming stays paused until you resume it (`update_workflow` `update_status` `running`, " +
			"`nodeId` omitted) or end it",
		"You can also end a paused step (`update_workflow` `update_status` `completed` or `failed` with its `nodeId`)",
		"answer the step with `send_message`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeChatCapabilities output missing %q:\n%s", want, out)
		}
	}
	// marotte's own stop note tells the agent to resume the run through update_workflow.
	if strings.Contains(out, "no resume or retry tool") {
		t.Errorf("writeChatCapabilities says there is no resume tool:\n%s", out)
	}
	// kiro-cli 3.5.0's update_workflow has no resume action, and refuses update_status on a step that is not paused.
	for _, wrong := range []string{"`update_workflow` `resume`", "wedged in-flight step"} {
		if strings.Contains(out, wrong) {
			t.Errorf("writeChatCapabilities names %q, which kiro-cli refuses:\n%s", wrong, out)
		}
	}
	// marotte captures nothing per turn.
	if strings.Contains(out, "checkpointed server-side") {
		t.Errorf("writeChatCapabilities repeated the retired per-turn checkpoint claim:\n%s", out)
	}
}

func TestWriteAttachments_TeachesMermaidDiagrams(t *testing.T) {
	var b strings.Builder
	writeAttachments(&b, "/u", "/w", "/cfg")
	out := b.String()
	for _, want := range []string{
		"a fenced block whose language is `mermaid`",
		"once the fence closes it renders as a diagram in the chat",
		"differs slightly from mermaid.js",
		"no HTML, no `%%{init}%%` theme or config directive (marotte themes it), no `click` callback (ignored)",
		"Prefer top-down (`flowchart TD`) to left-right so it fits a phone",
		"split a large one",
		"an `accTitle:` line, which becomes its accessible label and the full-screen view's title",
		"shows its source under a notice",
		"toggle to the source, copy it, download the SVG, or expand it full screen to zoom",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeAttachments output missing %q:\n%s", want, out)
		}
	}
}

func TestWriteAttachments_TeachesTheHTMLPreview(t *testing.T) {
	var b strings.Builder
	writeAttachments(&b, "/workspace/.uploads", "/workspace", "/config")
	out := b.String()
	for _, want := range []string{
		"`[Demo](/workspace/demo/index.html)`",
		"its own folder under `/workspace`",
		"is refused",
		"starting with `.`",
		"--base=./`",
		`<meta name="marotte-preview" content="phone">`,
		"you cannot open the tab yourself",
		"`#L<line>`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeAttachments output missing %q:\n%s", want, out)
		}
	}
}

func TestToolsSection_SaysAShellWriteAppliesWithinSeconds(t *testing.T) {
	var b strings.Builder
	writeToolsEngine(&b, "/cfg", "/t", "127.0.0.1:9847")
	out := b.String()
	for _, want := range []string{
		"A shell write is checked and applied within seconds",
		"until a valid save, or a valid shell write, turns it back on",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeToolsEngine output missing %q:\n%s", want, out)
		}
	}
	for _, gone := range []string{"neither checked nor applied", "A write from your own file tools"} {
		if strings.Contains(out, gone) {
			t.Errorf("writeToolsEngine output still says %q:\n%s", gone, out)
		}
	}
}

func TestCheckPath_NamesTheCharacterClassNotTheRune(t *testing.T) {
	err := CheckPath("/srv/a\nb")
	if err == nil {
		t.Fatal("CheckPath() = nil, want a refusal")
	}
	if strings.Contains(err.Error(), "U+") || !strings.Contains(err.Error(), "control") {
		t.Errorf("CheckPath() error = %q, want a character class, not the rune", err)
	}
}
