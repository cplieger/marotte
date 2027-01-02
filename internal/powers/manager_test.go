package powers

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/kirorelease"
)

func TestManager_TheCLIInheritsTheEnvironmentUnderTheOverlay(t *testing.T) {
	t.Setenv("MAROTTE_POWERS_INHERITED", "parent")
	t.Setenv("MAROTTE_POWERS_OVERLAID", "parent")
	dir := t.TempDir()
	out := filepath.Join(dir, "env")
	cli := filepath.Join(dir, "kiro-cli")
	writeFile(t, cli, `#!/bin/sh
echo "$MAROTTE_POWERS_INHERITED $MAROTTE_POWERS_OVERLAID" > "`+out+`"
`, 0o755)
	m := NewManager(nil, &recordingWriter{}, func() string { return cli },
		func() []string { return []string{"MAROTTE_POWERS_OVERLAID=overlay"} }, nil,
		filepath.Join(dir, "installed"))

	if err := m.Uninstall(t.Context(), "postman", fixedMode(ServersActive)); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the fake kiro-cli did not run: %v", err)
	}
	if strings.TrimSpace(string(got)) != "parent overlay" {
		t.Errorf("kiro-cli saw %q, want the inherited value then the overlay's: parent overlay", got)
	}
}

// A refused run logs every byte kiro-cli wrote, by count only: none for a silent failure, all of a multiline or
// long one.
func TestManager_ARefusalCountsTheBytesKiroCLIWrote(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		want   int
	}{
		"silent":    {script: "exit 3", want: 0},
		"multiline": {script: `printf 'one\nSECRET-MARKER\n'; exit 3`, want: 18},
		"long":      {script: "head -c 65536 /dev/zero; exit 3", want: 65536},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })
			dir := t.TempDir()
			cli := filepath.Join(dir, "kiro-cli")
			writeFile(t, cli, "#!/bin/sh\n"+tc.script+"\n", 0o755)
			m := NewManager(nil, &recordingWriter{}, func() string { return cli }, func() []string { return nil }, nil,
				filepath.Join(dir, "installed"))

			err := m.run(t.Context(), "install", "postman")

			cliErr, ok := errors.AsType[*CLIError](err)
			if !ok || cliErr.ExitCode != 3 {
				t.Fatalf("run = %v, want a *CLIError with exit code 3", err)
			}
			got := logs.String()
			if !strings.Contains(got, `"output_bytes":`+strconv.Itoa(tc.want)) || strings.Contains(got, "SECRET-MARKER") {
				t.Errorf("logs = %s, want output_bytes %d and never the output", got, tc.want)
			}
		})
	}
}

// `kiro-cli powers` inherits the screened environment: a credential-shaped name stays out unless allowlisted.
func TestManager_TheCLIGetsTheScreenedEnvironment(t *testing.T) {
	t.Setenv("FOO_TOKEN", "leak")
	for name, tc := range map[string]struct {
		allow kirorelease.EnvAllow
		want  string
	}{
		"no allowlist":      {want: ""},
		"FOO_TOKEN allowed": {allow: func(name string) bool { return name == "FOO_TOKEN" }, want: "leak"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "env")
			cli := filepath.Join(dir, "kiro-cli")
			writeFile(t, cli, "#!/bin/sh\nprintf %s \"$FOO_TOKEN\" > \""+out+"\"\n", 0o755)
			m := NewManager(nil, &recordingWriter{}, func() string { return cli }, noOverlay, tc.allow,
				filepath.Join(dir, "installed"))
			if err := m.Uninstall(t.Context(), "postman", fixedMode(ServersActive)); err != nil {
				t.Fatalf("Uninstall: %v", err)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatalf("the fake kiro-cli did not run: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("kiro-cli saw FOO_TOKEN=%q, want %q", got, tc.want)
			}
		})
	}
}
