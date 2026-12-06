package policyfile

import "testing"

func refused(c ShellCommand) bool {
	_, r := GuardShellCommand(c)
	return r
}

func TestGuardShellCommand_Writes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args *[]string
		name string
		line string
	}{
		{nil, "redirect to the absolute path", "printf x > /k/settings/permissions.yaml"},
		{nil, "append through the tilde path", "echo x >> ~/.kiro/settings/permissions.yaml"},
		{nil, "cp to the KIRO_HOME path", "cp a $KIRO_HOME/settings/permissions.yaml"},
		{nil, "tee to the braced KIRO_HOME json", "tee ${KIRO_HOME}/settings/permissions.json"},
		{nil, "sed in place", "sed -i s/a/b/ /k/settings/permissions.yaml"},
		{nil, "cd into the tilde folder then write", "cd ~/.kiro/settings && printf x > permissions.yaml"},
		{nil, "cd into a custom KiroHome then write", "cd /k/settings && printf x > permissions.yaml"},
		{nil, "another workspace bucket", "printf x > /k/workspace-roots/other-bucket/permissions.yaml"},
		{nil, "python script", `python3 -c "open('/k/settings/permissions.yaml','w')"`},
		{nil, "read verb with a redirect", "cat a > /k/settings/permissions.yaml"},
		{nil, "read verb piped to a writer", "cat /k/settings/permissions.yaml | tee /k/settings/permissions.yaml"},
		{&[]string{"a", "/k/settings/permissions.yaml"}, "argv cp", "cp"},
		{&[]string{"/k/settings/permissions.yaml"}, "argv reader name in another directory", "/tmp/x/cat"},
		{nil, "rg running a program on the file", "rg --pre ./w x /k/settings/permissions.yaml"},
		{&[]string{"--pre=./w", "x", "/k/settings/permissions.yaml"}, "argv rg running a program", "rg"},
		{nil, "a dot segment from the Kiro home", "cd /k && printf x > settings/./permissions.yaml"},
		{nil, "a dot-dot spelling", "printf x > /k/x/../settings/permissions.yaml"},
		{nil, "a pager that can write a log file", "less -o /k/settings/permissions.yaml x"},
		{nil, "a process substitution", "cat <(cp a /k/settings/permissions.yaml)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !refused(ShellCommand{KiroHome: "/k", Line: tc.line, Args: tc.args}) {
				t.Errorf("refused(%q, %v) = false, want true", tc.line, tc.args)
			}
		})
	}
}

// A relative write in a Kiro folder names no folder in its text: the working directory does.
func TestGuardShellCommand_ARelativeWriteInAKiroFolder(t *testing.T) {
	t.Parallel()
	if !refused(ShellCommand{KiroHome: "/k", Cwd: "/k", Line: "printf x > settings/./permissions.yaml"}) {
		t.Error("a dot-segment write from the Kiro home = passed, want refused")
	}
	for _, cwd := range []string{"/k/settings", "/k/workspace-roots/b", "/w/.kiro/settings"} {
		if !refused(ShellCommand{KiroHome: "/k", Cwd: cwd, Line: "printf x > permissions.yaml"}) {
			t.Errorf("write in %s = passed, want refused", cwd)
		}
		if refused(ShellCommand{KiroHome: "/k", Cwd: cwd, Line: "cat permissions.yaml"}) {
			t.Errorf("plain read in %s = refused, want passed", cwd)
		}
	}
	if refused(ShellCommand{KiroHome: "/k", Cwd: "/workspace/app", Line: "printf x > permissions.yaml"}) {
		t.Error("write outside any Kiro folder = refused, want passed")
	}
}

func TestGuardShellCommand_Passes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args *[]string
		name string
		line string
	}{
		{nil, "plain cat", "cat /k/settings/permissions.yaml"},
		{nil, "grep through the tilde path", "grep allow ~/.kiro/settings/permissions.yaml"},
		{nil, "head on a bucket json", "head /k/workspace-roots/b/permissions.json"},
		{&[]string{"/k/settings/permissions.yaml"}, "argv cat by absolute program", "/usr/bin/cat"},
		{nil, "unrelated command", "go test ./internal/policyfile"},
		{nil, "basename outside any Kiro folder", "printf x > /workspace/app/permissions.yaml"},
		{nil, "Kiro folder without the basename", "cat ~/.kiro/settings/cli.json > /tmp/x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if refused(ShellCommand{KiroHome: "/k", Line: tc.line, Args: tc.args}) {
				t.Errorf("refused(%q, %v) = true, want false", tc.line, tc.args)
			}
		})
	}
}

// A plain read runs the system binary it was judged as, never a same-named program found on PATH.
func TestGuardShellCommand_PinsTheReader(t *testing.T) {
	t.Parallel()
	run, r := GuardShellCommand(ShellCommand{KiroHome: "/k", Line: "  cat /k/settings/permissions.yaml"})
	if r || run.Line != "/usr/bin/cat /k/settings/permissions.yaml" {
		t.Errorf("shell line = %q refused %v, want the pinned cat", run.Line, r)
	}
	args := []string{"/k/settings/permissions.yaml"}
	run, r = GuardShellCommand(ShellCommand{KiroHome: "/k", Line: "cat", Args: &args})
	if r || run.Line != "/usr/bin/cat" {
		t.Errorf("argv program = %q refused %v, want /usr/bin/cat", run.Line, r)
	}
	for _, line := range []string{
		"rg -z x /k/settings/permissions.yaml", "rg -iz x /k/settings/permissions.yaml",
		"rg --search-zip x /k/settings/permissions.yaml",
		"rg --hostname-bin=/x x /k/settings/permissions.yaml", "rg --hostname-bin /x x /k/settings/permissions.yaml",
	} {
		if _, r := GuardShellCommand(ShellCommand{KiroHome: "/k", Line: line}); !r {
			t.Errorf("%q passed, want it refused: rg runs another program", line)
		}
	}
	for _, argv := range [][]string{
		{"-z", "x", "/k/settings/permissions.yaml"},
		{"--hostname-bin=/x", "x", "/k/settings/permissions.yaml"},
	} {
		if _, r := GuardShellCommand(ShellCommand{KiroHome: "/k", Line: "rg", Args: &argv}); !r {
			t.Errorf("argv rg %q passed, want it refused", argv)
		}
	}
	run, r = GuardShellCommand(ShellCommand{KiroHome: "/k", Line: "cat a.txt"})
	if r || run.Line != "cat a.txt" {
		t.Errorf("a command naming no permission file = %q refused %v, want it unchanged", run.Line, r)
	}
}
