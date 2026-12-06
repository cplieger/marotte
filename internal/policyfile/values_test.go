package policyfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_AYAMLRefusalQuotesNoFileContent(t *testing.T) {
	for name, doc := range map[string]string{
		"an undefined alias": "rules: *ghp_s3cr3t\n",
		"a mistyped value":   "rules: ghp_s3cr3t\n",
		"a syntax error":     "rules: [ghp_s3cr3t\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "permissions.yaml")
			if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load() = nil, want a refusal")
			}
			if strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "line ") {
				t.Errorf("Load() error = %q, want a source location without the file's text", err)
			}
		})
	}
}
