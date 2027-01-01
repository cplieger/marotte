package agent

import "testing"

// What an unattended run asks about stands in the log: an address in it never with a password, and any other subject
// as kiro-cli sent it.
func TestCredentialFreeSubject(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"user and password", "https://bob:pw@nas.example/mcp", "https://nas.example/mcp"},
		{"a token in the query", "https://nas.example/mcp?token=pw", "https://nas.example/mcp"},
		{"a hash in the password", "https://bob:12#pw@nas.example/mcp", "[url withheld]"},
		{"a slash in the password", "https://bob:12/pw@nas.example/mcp", "[url withheld]"},
		{"a question mark in the password", "https://bob:12?pw@nas.example/mcp", "[url withheld]"},
		{"an at sign in the path", "https://proxy.example/@scope/pkg", "https://proxy.example/@scope/pkg"},
		{"a module version", "https://proxy.example/m/@v/v1.0.0.zip", "https://proxy.example/m/@v/v1.0.0.zip"},
		{"a path", "/workspace/app/main.go", "/workspace/app/main.go"},
		{"a tool's name", "mcp__github__create_issue", "mcp__github__create_issue"},
		{"git's short form", "git@nas.example:owner/repo.git", "git@nas.example:owner/repo.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := credentialFreeSubject(tc.in); got != tc.want {
				t.Errorf("credentialFreeSubject(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
