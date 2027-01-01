// Package steering generates the steering kiro-cli reads, in two outputs. environment.md
// holds container-wide facts and is read by every session on this HOME. ChatDocs renders the
// chat-only guidance a chat session's door carries. Both run synchronously on the
// session-start path, so they stay network-free: slow data arrives through snapshot callbacks.
package steering

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/workspace"
)

const (
	// steeringCompareCap bounds the read of the existing environment.md for the unchanged check;
	// anything larger is not a file this wrote, compares unequal, and is replaced.
	steeringCompareCap = 4 << 20

	inclusionAlways    = "always"
	inclusionFileMatch = "fileMatch"
	inclusionManual    = "manual"
	inclusionAuto      = "auto"
)

// MCPSnapshot is the subset of the MCP runtime registry the generator uses.
type MCPSnapshot struct {
	Servers []marotte.MCPSnapshotServer
}

// ForgeSnapshot describes connected forge providers for the steering file.
type ForgeSnapshot struct {
	Providers []ForgeProvider
}

// ForgeProvider is one connected forge account.
type ForgeProvider struct {
	Kind  string // "github", "gitlab", etc.
	Host  string // "github.com", "gitlab.company.com"
	User  string // authenticated username
	Email string // authenticated email (best-effort, may be "")
}

// SSHSnapshot is the aliases ssh resolves through $HOME/.ssh/config.
type SSHSnapshot struct {
	Hosts []SSHHost
}

// SSHHost is one alias. HandWritten marks one the user keeps in ~/.ssh/config rather than in Settings.
type SSHHost struct {
	Alias       string
	User        string // "" when the config names none
	HostName    string
	ProxyJump   string
	Note        string
	Port        int
	HandWritten bool
}

// ToolsSnapshot is what the tools engine reports installed.
type ToolsSnapshot struct {
	Tools  []InstalledTool
	System []string // image-baked commands present on this host
}

// InstalledTool is one tools-engine row the engine's live probe reports installed.
type InstalledTool struct {
	Commands []string // what the row puts on PATH; none for a library package
	Apt      bool     // a Debian package, whose commands can include its auxiliaries
}

// Caps on lists that grow with the user's setup. Each sits well above what one developer's
// typical setup reaches, so only a heavy setup sees a cut, and a cut list ends in a count.
const (
	maxCommands       = 120
	maxMCPServers     = 30
	maxPlainRepos     = 60
	maxKiroRepos      = 10
	maxRouting        = 40
	maxDescWords      = 20
	maxDescBytes      = 300
	maxFileMatchBytes = 200
	maxDirectories    = 30
	maxGrantedDirs    = 20
	maxMemoryTags     = 30
	maxForgeAccounts  = 5
	maxSSHHosts       = 30
)

// Generator produces steering files for kiro-cli.
type Generator struct {
	mcpSnapshot    func() MCPSnapshot
	forgeSnapshot  func() ForgeSnapshot
	sshSnapshot    func() SSHSnapshot
	toolsSnapshot  func() (ToolsSnapshot, bool)
	memoryOn       func() bool
	kiroCLI        func() string
	additionalDirs func() []string
	botsByAgents   func() bool
	workDir        string
	configDir      string
	toolsDir       string
	serverAddr     string
	mu             sync.Mutex // guards the snapshot callbacks, untrusted and diskUntrusted
	// genMu is held from the snapshots to the write, so an older generation never overwrites a newer one.
	genMu     sync.Mutex
	untrusted bool
	// diskUntrusted says this generator's last write (or byte-identical skip) was an untrusted render.
	diskUntrusted bool
}

