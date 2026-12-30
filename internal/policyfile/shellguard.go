package policyfile

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/cplieger/go/core/systembin"
)

// ShellCommand is one agent terminal/create request, as GuardShellCommand reads it.
type ShellCommand struct {
	// Args is the argv tail; nil means Line runs through a shell.
	Args *[]string
	// Cwd is the directory the command runs in, resolved; one inside a Kiro folder counts as naming it, so a
	// relative write there is seen.
	Cwd string
	// KiroHome is kiro-cli's state directory; an absolute one is matched as a spelling too.
	KiroHome string
	// Line is the command: a whole shell line when Args is nil, else the program of an argv.
	Line string
}

// readCommands has no member with an in-place, script, log-file or program-running form, and none that is a
// script finding another program on PATH: sed, yq, tee, cp, less, file, egrep and every interpreter are absent on
// purpose.
var readCommands = map[string]bool{
	"cat": true, "head": true, "tail": true, "grep": true, "rg": true, "wc": true,
	"diff": true, "cmp": true, "stat": true, "ls": true, "jq": true, "sha256sum": true, "md5sum": true,
}

// GuardShellCommand decides an agent command against the permission files KAS hot-reloads into every session:
// one naming none runs as it is, one plain read runs with no shell as the argv it was judged as, its program
// pinned to the system binary of its name, and any other is refused. It is a text test aimed at an agent's
// mistake, which spells the path it was told or was just refused; a write that never spells the path (a computed
// name, a glob) is evasion and passes.
func GuardShellCommand(c ShellCommand) (run ShellCommand, refused bool) {
	if !namesPermissionFile(c) {
		return c, false
	}
	run, ok := pinnedRead(c)
	return run, !ok
}

func namesPermissionFile(c ShellCommand) bool {
	text := c.Line
	if c.Args != nil {
		text = strings.Join(append([]string{c.Line}, *c.Args...), " ")
	}
	if !strings.Contains(text, filename) && !strings.Contains(text, jsonFilename) {
		return false
	}
	if namesKiroFolder(text, c.KiroHome) || namesKiroFolder(c.Cwd+"/", c.KiroHome) {
		return true
	}
	return slices.ContainsFunc(operands(text), func(op string) bool {
		return namesKiroFolder(resolveOperand(op, c), c.KiroHome)
	})
}

// operands splits text at blanks, shell operators and quotes, so a quoted or redirected path is one operand.
func operands(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("<>|;&()'\"=`", r)
	})
}

// resolveOperand is op as the command's process would open it: KIRO_HOME expanded, a relative path joined to the
// working directory, and dot segments removed, so settings/./permissions.yaml run from ~/.kiro is seen.
func resolveOperand(op string, c ShellCommand) string {
	if filepath.IsAbs(c.KiroHome) {
		op = strings.NewReplacer("${KIRO_HOME}", c.KiroHome, "$KIRO_HOME", c.KiroHome).Replace(op)
	}
	if !filepath.IsAbs(op) && !strings.HasPrefix(op, "~") && c.Cwd != "" {
		op = filepath.Join(c.Cwd, op)
	}
	return filepath.Clean(op)
}

func namesKiroFolder(text, kiroHome string) bool {
	spellings := []string{"settings/permissions.", "workspace-roots/", ".kiro/settings", "$KIRO_HOME", "${KIRO_HOME}"}
	if filepath.IsAbs(kiroHome) {
		spellings = append(spellings, filepath.Join(kiroHome, "settings"), filepath.Join(kiroHome, "workspace-roots"))
	}
	for _, s := range spellings {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

// shellSyntax is every character a POSIX shell treats as an operator, quote, escape, expansion, glob or comment.
// A line holding none splits at blanks into the very words the shell would pass.
const shellSyntax = "<>|;&()`\n'\"\\$*?[{~#"

// pinnedRead is c as one plain read, run as an argv whose program is the system binary of its name, ok false when
// c is not one. A shell line counts only when it holds no shellSyntax, so the words checked are the words run.
func pinnedRead(c ShellCommand) (ShellCommand, bool) {
	var prog string
	var args []string
	if c.Args != nil {
		prog, args = c.Line, *c.Args
	} else {
		if strings.ContainsAny(c.Line, shellSyntax) {
			return c, false
		}
		words := strings.FieldsFunc(c.Line, func(r rune) bool { return r == ' ' || r == '\t' })
		if len(words) == 0 {
			return c, false
		}
		prog, args = words[0], words[1:]
	}
	bin, ok := readProgram(prog)
	if !ok || runsAProgram(prog, args) {
		return c, false
	}
	argv := readArgv(bin, args)
	c.Line, c.Args = bin, &argv
	return c, true
}

// readArgv is the argv tail a pinned read runs with: rg gets --no-config, since it would otherwise add the flags
// in RIPGREP_CONFIG_PATH's file, which the guard never judged.
func readArgv(bin string, args []string) []string {
	if filepath.Base(bin) == "rg" {
		return append([]string{"--no-config"}, args...)
	}
	return args
}

// readProgram is the system binary a readCommands member names, bare or by its system path: PATH can hold a
// directory the agent writes, so a bare name never runs from it.
func readProgram(name string) (string, bool) {
	base := filepath.Base(name)
	if !readCommands[base] {
		return "", false
	}
	if strings.Contains(name, "/") && !slices.Contains(filepath.SplitList(systembin.SearchPath()), filepath.Dir(name)) {
		return "", false
	}
	bin, err := systembin.Path(base)
	return bin, err == nil
}

// runsAProgram reports whether args give the reader prog an option that runs another program: rg's --pre and
// --hostname-bin, and its -z/--search-zip, which runs the decompressor PATH finds. A short-flag cluster holding z
// counts. rg takes no abbreviated long flags (16.0.0), so exact names cover them.
func runsAProgram(prog string, args []string) bool {
	if filepath.Base(prog) != "rg" {
		return false
	}
	return slices.ContainsFunc(args, func(arg string) bool {
		switch {
		case arg == "--pre", strings.HasPrefix(arg, "--pre="), arg == "--search-zip",
			arg == "--hostname-bin", strings.HasPrefix(arg, "--hostname-bin="):
			return true
		case strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--"):
			return strings.ContainsRune(arg[1:], 'z')
		}
		return false
	})
}
