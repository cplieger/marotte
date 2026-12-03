package policyfile

import "testing"

func TestRefusedShellCommand_Writes(t *testing.T) {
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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !RefusedShellCommand(ShellCommand{KiroHome: "/k", Line: tc.line, Args: tc.args}) {
				t.Errorf("RefusedShellCommand(%q, %v) = false, want true", tc.line, tc.args)
			}
		})
	}
}

// A relative write in a Kiro folder names no folder in its text: the working directory does.
func TestRefusedShellCommand_ARelativeWriteInAKiroFolder(t *testing.T) {
	t.Parallel()
	for _, cwd := range []string{"/k/settings", "/k/workspace-roots/b", "/w/.kiro/settings"} {
		if !RefusedShellCommand(ShellCommand{KiroHome: "/k", Cwd: cwd, Line: "printf x > permissions.yaml"}) {
			t.Errorf("write in %s = passed, want refused", cwd)
		}
		if RefusedShellCommand(ShellCommand{KiroHome: "/k", Cwd: cwd, Line: "cat permissions.yaml"}) {
			t.Errorf("plain read in %s = refused, want passed", cwd)
		}
	}
	if RefusedShellCommand(ShellCommand{KiroHome: "/k", Cwd: "/workspace/app", Line: "printf x > permissions.yaml"}) {
		t.Error("write outside any Kiro folder = refused, want passed")
	}
}

func TestRefusedShellCommand_Passes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args *[]string
		name string
		line string
	}{
		{nil, "plain cat", "cat /k/settings/permissions.yaml"},
		{nil, "rg through the tilde path", "rg allow ~/.kiro/settings/permissions.yaml"},
		{nil, "jq on a bucket json", "jq . /k/workspace-roots/b/permissions.json"},
		{&[]string{"/k/settings/permissions.yaml"}, "argv cat by absolute program", "/usr/bin/cat"},
		{nil, "unrelated command", "go test ./internal/policyfile"},
		{nil, "basename outside any Kiro folder", "printf x > /workspace/app/permissions.yaml"},
		{nil, "Kiro folder without the basename", "cat ~/.kiro/settings/cli.json > /tmp/x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if RefusedShellCommand(ShellCommand{KiroHome: "/k", Line: tc.line, Args: tc.args}) {
				t.Errorf("RefusedShellCommand(%q, %v) = true, want false", tc.line, tc.args)
			}
		})
	}
}