// Config is what a Generator writes about this install.
type Config struct {
	// KiroCLI answers the active kiro-cli's absolute path, read per render, or "" when none is active; nil or ""
	// leaves out the runtime line, whose root depends on the binary.
	KiroCLI func() string
	// AdditionalDirs answers the folders beyond the workspace that agents may reach now; nil is none.
	AdditionalDirs func() []string
	// BotsByAgents answers whether agents may set up Bots now; nil is no.
	BotsByAgents func() bool
	WorkDir      string
	ConfigDir    string
	// ToolsDir is the tools engine's root, which need not sit under ConfigDir, or "" when the
	// engine has no usable one.
	ToolsDir string
	// ServerAddr is the host:port a process in the container reaches marotte's server at.
	ServerAddr string
}

// New returns a Generator. Each directory must pass CheckPath.
func New(c Config) *Generator {
	return &Generator{
		workDir: c.WorkDir, configDir: c.ConfigDir, toolsDir: c.ToolsDir, serverAddr: c.ServerAddr, kiroCLI: c.KiroCLI,
		additionalDirs: c.AdditionalDirs, botsByAgents: c.BotsByAgents,
	}
}

// SetMCPSnapshot wires a snapshot callback (unset omits the MCP section).
func (g *Generator) SetMCPSnapshot(fn func() MCPSnapshot) {
	g.mu.Lock()
	g.mcpSnapshot = fn
	g.mu.Unlock()
}

// SetForgeSnapshot wires a callback that returns connected forge info.
// Called once after construction. If unset, the forge section is omitted.
func (g *Generator) SetForgeSnapshot(fn func() ForgeSnapshot) {
	g.mu.Lock()
	g.forgeSnapshot = fn
	g.mu.Unlock()
}

// SetSSHSnapshot wires a callback that returns the SSH aliases. Unset, or answering none, omits the SSH hosts
// section.
func (g *Generator) SetSSHSnapshot(fn func() SSHSnapshot) {
	g.mu.Lock()
	g.sshSnapshot = fn
	g.mu.Unlock()
}

// SetToolsSnapshot wires a callback that returns the installed tools, with ok false when the
// tools engine is down or its inventory failed. Unset or not ok lists none.
func (g *Generator) SetToolsSnapshot(fn func() (tools ToolsSnapshot, ok bool)) {
	g.mu.Lock()
	g.toolsSnapshot = fn
	g.mu.Unlock()
}

// SetMemoryOn wires a callback that answers whether the agent's memory is on (kiro-cli's device Memory choice is
// not Off). Unset, or answering false, omits the Memory section.
func (g *Generator) SetMemoryOn(fn func() bool) {
	g.mu.Lock()
	g.memoryOn = fn
	g.mu.Unlock()
}

// SetWorkspaceUntrusted says whether the agent engine the next sessions run on is untrusted; untrusted lists the
// workspace's repositories by name only, with none of their `.kiro/` content. The next Generate applies it.
func (g *Generator) SetWorkspaceUntrusted(untrusted bool) {
	g.mu.Lock()
	g.untrusted = untrusted
	g.mu.Unlock()
}

// UntrustedNotWritten reports whether the trust is untrusted while environment.md may still hold a trusted render (no
// untrusted render by this generator has landed), so a session opened now could follow repository `.kiro/` content.
func (g *Generator) UntrustedNotWritten() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.untrusted && !g.diskUntrusted
}

