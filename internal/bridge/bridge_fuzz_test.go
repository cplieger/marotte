package bridge

import (
	"testing"
	"unicode/utf8"
)

// FuzzValidIdent fuzzes the agent/model identifier gate: an accepted s matches ^[A-Za-z0-9_.-]{1,128}$, does not
// start with '.' or '-', and is not all dots.
func FuzzValidIdent(f *testing.F) {
	seeds := []string{
		"", "kiro_default", "kiro-planner", "my.custom.agent",
		"Model3_5", "a", "kiro..planner",
		"../../../etc/passwd", "agent/with/slashes",
		"agent with spaces", "agent;rm -rf /", "agent\nname",
		"agent\x00name", "agent$(whoami)",
		".", "..", "...", ".hidden", "-flag",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		result := validIdent(s)
		if !result {
			return // rejected — no invariant to check
		}
		if s == "" {
			return // empty is explicitly allowed
		}
		if len(s) > 128 {
			t.Errorf("validIdent(%q) = true but len=%d > 128", s, len(s))
		}
		if s[0] == '.' || s[0] == '-' {
			t.Errorf("validIdent(%q) = true but starts with %q", s, s[0])
		}
		allDots := true
		for _, r := range s {
			if !utf8.ValidRune(r) {
				t.Errorf("validIdent(%q) = true but contains invalid rune", s)
			}
			if !isIdentChar(r) {
				t.Errorf("validIdent(%q) = true but contains %q", s, r)
			}
			if r != '.' {
				allDots = false
			}
		}
		if allDots {
			t.Errorf("validIdent(%q) = true but is all-dots", s)
		}
	})
}

func isIdentChar(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') ||
		(r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-'
}
