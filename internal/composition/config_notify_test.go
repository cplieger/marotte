package composition

import (
	"bytes"
	"cmp"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/marotte/internal/notify"
)

const notifyTestToken = "cfg-notify-token-0123456789-abcdefghij" // gitleaks:allow

func TestNotifyGateFromEnv(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "token")
	if err := os.WriteFile(good, []byte(notifyTestToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blank := filepath.Join(dir, "blank")
	if err := os.WriteFile(blank, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	short := filepath.Join(dir, "short")
	if err := os.WriteFile(short, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, env, file string
		on, fails       bool
		class           error
		names           string // the variable the error names, when not notify.TokenEnv alone
	}{
		{name: "unset is off", on: false},
		{name: "env channel", env: notifyTestToken, on: true},
		{name: "file channel", file: good, on: true},
		{name: "file wins over env", env: "ignored-but-long-enough-0123456789", file: good, on: true},
		{name: "blank file pointer", file: " ", fails: true, class: envx.ErrBlankSecretFilePath},
		{name: "missing file", file: filepath.Join(dir, "absent"), fails: true, class: fs.ErrNotExist},
		{name: "blank file", file: blank, fails: true, class: envx.ErrBlankSecret},
		{name: "filler-only env", env: "\u3164", fails: true, class: envx.ErrBlankSecret},
		{name: "unclean path", file: dir + "/../token", fails: true, class: envx.ErrSecretFilePathRejected},
		{name: "malformed value", env: "short", fails: true},
		{name: "malformed file", file: short, fails: true, names: notify.TokenEnv + "_FILE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setOrUnset(t, notify.TokenEnv, tc.env)
			setOrUnset(t, notify.TokenEnv+"_FILE", tc.file)
			gate, err := notifyGateFromEnv()
			if (err != nil) != tc.fails {
				t.Fatalf("err = %v, want fails=%v", err, tc.fails)
			}
			if err != nil {
				if gate.On() {
					t.Errorf("an unusable token left the route on")
				}
				if !strings.Contains(err.Error(), cmp.Or(tc.names, notify.TokenEnv)) {
					t.Errorf("error %q does not name %s", err, cmp.Or(tc.names, notify.TokenEnv))
				}
				if tc.class != nil && !errors.Is(err, tc.class) {
					t.Errorf("error %q is not %v", err, tc.class)
				}
				for _, leak := range []string{dir, tc.env} {
					if leak != "" && strings.Contains(err.Error(), leak) {
						t.Errorf("error %q echoes %q", err, leak)
					}
				}
				return
			}
			if gate.On() != tc.on {
				t.Errorf("On() = %v, want %v", gate.On(), tc.on)
			}
		})
	}
}

// setOrUnset sets key to value, or unsets it when value is empty; t.Setenv restores either.
func setOrUnset(t *testing.T, key, value string) {
	t.Helper()
	t.Setenv(key, value)
	if value == "" {
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNotifyGateFromEnv_EmptyFilePointerFails(t *testing.T) {
	setOrUnset(t, notify.TokenEnv, notifyTestToken)
	t.Setenv(notify.TokenEnv+"_FILE", "")
	_, err := notifyGateFromEnv()
	if err == nil || !strings.Contains(err.Error(), notify.TokenEnv+"_FILE") || !errors.Is(err, envx.ErrBlankSecretFilePath) {
		t.Fatalf("err = %v, want the blank pointer named and classified", err)
	}
}

func TestNotifyGateFromEnv_EmptyTokenFails(t *testing.T) {
	t.Setenv(notify.TokenEnv, "")
	setOrUnset(t, notify.TokenEnv+"_FILE", "")
	_, err := notifyGateFromEnv()
	if err == nil || !strings.Contains(err.Error(), notify.TokenEnv) || !errors.Is(err, envx.ErrBlankSecret) {
		t.Fatalf("err = %v, want a set but empty token refused as blank and named", err)
	}
}

func TestValidateConfig_StartsWithABadNotifyToken(t *testing.T) {
	cfg := &Config{ConfigDir: t.TempDir(), WorkDir: t.TempDir(), notifyErr: errors.New(notify.TokenEnv + ": bad")}
	if err := validateConfig(t.Context(), cfg); err != nil {
		t.Fatalf("validateConfig = %v, want the boot to go on with the route off", err)
	}
}

func TestLogNotifyPosture(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	t.Run("off", func(t *testing.T) {
		buf.Reset()
		logNotifyPosture(&Config{})
		if got := strings.Count(buf.String(), "\n"); got != 1 || !strings.Contains(buf.String(), "level=INFO") ||
			!strings.Contains(buf.String(), "off") || !strings.Contains(buf.String(), notify.TokenEnv+" and "+notify.TokenEnv+"_FILE") {
			t.Fatalf("want one INFO line saying the route is off and naming both unset variables, got %q", buf.String())
		}
	})
	t.Run("unusable", func(t *testing.T) {
		dir := t.TempDir()
		setOrUnset(t, notify.TokenEnv, "")
		t.Setenv(notify.TokenEnv+"_FILE", filepath.Join(dir, "absent"))
		gate, err := notifyGateFromEnv()
		if err == nil {
			t.Fatal("want an error for a token file that does not exist")
		}
		buf.Reset()
		logNotifyPosture(&Config{NotifyGate: gate, notifyErr: err})
		if got := strings.Count(buf.String(), "\n"); got != 1 || !strings.Contains(buf.String(), "level=WARN") ||
			!strings.Contains(buf.String(), "off") || !strings.Contains(buf.String(), notify.TokenEnv+"_FILE") {
			t.Fatalf("want one WARN line saying the route is off and naming the variable, got %q", buf.String())
		}
		if strings.Contains(buf.String(), dir) {
			t.Fatalf("the warning %q carries the token file's path", buf.String())
		}
		// Only the _FILE variable is set here, so a message naming a variable as set would be false.
		if msg, _, _ := strings.Cut(buf.String(), " error="); strings.Contains(msg, notify.TokenEnv) {
			t.Fatalf("the warning's message %q names a variable; only its error names the one read", msg)
		}
	})
	t.Run("on", func(t *testing.T) {
		buf.Reset()
		gate, err := notify.ParseToken(masked.NewSecret(notifyTestToken))
		if err != nil {
			t.Fatal(err)
		}
		logNotifyPosture(&Config{NotifyGate: gate})
		if !strings.Contains(buf.String(), "on") || strings.Contains(buf.String(), notifyTestToken) {
			t.Fatalf("want an on line without the token, got %q", buf.String())
		}
	})
}
