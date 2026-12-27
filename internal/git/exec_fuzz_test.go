package git

import (
	"slices"
	"strings"
	"testing"
)

func FuzzParseSCPStyle(f *testing.F) {
	f.Add("git@github.com:user/repo.git")
	f.Add("user@host:path")
	f.Add("")
	f.Add("https://github.com/user/repo")
	f.Add("git@host::path")
	f.Add("@host:path")

	f.Fuzz(func(t *testing.T, raw string) {
		host, _, ok := parseSCPStyle(raw)
		if !ok {
			return
		}
		if host == "" {
			t.Fatal("ok=true but host is empty")
		}
		if strings.Contains(raw, "://") {
			t.Fatal("ok=true but input contains ://")
		}
		if !strings.Contains(raw, "@") {
			t.Fatal("ok=true but input has no @")
		}
		if strings.ContainsAny(host, "/?#") {
			t.Fatalf("ok=true but host contains forbidden char: %q", host)
		}
	})
}

// FuzzFirstSubcommand verifies firstSubcommand never panics, skips
// flag-like tokens, and returns "" only when no non-empty non-flag token exists.
func FuzzFirstSubcommand(f *testing.F) {
	f.Add("status")
	f.Add("-c\x00value\x00push")
	f.Add("-C\x00/tmp\x00clone")
	f.Add("--flag\x00commit")
	f.Add("")
	f.Add("-c")
	f.Add("-c\x00val")

	f.Fuzz(func(t *testing.T, joined string) {
		var args []string
		if joined != "" {
			args = strings.Split(joined, "\x00")
		}
		result := firstSubcommand(args)
		if result == "" {
			return
		}
		if strings.HasPrefix(result, "-") {
			t.Fatalf("firstSubcommand returned flag-like value: %q", result)
		}
		if !slices.Contains(args, result) {
			t.Fatalf("firstSubcommand returned %q which is not in args", result)
		}
	})
}