// Generate renders environment.md and writes it atomically, and skips a byte-identical write (MCP
// event storms regenerate often). Calls serialise: each one's snapshots, render and write finish
// before the next call takes its snapshots. The snapshot callbacks run under that serialisation
// alone, so one must never wait on a goroutine that is calling Generate. A cancelled ctx stops a
// call before its snapshots, its render and its write, returning the wrapped ctx.Err(). Generate
// logs no failure: it returns each one, and the caller judges it.
func (g *Generator) Generate(ctx context.Context) error {
	g.genMu.Lock()
	defer g.genMu.Unlock()
	if err := stopped(ctx); err != nil {
		return err
	}

	g.mu.Lock()
	snapshotFn := g.mcpSnapshot
	forgeFn := g.forgeSnapshot
	sshFn := g.sshSnapshot
	toolsFn := g.toolsSnapshot
	memoryFn := g.memoryOn
	untrusted := g.untrusted
	g.mu.Unlock()
	var mcp MCPSnapshot
	var forges ForgeSnapshot
	var ssh SSHSnapshot
	var tools ToolsSnapshot
	var toolsOK bool
	if snapshotFn != nil {
		mcp = snapshotFn()
	}
	if forgeFn != nil {
		forges = forgeFn()
	}
	if sshFn != nil {
		ssh = sshFn()
	}
	if toolsFn != nil {
		tools, toolsOK = toolsFn()
	}
	memoryOn := memoryFn != nil && memoryFn()
	if err := stopped(ctx); err != nil {
		return err
	}

	content := g.render(ctx, mcp, snapshotFn != nil, forges, forgeFn != nil, tools, toolsOK, memoryOn, untrusted, ssh)
	if err := stopped(ctx); err != nil {
		return err
	}
	steeringFile := workspace.KiroSteeringPath("environment.md")

	// readCappedFile, not os.ReadFile: a FIFO or symlink may stand here (invariant 6). Any error
	// falls through to the write, which replaces a bogus file.
	if existing, readErr := readCappedFile(steeringFile, steeringCompareCap); readErr == nil && bytes.Equal(existing, content) {
		slog.Debug("steering: content unchanged, skipping write", "path", steeringFile)
		g.setDiskUntrusted(untrusted)
		return nil
	}

	// 0600 for a file listing the workspace layout and MCP server names; WithMkdirMode creates the
	// parent narrowly (MkdirAll would widen it to 0755).
	if _, err := filesafe.WriteFile(ctx, steeringFile, content,
		filesafe.WithMode(0o600), filesafe.WithMkdirMode(0o700)); err != nil {
		// The file is no longer the render this generator last wrote, so whatever stands there may be trusted.
		g.setDiskUntrusted(false)
		return fmt.Errorf("steering: write %s: %w", steeringFile, err)
	}
	g.setDiskUntrusted(untrusted)
	slog.Info("steering: wrote", "path", steeringFile, "bytes", len(content))
	return nil
}

func (g *Generator) setDiskUntrusted(untrusted bool) {
	g.mu.Lock()
	g.diskUntrusted = untrusted
	g.mu.Unlock()
}

func stopped(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("steering: generate stopped: %w", err)
	}
	return nil
}

// hasMCP and hasForges say whether a snapshot callback was wired at all, which decides whether the
// MCP and forge sections appear; toolsOK says the tools snapshot answered.
func (g *Generator) render(ctx context.Context, mcp MCPSnapshot, hasMCP bool, forges ForgeSnapshot, hasForges bool,
	tools ToolsSnapshot, toolsOK, memoryOn, untrusted bool, ssh SSHSnapshot,
) []byte {
	var b strings.Builder
	writeIntro(&b, g.workDir)
	writeTools(&b, tools, toolsOK, g.serverAddr)
	kiroCLI := ""
	if g.kiroCLI != nil {
		kiroCLI = g.kiroCLI()
	}
	writeRuntime(&b, g.configDir, g.toolsDir, kiroCLI)
	writeToolsEnginePointer(&b, g.toolsDir, g.serverAddr)
	if hasMCP {
		writeMCP(&b, mcp)
	}
	if hasForges {
		writeForges(&b, forges)
	}
	writeSSHHosts(&b, ssh)
	writeWorkspace(ctx, &b, g.workDir, untrusted)
	if g.additionalDirs != nil {
		writeAdditionalDirs(&b, g.additionalDirs())
	}
	if memoryOn {
		writeMemory(ctx, &b, g.workDir)
	}
	writeLimitations(&b)
	writeCapabilities(&b)
	return []byte(b.String())
}

const chatSteeringName = "marotte"

