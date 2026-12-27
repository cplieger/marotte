package forges

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/creds"
)

const helperMarker = "review-marker"

func TestRunCredentialHelper_AnUnknownFlagIsRefusedWithoutIt(t *testing.T) {
	var out, diag bytes.Buffer
	code := RunCredentialHelper(t.Context(), []string{"--" + helperMarker, "get"}, strings.NewReader(""), &out, &diag)
	if code != 2 {
		t.Errorf("RunCredentialHelper with an unknown flag = %d, want 2", code)
	}
	if strings.Contains(diag.String(), helperMarker) {
		t.Errorf("diag = %q, want the unknown flag left out", diag.String())
	}
	if !strings.Contains(diag.String(), "usage:") {
		t.Errorf("diag = %q, want the usage line", diag.String())
	}
}

// markedConfigDir is a config directory whose path carries the marker,
// holding a store and its key file.
func markedConfigDir(t *testing.T) string {
	t.Helper()
	cfgDir := filepath.Join(t.TempDir(), helperMarker)
	if err := os.Mkdir(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	withStore(t, cfgDir, func(*creds.FileStore) {})
	return cfgDir
}

func TestRunCredentialHelper_AnUnusableKeyFileIsReportedWithoutItsPath(t *testing.T) {
	cfgDir := markedConfigDir(t)
	if err := os.WriteFile(filepath.Join(cfgDir, credentialKeyDir, credentialKeyFile), []byte(helperMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diag := runHelper(t, cfgDir, "get", "protocol=https\nhost=forge.test\n\n")
	if code != 0 || out != "" {
		t.Errorf("RunCredentialHelper over a file that is no key = %d, out %q; want 0 and nothing for git", code, out)
	}
	if strings.Contains(diag, helperMarker) {
		t.Errorf("diag = %q, want the key file's path and content left out", diag)
	}
	if !strings.Contains(diag, "forge key file") || strings.Count(diag, "\n") != 1 {
		t.Errorf("diag = %q, want one line naming the key file by its role", diag)
	}
}

func TestRunCredentialHelper_AnUnusableStoreIsReportedWithoutItsPath(t *testing.T) {
	cfgDir := markedConfigDir(t)
	if err := os.Chmod(filepath.Join(cfgDir, credentialStoreDir), 0o750); err != nil {
		t.Fatal(err)
	}
	code, out, diag := runHelper(t, cfgDir, "get", "protocol=https\nhost=forge.test\n\n")
	if code != 0 || out != "" {
		t.Errorf("RunCredentialHelper over a widened store = %d, out %q; want 0 and nothing for git", code, out)
	}
	if strings.Contains(diag, helperMarker) {
		t.Errorf("diag = %q, want the store's path left out", diag)
	}
	if !strings.Contains(diag, "forge credential store") || strings.Count(diag, "\n") != 1 {
		t.Errorf("diag = %q, want one line naming the store by its role", diag)
	}
}

func TestRunGitConfig_AFailureCarriesNoGitOutput(t *testing.T) {
	isolateGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join("/proc", helperMarker, ".gitconfig"))
	_, err := runGitConfig(t.Context(), "--add", "credential.https://forge.test.helper", "")
	if err == nil {
		t.Fatal("runGitConfig with an unwritable global config = nil, want a failure")
	}
	if strings.Contains(err.Error(), helperMarker) {
		t.Errorf("runGitConfig error = %q, want git's path-bearing output left out", err)
	}
	if !strings.Contains(err.Error(), "exit status") {
		t.Errorf("runGitConfig error = %q, want git's exit status", err)
	}
}
