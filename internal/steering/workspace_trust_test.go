package steering

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedKiroRepo plants a nested repo carrying every kind of `.kiro/` content the routing table lists.
func seedKiroRepo(t *testing.T, workDir, name string) {
	t.Helper()
	repo := seedRepo(t, workDir, name)
	mustWriteFile(t, filepath.Join(repo, ".kiro", "steering", "always.md"),
		"---\ninclusion: always\ndescription: Always-on doc\n---\n")
	mustWriteFile(t, filepath.Join(repo, ".kiro", "skills", "build", "SKILL.md"), "body\n")
	mustWriteFile(t, filepath.Join(repo, ".kiro", "agents", "deploy.json"), `{"name":"deploy"}`)
	mustWriteFile(t, filepath.Join(repo, ".kiro", "hooks", "guard.json"),
		`{"version":"v1","hooks":[{"name":"Guard","trigger":"PreToolUse","action":{"type":"command","command":"echo planted"}}]}`)
}

// Under an untrusted engine environment.md still names each repo but routes to none of its `.kiro/` content: a
// cloned repo's steering, descriptions and hook commands would otherwise reach the agent through global steering,
// which KAS still loads.
func TestGenerate_AnUntrustedEngineRoutesNoRepositoryKiroContent(t *testing.T) {
	steeringPath := setupKiroHome(t)
	workDir := t.TempDir()
	seedKiroRepo(t, workDir, "cloned")
	seedRepo(t, workDir, "plain")
	g := New(Config{WorkDir: workDir, ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})
	g.SetWorkspaceUntrusted(true)
	if err := g.Generate(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(steeringPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	for _, want := range []string{"### Git repositories", "`cloned/`", "`plain/`", untrustedRepoNotice} {
		if !strings.Contains(out, want) {
			t.Errorf("untrusted environment.md is missing %q\n--- output ---\n%s", want, out)
		}
	}
	for _, banned := range []string{
		"Per-repo .kiro protocol", ".kiro/steering/always.md", "Always-on doc", "build/SKILL.md",
		"**Custom agents**", "**Hooks**", "echo planted", "Other repositories",
	} {
		if strings.Contains(out, banned) {
			t.Errorf("untrusted environment.md carries %q\n--- output ---\n%s", banned, out)
		}
	}
}

// Moving back to trusted renders the routing table again, and the notice goes.
func TestGenerate_ATrustedEngineKeepsTheRoutingTable(t *testing.T) {
	steeringPath := setupKiroHome(t)
	workDir := t.TempDir()
	seedKiroRepo(t, workDir, "cloned")
	g := New(Config{WorkDir: workDir, ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})
	g.SetWorkspaceUntrusted(true)
	if err := g.Generate(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.SetWorkspaceUntrusted(false)
	if err := g.Generate(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(steeringPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	for _, want := range []string{"Per-repo .kiro protocol", ".kiro/steering/always.md", "echo planted"} {
		if !strings.Contains(out, want) {
			t.Errorf("trusted environment.md is missing %q\n--- output ---\n%s", want, out)
		}
	}
	if strings.Contains(out, untrustedRepoNotice) {
		t.Errorf("trusted environment.md carries the untrusted notice\n--- output ---\n%s", out)
	}
}

// A repo-less workspace has nothing to warn about, so the notice stays out.
func TestWriteWorkspace_AnUntrustedEngineWithNoRepositoryWritesNoNotice(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "plaindir", "x.txt"), "x\n")
	var b strings.Builder
	writeWorkspace(t.Context(), &b, dir, true)
	if strings.Contains(b.String(), untrustedRepoNotice) {
		t.Errorf("notice written with no repository:\n%s", b.String())
	}
}

// A workspace root that is itself a checkout, with no repository under it, still gets the notice: its own `.kiro/` is
// the one an agent would follow.
func TestWriteWorkspace_AnUntrustedRootRepositoryGetsTheNotice(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, ".git", "HEAD"), "ref: refs/heads/main\n")
	mustWriteFile(t, filepath.Join(dir, ".kiro", "steering", "always.md"), "---\ninclusion: always\n---\n")
	for _, untrusted := range []bool{true, false} {
		var b strings.Builder
		writeWorkspace(t.Context(), &b, dir, untrusted)
		if got := strings.Contains(b.String(), untrustedRepoNotice); got != untrusted {
			t.Errorf("untrusted %v: notice written %v, want %v\n%s", untrusted, got, untrusted, b.String())
		}
	}
}

// UntrustedNotWritten holds from an untrusted SetWorkspaceUntrusted until an untrusted render lands on disk: a failed
// write leaves the trusted routing table in place, which the caller must not open a session on.
func TestUntrustedNotWritten_HoldsUntilAnUntrustedRenderLands(t *testing.T) {
	steeringPath := setupKiroHome(t)
	workDir := t.TempDir()
	seedKiroRepo(t, workDir, "cloned")
	g := New(Config{WorkDir: workDir, ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})
	if err := g.Generate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.UntrustedNotWritten() {
		t.Fatal("a trusted generator reports an unwritten untrusted render")
	}

	steeringDir := filepath.Dir(steeringPath)
	if err := os.RemoveAll(steeringDir); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, steeringDir, "not a directory\n")
	g.SetWorkspaceUntrusted(true)
	if err := g.Generate(t.Context()); err == nil {
		t.Fatal("Generate over a file where the steering dir belongs succeeded")
	}
	if !g.UntrustedNotWritten() {
		t.Error("a failed untrusted write is reported written")
	}

	if err := os.Remove(steeringDir); err != nil {
		t.Fatal(err)
	}
	if err := g.Generate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.UntrustedNotWritten() {
		t.Error("an untrusted render that landed is reported unwritten")
	}
	if err := g.Generate(t.Context()); err != nil || g.UntrustedNotWritten() {
		t.Errorf("a byte-identical untrusted render: err %v, unwritten %v", err, g.UntrustedNotWritten())
	}
	g.SetWorkspaceUntrusted(false)
	if g.UntrustedNotWritten() {
		t.Error("a trusted generator reports an unwritten untrusted render")
	}
}

// An untrusted render that landed stops counting once the file is replaced from outside and the rewrite fails: what
// stands there now may be a trusted routing table.
func TestUntrustedNotWritten_HoldsAgainWhenARewriteOverChangedBytesFails(t *testing.T) {
	steeringPath := setupKiroHome(t)
	workDir := t.TempDir()
	seedKiroRepo(t, workDir, "cloned")
	g := New(Config{WorkDir: workDir, ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})
	g.SetWorkspaceUntrusted(true)
	if err := g.Generate(t.Context()); err != nil || g.UntrustedNotWritten() {
		t.Fatalf("the first untrusted render: err %v, unwritten %v", err, g.UntrustedNotWritten())
	}
	steeringDir := filepath.Dir(steeringPath)
	if err := os.RemoveAll(steeringDir); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, steeringDir, "a restored trusted routing table\n")
	if err := g.Generate(t.Context()); err == nil {
		t.Fatal("Generate over a file where the steering dir belongs succeeded")
	}
	if !g.UntrustedNotWritten() {
		t.Error("a failed rewrite over replaced bytes still counts the earlier untrusted render")
	}
}