// ChatDocs renders the chat-only steering the session of chatID, a Bot's or not, sends on its door, writing
// nothing to disk (a file would reach every session on this HOME).
func (g *Generator) ChatDocs(chatID marotte.ChatID, isBot bool) []marotte.ClientSteeringDoc {
	g.mu.Lock()
	forgeFn := g.forgeSnapshot
	g.mu.Unlock()
	var forges ForgeSnapshot
	if forgeFn != nil {
		forges = forgeFn()
	}
	return []marotte.ClientSteeringDoc{{
		Name:      chatSteeringName,
		Inclusion: inclusionAlways,
		Content:   g.renderChat(forges, chatID, isBot),
	}}
}

func (g *Generator) renderChat(forges ForgeSnapshot, chatID marotte.ChatID, isBot bool) string {
	var b strings.Builder
	b.WriteString("# Marotte chat\n\n")
	b.WriteString("This session is a chat in marotte, the browser app the user is looking at. ")
	b.WriteString("These sections describe what the user sees and how to install a tool; the environment ")
	b.WriteString("steering doc covers the rest of the container.\n\n")
	writeGitPanel(&b, g.workDir, len(forges.Providers) > 0)
	writeUIGuide(&b, g.workDir, g.configDir)
	writeAttachments(&b, marotte.DefaultUploadDir, g.workDir, g.configDir)
	writeChatCapabilities(&b, g.serverAddr)
	if !isBot {
		b.WriteString("- A Bot is a chat with a goal and rules that works on by itself. When the user wants one set up or changed, ")
		b.WriteString("first read `curl -s \"" + g.serverAddr + "/api/bots/guide?chat=" + string(chatID) + "\"`: it says ")
		b.WriteString("whether they allow you to, and how\n")
	}
	writeToolsEngine(&b, g.configDir, g.toolsDir, g.serverAddr)
	return b.String()
}

// Errors are log-and-omit. It opens with filesafe.OpenRegularNoFollow: a FIFO would hang Generate, which
// runs synchronously before every session door, and a symlinked steering doc would copy whatever it names
// (an MCP credential, measured) into authoritative agent context. Truncation is kept: only the head
// matters.
func readCappedFile(path string, limit int64) ([]byte, error) {
	f, _, err := filesafe.OpenRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit))
}

// CustomPath returns the path to the custom.md steering file in the kiro home directory.
func (*Generator) CustomPath() string {
	return workspace.KiroSteeringPath("custom.md")
}

// writeTools lists command names, not packages: an apt package's commands need not match its name
// (ripgrep ships rg). Versions stay with the engine's API, which the closing line names. With ok
// false the engine did not answer: no snapshot command is listed, and the base-userland sentence
// still says that userland is present.
func writeTools(b *strings.Builder, snap ToolsSnapshot, ok bool, serverAddr string) {
	b.WriteString("## Installed tools\n\n")
	if !ok {
		b.WriteString(debianBase + " The tools engine did not answer, so the commands installed or baked in are not " +
			"listed: check with `command -v`, and install through the tools engine below.\n\n")
		return
	}
	cmds, libraries := listCommands(snap)
	if len(cmds) > 0 {
		writeCommands(b, cmds)
	}
	writeAbsentLine(b, cmds)
	b.WriteString("Versions: `curl -s " + serverAddr + "/api/tools` lists every installed tool with its version and commands")
	if libraries > 0 {
		fmt.Fprintf(b, ", and the packages that ship no command (%d, mostly libraries)", libraries)
	}
	b.WriteString("; `command -v <name>` checks one command.\n\n")
}

// writeAbsentLine names the utilities the image does not ship, leaving out any that cmds holds.
func writeAbsentLine(b *strings.Builder, cmds []string) {
	missing := slices.DeleteFunc(slices.Clone(notShipped), func(n string) bool { return slices.Contains(cmds, n) })
	b.WriteString(debianBase)
	switch n := len(missing); n {
	case 0:
	case 1:
		b.WriteString(" The image does not ship " + missing[0] + ".")
	default:
		b.WriteString(" The image does not ship " + strings.Join(missing[:n-1], ", ") + " or " + missing[n-1] + ".")
	}
	b.WriteString(" Check any other command with `command -v`, and install through the tools engine below.\n\n")
}

