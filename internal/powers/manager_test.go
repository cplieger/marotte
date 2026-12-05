package powers

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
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
		func() []string { return []string{"MAROTTE_POWERS_OVERLAID=overlay"} },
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

// A refused run's CLIError counts every byte kiro-cli wrote: none for a silent failure, whose Message is a fixed
// sentence, and all of a multiline or over-cap one, whose Message keeps its last line.
func TestManager_ARefusalCountsTheBytesKiroCLIWrote(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		want   int
	}{
		"silent":    {script: "exit 3", want: 0},
		"multiline": {script: `printf 'one\ntwo\n'; exit 3`, want: 8},
		"over cap":  {script: "head -c " + strconv.Itoa(2*maxCLIOutput) + " /dev/zero; exit 3", want: 2 * maxCLIOutput},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cli := filepath.Join(dir, "kiro-cli")
			writeFile(t, cli, "#!/bin/sh\n"+tc.script+"\n", 0o755)
			m := NewManager(nil, &recordingWriter{}, func() string { return cli }, func() []string { return nil },
				filepath.Join(dir, "installed"))

			err := m.run(t.Context(), "install", "postman")

			cliErr, ok := errors.AsType[*CLIError](err)
			if !ok {
				t.Fatalf("run = %v, want a *CLIError", err)
			}
			if cliErr.OutputBytes != tc.want {
				t.Errorf("OutputBytes = %d, want %d (Message %q)", cliErr.OutputBytes, tc.want, cliErr.Message)
			}
		})
	}
}
