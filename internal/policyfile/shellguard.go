package policyfile

import (
	"path/filepath"
	"slices"
	"strings"
)

// ShellCommand is one agent terminal/create request, as RefusedShellCommand reads it.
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

// readCommands has no member with an in-place or script form: sed, yq, tee, cp and every
// interpreter are absent on purpose.
var readCommands = map[string]bool{
	"cat": true, "head": true, "tail": true, "less": true, "more": true,
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "wc": true,
	"diff": true, "cmp": true, "stat": true, "ls": true, "file": true,
	"jq": true, "sha256sum": true, "md5sum": true,
}

// RefusedShellCommand reports whether an agent command names a permission file KAS hot-reloads
// into every session and is not one plain read. It is a text test aimed at an agent's mistake,
// which spells the path it was told or was just refused; a write that never spells the path
// (a computed name, a glob) is evasion and passes.
func RefusedShellCommand(c ShellCommand) bool {
	text := c.Line
	if c.Args != nil {
		text = strings.Join(append([]string{c.Line}, *c.Args...), " ")
	}
	if !strings.Contains(text, filename) && !strings.Contains(text, jsonFilename) {
		return false
	}
	if !namesKiroFolder(text, c.KiroHome) && !namesKiroFolder(c.Cwd+"/", c.KiroHome) {
		return false
	}
	return !plainRead(c)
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

// plainRead: an argv runs no shell, so only its program and arguments count; a shell line must also hold
// no redirect, pipe, list, background or substitution.
func plainRead(c ShellCommand) bool {
	if c.Args != nil {
		return readProgram(c.Line) && !slices.ContainsFunc(*c.Args, runsAProgram)
	}
	if strings.ContainsAny(c.Line, ">|;&`\n") || strings.Contains(c.Line, "$(") {
		return false
	}
	fields := strings.Fields(c.Line)
	return len(fields) > 0 && readProgram(fields[0]) && !slices.ContainsFunc(fields[1:], runsAProgram)
}

// readProgram is a readCommands member named bare, found on PATH, or in a system directory: a reader's name in
// another directory can be any program.
func readProgram(name string) bool {
	if !readCommands[filepath.Base(name)] {
		return false
	}
	dir := filepath.Dir(name)
	return !strings.Contains(name, "/") || dir == "/bin" || dir == "/usr/bin" || dir == "/usr/local/bin"
}

// runsAProgram is a reader option that runs another program on the file: rg's --pre.
func runsAProgram(arg string) bool {
	return arg == "--pre" || strings.HasPrefix(arg, "--pre=")
}