// debianBase names the Debian essential and required-priority userland a debian:*-slim image
// ships, which no inventory reports.
const debianBase = "The image is Debian slim: its base userland (coreutils, util-linux, findutils, grep, sed, awk, " +
	"diff, gzip, which, perl, dpkg and apt-get) is present and not listed here."

// notShipped are utilities agents reach for that the slim image lacks; one the user installed
// is not named.
var notShipped = []string{"file", "bc", "xxd", "netstat", "ss"}

// listCommands returns each defused command name once in cap order: engine rows' (the user picked
// each row), then the image's, then apt rows', which also ship auxiliaries (gcc's gcov-dump). It
// also counts the rows that ship none.
func listCommands(snap ToolsSnapshot) (cmds []string, libraries int) {
	seen := map[string]bool{}
	var apt []InstalledTool
	for _, t := range snap.Tools {
		if t.Apt {
			apt = append(apt, t)
		} else {
			cmds = appendNewCommands(cmds, seen, t.Commands)
		}
		if len(t.Commands) == 0 {
			libraries++
		}
	}
	cmds = appendNewCommands(cmds, seen, snap.System)
	for _, t := range apt {
		cmds = appendNewCommands(cmds, seen, t.Commands)
	}
	return cmds, libraries
}

// appendNewCommands appends the names seen lacks, defused: they come from the catalog, dpkg and
// the image probe.
func appendNewCommands(cmds []string, seen map[string]bool, names []string) []string {
	for _, name := range defusedSorted(names) {
		if !seen[name] {
			seen[name] = true
			cmds = append(cmds, name)
		}
	}
	return cmds
}

// writeCommands fills the cap in listCommands' order, then sorts what it keeps.
func writeCommands(b *strings.Builder, cmds []string) {
	kept := slices.Clone(cmds[:min(len(cmds), maxCommands)])
	slices.Sort(kept)
	b.WriteString("Commands: " + strings.Join(kept, ", "))
	if extra := len(cmds) - maxCommands; extra > 0 {
		fmt.Fprintf(b, ", … and %d more", extra)
	}
	b.WriteString("\n\n")
}

// defusedSorted defuses each name, drops the empty ones and returns the rest sorted and deduped.
func defusedSorted(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if d := defuse(n); d != "" {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func writeMCP(b *strings.Builder, snap MCPSnapshot) {
	if len(snap.Servers) == 0 {
		return
	}
	servers := slices.Clone(snap.Servers)
	slices.SortFunc(servers, func(a, b marotte.MCPSnapshotServer) int {
		return strings.Compare(a.Name, b.Name)
	})

	b.WriteString("## Connected integrations\n\n")
	b.WriteString("External systems the user has connected via MCP. ")
	b.WriteString("Their tools are deferred: none is in your toolset until you load it with load_resource ")
	b.WriteString("by its id (tool::<server>::<tool>), then call it with tool_call. ")
	b.WriteString("A workflow step whose agent profile does not set includeMcpJson sees none of them, ")
	b.WriteString("and reaches a Power's servers only through the Power, by its power:: ids in load_resource.\n\n")
	for _, s := range servers[:min(len(servers), maxMCPServers)] {
		fmt.Fprintf(b, "- **%s**\n", defuse(s.Name))
	}
	if extra := len(servers) - maxMCPServers; extra > 0 {
		fmt.Fprintf(b, "- … and %d more (the load_resource catalog lists them)\n", extra)
	}
	b.WriteString("\n")
}

// Git over HTTPS through marotte's own credential helper is the one authenticated path, so the
// section offers no forge CLI and must never claim no auth is needed.
func writeForges(w io.Writer, snap ForgeSnapshot) {
	if len(snap.Providers) == 0 {
		return
	}
	fmt.Fprintf(w, "## Connected forges\n\n")
	fmt.Fprintf(w, "Git over HTTPS (clone, push, pull, fetch) is authenticated for each connected forge by marotte's own git credential helper, which connecting the account in Settings → Integrations registers in `$HOME/.gitconfig`. Use plain `git` with an `https://` remote. SSH remotes are not covered: an `ssh://` or `git@host:` remote authenticates with whatever key in `$HOME/.ssh` the user set up for that forge, if any.\n\n")
	fmt.Fprintf(w, "The helper answers with the connected account's own credential, so a push or fetch the forge refuses for a missing permission is that credential's limit. The user changes it by reconnecting the account in Settings → Integrations with a token or sign-in that has the permission.\n\n")
	fmt.Fprintf(w, "marotte installs and signs in no forge CLI and exports no forge token to agent sessions. A forge CLI under Installed tools was installed by the user and carries only its own login, if any, which can belong to a different account.\n\n")
	for i := range snap.Providers[:min(len(snap.Providers), maxForgeAccounts)] {
		writeForgeProvider(w, &snap.Providers[i])
	}
	if extra := len(snap.Providers) - maxForgeAccounts; extra > 0 {
		fmt.Fprintf(w, "… and %d more connected accounts, authenticated the same way (Settings → Integrations lists them).\n\n", extra)
	}
}

// writeForgeProvider renders one connected forge: its auth line and clone hint. Every field is
// a remote forge's report, so it is defused.
func writeForgeProvider(w io.Writer, p *ForgeProvider) {
	user := cmp.Or(defuse(p.User), "(authenticated)")
	fmt.Fprintf(w, "### %s (%s)\n\n", defuse(p.Kind), defuse(p.Host))
	if p.Email != "" {
		fmt.Fprintf(w, "- Authenticated as: %s <%s>\n", user, defuse(p.Email))
	} else {
		fmt.Fprintf(w, "- Authenticated as: %s\n", user)
	}
	fmt.Fprintf(w, "- Clone via: `git clone https://%s/<owner>/<repo>.git`\n\n", defuse(p.Host))
}

func writeSSHHosts(b *strings.Builder, snap SSHSnapshot) {
	if len(snap.Hosts) == 0 {
		return
	}
	b.WriteString("## SSH hosts\n\n")
	b.WriteString("These aliases resolve through `$HOME/.ssh/config`: run plain `ssh <alias> <command>` (or `scp`, ")
	b.WriteString("`rsync -e ssh`) with no `-i`, `-p`, `-l` or `-o` options. A host's key lets you run anything on that host ")
	b.WriteString("with that user's rights. Host keys are pinned in `$HOME/.ssh/known_hosts`: a host key verification failure ")
	b.WriteString("is a stop-and-ask, never a reason to edit `known_hosts` or pass `StrictHostKeyChecking=no`. The user manages ")
	b.WriteString("hosts and keys in Settings → Integrations → SSH hosts.\n\n")
	for i := range snap.Hosts[:min(len(snap.Hosts), maxSSHHosts)] {
		writeSSHHost(b, &snap.Hosts[i])
	}
	if extra := len(snap.Hosts) - maxSSHHosts; extra > 0 {
		fmt.Fprintf(b, "- … and %d more (Settings → Integrations lists them)\n", extra)
	}
	b.WriteString("\n")
}

// writeSSHHost renders one alias. Every field is defused: a hand-written config and a note are free text.
func writeSSHHost(b *strings.Builder, h *SSHHost) {
	target := defuse(h.HostName)
	if h.Port != 0 && h.Port != 22 {
		target = net.JoinHostPort(target, strconv.Itoa(h.Port))
	}
	if user := defuse(h.User); user != "" {
		target = user + "@" + target
	}
	b.WriteString("- `" + defuse(h.Alias) + "`: " + target)
	if jump := defuse(h.ProxyJump); jump != "" {
		b.WriteString(", via `" + jump + "`")
	}
	if h.HandWritten {
		b.WriteString(" (hand-written in `~/.ssh/config`)")
	}
	if note := strings.TrimSpace(defuse(h.Note)); note != "" {
		b.WriteString(". " + note)
	}
	b.WriteString("\n")
}
