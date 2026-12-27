// Agent terminals for kiro-cli's terminal/* ACP requests: headless subprocesses, not PTYs,
// piped into a byte-limited UTF-8-aware ring; no resize.

package agent

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/agentshell"
	"github.com/cplieger/marotte/internal/ansitext"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/procgroup"
	"github.com/cplieger/marotte/internal/sanitize"
	"github.com/cplieger/marotte/internal/wirenum"
	"github.com/cplieger/marotte/internal/workspace"
)

// keySignal is the signal key of an ACP terminal exit status (KAS zTerminalExitStatus).
const keySignal = "signal"

// terminalDrainGrace bounds awaitExit's wait for output EOF after the process exits (a
// grandchild holding the pipe). Matches cmd.WaitDelay.
const terminalDrainGrace = 2 * time.Second

// terminalSessionGrace bounds a teardown's wait for the command's session to empty. A var only for tests.
var terminalSessionGrace = 2 * time.Second

// awaitExit's two waits, vars only for tests: the overlap of the drain and the session wait is
// only observable when each one's end is the test's to choose.
var (
	afterDrainGrace = func() <-chan time.Time { return time.After(terminalDrainGrace) }
	waitSessionGone = procgroup.WaitSessionGone
)

// killTerminalSession SIGKILLs term through signalSession and, for a session, waits up to
// terminalSessionGrace for it to empty. A return does not prove the tree is gone.
func killTerminalSession(term *agentTerminal, termID string) error {
	sid, err := term.signalSession(syscall.SIGKILL)
	if sid > 0 && !procgroup.WaitSessionGone(sid, terminalSessionGrace) {
		slog.Warn("agent terminal: session still had a live member after the kill",
			"term_id", termID, "sid", sid, "grace", terminalSessionGrace)
	}
	return err
}

// agentTerminal is one headless subprocess spawned by kiro-cli.
type agentTerminal struct {
	// origin is the bridge whose terminal/create made this terminal: it alone answers for it, and
	// its end releases it (ReleaseForBridge).
	origin acpResponder
	cmd    *exec.Cmd
	done   chan struct{}
	output *byteRing
	// ansi carries SGR state and the running UTF-16 offset across reads. Pump goroutine only.
	ansi   *ansitext.Parser
	chatID marotte.ChatID
	signal string
	// turn is the spawning turn's id, so an interrupt kills only that turn's processes.
	turn string
	// session is the KAS session whose terminal/create made this terminal, and line its commandLine: what its
	// agent is told when a bridge's end stops it.
	session  string
	line     string
	exitCode int
	// sid is the session the command leads, read right after Start; 0 when none. Guarded by procMu.
	sid int
	mu  sync.Mutex
	// procMu orders every signal against the reap; separate from mu, which the pump holds per chunk.
	procMu sync.Mutex
	reaped bool
}

// signalSession sends sig to every process group in the command's session and returns the
// session id; failing that, to the head alone, returning 0. Once the head is reaped it returns
// (0, os.ErrProcessDone): the session id may name a stranger's session.
func (t *agentTerminal) signalSession(sig syscall.Signal) (int, error) {
	t.procMu.Lock()
	defer t.procMu.Unlock()
	if t.reaped {
		return 0, os.ErrProcessDone
	}
	if t.sid > 1 {
		if err := procgroup.KillSession(t.sid, sig); err == nil {
			return t.sid, nil
		}
	}
	return 0, t.cmd.Process.Signal(sig)
}

// A constructor because without `ansi` the pump nil-panics and without `output` terminal/output
// returns nothing.
func newAgentTerminal(cmd *exec.Cmd, chatID marotte.ChatID, limit int) *agentTerminal {
	return &agentTerminal{
		cmd:    cmd,
		done:   make(chan struct{}),
		output: newByteRing(limit),
		ansi:   ansitext.NewParser(),
		chatID: chatID,
	}
}

// rawOutput snapshots the raw ring under the pump's lock; it is read while the process still writes.
func (t *agentTerminal) rawOutput() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.output.String()
}

// wireSpans converts parser spans to the wire shape; internal/ansitext stays a stdlib-only leaf.
func wireSpans(in []ansitext.Span) []marotte.TextSpan {
	if len(in) == 0 {
		return nil
	}
	out := make([]marotte.TextSpan, len(in))
	for i, s := range in {
		out[i] = marotte.TextSpan{Start: wirenum.Int(s.Start), End: wirenum.Int(s.End), FG: s.FG, BG: s.BG, Attrs: s.Attrs}
	}
	return out
}

// termEnvVar is one ACP terminal/create `env` entry (KAS zEnvVariable).
type termEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Twin of internal/bridge's localeEnvVar: change both.
const termLocaleEnvVar = "LANG"

const ripgrepConfigEnvVar = "RIPGREP_CONFIG_PATH"

// termLocaleEnv pins C.UTF-8: the image ships no locales, so the C locale would octal-escape non-ASCII paths.
func termLocaleEnv() []string {
	return []string{termLocaleEnvVar + "=C.UTF-8"}
}

// termEnv layers the requested vars over the credential-screened process environment (allowed as in
// kirorelease.ScreenEnv), then the locale pin (last wins in os/exec). RIPGREP_CONFIG_PATH is dropped: rg would add
// the flags in its file to a read the shell guard judged by its argv.
func termEnv(vars []termEnvVar, allowed map[string]struct{}) []string {
	inherited, _ := kirorelease.ScreenEnv(os.Environ(), allowed)
	env := slices.DeleteFunc(inherited, func(kv string) bool {
		return strings.HasPrefix(kv, ripgrepConfigEnvVar+"=")
	})
	for _, v := range vars {
		env = append(env, v.Name+"="+v.Value)
	}
	return append(env, termLocaleEnv()...)
}

// A signal kill omits exitCode (KAS requires exitCode>=0). Takes term.mu; call only after term.done
// is closed.
func (t *agentTerminal) exitStatusObject() map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.signal != "" {
		return map[string]any{keySignal: t.signal}
	}
	return map[string]any{keyExitCode: t.exitCode}
}

// A signal death returns (0, "<signal>"): ExitCode() is -1 there, which KAS rejects.
func exitStatusFromState(st *os.ProcessState) (exitCode int, signal string) {
	if st == nil {
		return 0, ""
	}
	if code := st.ExitCode(); code >= 0 {
		return code, ""
	}
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 0, ws.Signal().String()
	}
	return 0, "unknown"
}

type agentTerminals struct {
	terms    map[string]*agentTerminal
	byChatID map[marotte.ChatID][]string // chatID → []terminalID
	// retired holds the raw output of released terminals (KAS releases within milliseconds
	// of creating). Each record lives until the close of the turn it was retired in, and is at
	// most one 64 KiB ring.
	retired map[string]retiredOutput
	// closes counts each chat's turn closes, so a retire sees a close that ran after its turn read (turnStamp).
	closes map[marotte.ChatID]uint64
	// currentTurn reads which turn a chat's activity belongs to now.
	currentTurn func(marotte.ChatID) (string, bool)
	// broadcast publishes lifecycle and output frames.
	broadcast func(context.Context, marotte.ServerEvent)
	// bridges tells an origin that ended from a live one when an answer write fails (respondOn).
	bridges *bridgeManager
	// lifecycle supplies the process lifetime, the in-flight counter and the workspace dir.
	lifecycle *lifetime
	// kiroHome is workspace.KiroHome; a field because parallel tests cannot set HOME.
	kiroHome func() string
	// envAllow re-permits names the credential screen drops from a command's environment.
	envAllow map[string]struct{}
	// memoryMiB is the agent command memory limit each command starts with; nil sets none.
	memoryMiB func() int
	mu        sync.Mutex
}

// retiredOutput is what survives a terminal: raw bytes plus the identity to evict it.
// Kept even when empty, so a silent command stays distinguishable from a lost one.
type retiredOutput struct {
	raw    string
	chatID marotte.ChatID
	// turn is the id of the turn current at retirement, not the spawning one: a background
	// process stopped in a later turn would otherwise wait on a close that already happened.
	// Empty is evicted by any turn close.
	turn string
}

func newAgentTerminals(bridges *bridgeManager, lc *lifetime,
	broadcast func(context.Context, marotte.ServerEvent),
	currentTurn func(marotte.ChatID) (string, bool),
	envAllow map[string]struct{},
) *agentTerminals {
	return &agentTerminals{
		terms:       make(map[string]*agentTerminal),
		byChatID:    make(map[marotte.ChatID][]string),
		retired:     make(map[string]retiredOutput),
		closes:      make(map[marotte.ChatID]uint64),
		bridges:     bridges,
		lifecycle:   lc,
		broadcast:   broadcast,
		currentTurn: currentTurn,
		kiroHome:    workspace.KiroHome,
		envAllow:    envAllow,
	}
}

// Callers hold at.mu; a live turn reaches turn through stampTurn and tagFor. Every removal path
// but a chat delete goes through here: a forgotten retire is silent.
func (at *agentTerminals) retire(id string, term *agentTerminal, turn string) {
	if term == nil || term.output == nil {
		return
	}
	at.retired[id] = retiredOutput{raw: term.rawOutput(), chatID: term.chatID, turn: turn}
}

// turnStamp is a chat's turn read outside at.mu, with the close count it was read against.
type turnStamp struct {
	chatID marotte.ChatID
	turn   string
	closes uint64
}

// stampTurn counts closes before reading the turn: turnOf cannot run under at.mu (see respondCreate).
func (at *agentTerminals) stampTurn(chatID marotte.ChatID) turnStamp {
	at.mu.Lock()
	n := at.closes[chatID]
	at.mu.Unlock()
	return turnStamp{chatID: chatID, turn: at.turnOf(chatID), closes: n}
}

// tagFor is the turn a record of term retired now belongs to; callers hold at.mu. A close since
// the stamp may have been s.turn's own, already run, and another chat's turn never evicts it, so
// both go to the next close.
func (at *agentTerminals) tagFor(s turnStamp, term *agentTerminal) string {
	if term.chatID != s.chatID || at.closes[s.chatID] != s.closes {
		return ""
	}
	return s.turn
}

// Callers hold at.mu.
func (at *agentTerminals) dropRetired(chatID marotte.ChatID) {
	maps.DeleteFunc(at.retired, func(_ string, rec retiredOutput) bool { return rec.chatID == chatID })
}

// Callers hold at.mu.
func (at *agentTerminals) unindex(chatID marotte.ChatID, id string) {
	ids := at.byChatID[chatID]
	if i := slices.Index(ids, id); i >= 0 {
		at.byChatID[chatID] = slices.Delete(ids, i, i+1)
	}
}

// peekRetired returns a retired terminal's raw output without consuming it: KAS can send
// several status frames per tool call and adoption runs on each.
func (at *agentTerminals) peekRetired(id string) (string, bool) {
	at.mu.Lock()
	defer at.mu.Unlock()
	rec, ok := at.retired[id]
	if !ok {
		return "", false
	}
	return rec.raw, true
}

// closeTurn evicts the output records of the closed turn, by equality on the turn id;
// a record with no turn belongs to the next close. Called by the winning closer.
func (at *agentTerminals) closeTurn(chatID marotte.ChatID, turnID string) {
	at.mu.Lock()
	at.closes[chatID]++
	for id, rec := range at.retired {
		if rec.chatID == chatID && (rec.turn == turnID || rec.turn == "") {
			delete(at.retired, id)
		}
	}
	at.mu.Unlock()
}

// turnOf reads which turn a chat's activity belongs to now, or empty when idle. Nil-safe.
func (at *agentTerminals) turnOf(chatID marotte.ChatID) string {
	if at.currentTurn == nil {
		return ""
	}
	turn, _ := at.currentTurn(chatID)
	return turn
}

// KillForTurn kills only the running terminals the named turn created; a zero ref kills nothing.
// It leaves them registered: KAS still tracks each id and reads its output and exit after the
// cancel, so only its release, the bridge's end, a chat delete or the drain unregisters one.
func (at *agentTerminals) KillForTurn(turn command.TurnRef) {
	if !turn.Named() {
		return
	}
	chatID, cur := turn.Chat, turn.Turn
	at.mu.Lock()
	var doomed []doomedTerminal
	for _, id := range at.byChatID[chatID] {
		term, ok := at.terms[id]
		if !ok || term.turn != cur {
			continue
		}
		select {
		case <-term.done:
			continue
		default:
		}
		doomed = append(doomed, doomedTerminal{id: id, term: term})
	}
	at.mu.Unlock()
	for _, d := range doomed {
		if d.term.cmd.Process != nil {
			if err := killTerminalSession(d.term, d.id); err != nil {
				slog.Debug("agent: turn terminal kill failed", "chat_id", chatID, "error", err)
			}
		}
	}
	if len(doomed) > 0 {
		slog.Info("interrupt: killed the turn's terminals", "chat_id", chatID, "count", len(doomed))
	}
}

// killForChat kills and removes every terminal of chatID without retiring output: the chat is being deleted.
func (at *agentTerminals) killForChat(chatID marotte.ChatID) {
	at.mu.Lock()
	ids := at.byChatID[chatID]
	delete(at.byChatID, chatID)
	var doomed []doomedTerminal
	for _, id := range ids {
		term, ok := at.terms[id]
		if ok {
			delete(at.terms, id)
			doomed = append(doomed, doomedTerminal{id: id, term: term})
		}
	}
	at.dropRetired(chatID)
	delete(at.closes, chatID)
	at.mu.Unlock()
	// Outside the lock: the kill waits for the session to empty.
	for _, d := range doomed {
		if d.term.cmd.Process != nil {
			if err := killTerminalSession(d.term, d.id); err != nil {
				slog.Debug("agent: agent terminal kill failed", "id", d.id, "error", err)
			}
		}
	}
}

type doomedTerminal struct {
	term *agentTerminal
	id   string
}

// drainAll waits for every terminal to exit, then clears the maps. Contexts derive from
// shutdownCtx: cancel sends SIGTERM and WaitDelay escalates to SIGKILL after 2s.
func (at *agentTerminals) drainAll() {
	at.mu.Lock()
	terms := make(map[string]*agentTerminal, len(at.terms))
	maps.Copy(terms, at.terms)
	at.mu.Unlock()

	if len(terms) == 0 {
		return
	}

	for _, term := range terms {
		<-term.done
	}

	at.mu.Lock()
	for id, term := range terms {
		at.retire(id, term, term.turn)
		delete(at.terms, id)
	}
	at.byChatID = make(map[marotte.ChatID][]string)
	at.mu.Unlock()
}

// release unregisters the terminal chatID's request names and retires its output (tagFor).
// Callers kill outside the lock.
func (at *agentTerminals) release(chatID marotte.ChatID, terminalID string) (*agentTerminal, bool) {
	stamp := at.stampTurn(chatID)
	at.mu.Lock()
	defer at.mu.Unlock()
	term, ok := at.terms[terminalID]
	if !ok {
		return nil, false
	}
	at.retire(terminalID, term, at.tagFor(stamp, term))
	delete(at.terms, terminalID)
	at.unindex(term.chatID, terminalID)
	return term, true
}

// releaseForBridge releases every terminal origin created, as KAS's session dispose would if
// the closed connection could still carry it: retired, unregistered, its session killed. Like
// terminal/release, a finished command's backgrounded child is left running. A run host session's
// retired records go with it, since a run chat has no turn whose close would evict them. Every
// terminal it unregisters is owed to notes under cause, a finished one too: KAS never released it.
func (at *agentTerminals) releaseForBridge(
	ctx context.Context, chatID marotte.ChatID, origin acpResponder, cause string, notes stopNotes,
) {
	if origin == nil {
		return
	}
	stamp := at.stampTurn(chatID)
	at.mu.Lock()
	var doomed []doomedTerminal
	var stopped []stoppedTerminal
	for id, term := range at.terms {
		if term.origin != origin {
			continue
		}
		at.retire(id, term, at.tagFor(stamp, term))
		delete(at.terms, id)
		at.unindex(term.chatID, id)
		doomed = append(doomed, doomedTerminal{id: id, term: term})
		stopped = append(stopped, stoppedTerminal{id: id, session: term.session, line: term.line})
	}
	if marotte.IsRunHostChat(chatID) {
		at.dropRetired(chatID)
	}
	at.mu.Unlock()
	if notes != nil {
		notes.owe(ctx, chatID, cause, stopped)
	}
	for _, d := range doomed {
		if d.term.cmd.Process != nil {
			killReleased(d.term, d.id, releaseOnBridgeEnd)
		}
	}
	if len(doomed) > 0 {
		slog.Info("bridge end: released the terminals it created", "chat_id", chatID, "count", len(doomed))
	}
}

// releaseCause names what released a terminal in killReleased's log lines; a distinct type so
// it cannot trade places with the terminal id.
type releaseCause string

const (
	releaseOnRequest   releaseCause = methodTermRelease
	releaseOnBridgeEnd releaseCause = "bridge end"
)

// killReleased kills a terminal already unregistered; a lost race with its own exit is no failure.
func killReleased(term *agentTerminal, termID string, cause releaseCause) {
	err := killTerminalSession(term, termID)
	switch {
	case err == nil:
	case procgroup.AlreadyGone(err):
		slog.Debug("terminal release: kill was a no-op, the process was already reaped",
			"term_id", termID, "cause", cause, "error", err)
	default:
		slog.Warn("terminal release: kill failed", "term_id", termID, "cause", cause, "error", err)
	}
}

func (rt *Runtime) handleTerminalRequest(ctx context.Context, chatID marotte.ChatID, origin acpResponder, method string, msg *marotte.RPCResponse) {
	switch method {
	case methodTermCreate:
		rt.agentTerms.respondCreate(ctx, chatID, origin, msg)
	case methodTermOutput:
		rt.agentTerms.respondOutput(ctx, chatID, origin, msg)
	case methodTermRelease:
		rt.agentTerms.respondRelease(ctx, chatID, origin, msg)
	case methodTermWaitForExit:
		rt.agentTerms.respondWaitForExit(ctx, chatID, origin, msg)
	case methodTermKill:
		rt.agentTerms.respondKill(ctx, chatID, origin, msg)
	default:
		// Routed on a `terminal/` prefix, so an unknown verb must still be answered: Bridge.Call
		// has no client deadline, and silence wedges the turn.
		if msg.ID == nil {
			return
		}
		slog.Warn("chat session: refusing an unimplemented terminal verb",
			"method", method, "chat_id", chatID, "id", *msg.ID)
		if err := respondOn(ctx, rt.bridge.mgr, chatID, origin, msg, nil,
			&marotte.RPCError{
				Code:    marotte.RPCCodeMethodNotFound,
				Message: "unimplemented terminal method: " + method,
			}); err != nil {
			slog.Error("chat session: terminal refusal could not be delivered; the turn may be wedged",
				"method", method, "chat_id", chatID, "error", err)
		}
	}
}

// KAS leaves `args` UNSET and puts the whole line in `command` (kiro-cli 2.18.0), so an absent `args` runs through a
// shell and a present one, empty included, is an argv. Presence, not length, decides. A non-empty launcher (the
// internal/agentshell link) starts both forms lowered; the argv form resolves its program first, so a missing one still
// fails Start, and keeps the argv[0] KAS sent. The env always goes through kirorelease.SetCommandEnv: the command can
// run the pinned kiro-cli from PATH, and a marotte started under `env -i` has no image ENV to pass on. memoryMiB is the
// launcher's data size limit (agentshell.DataLimitEnv).
func agentCommand(ctx context.Context, launcher string, memoryMiB int, line string, args *[]string, dir string,
	vars []termEnvVar, allowed map[string]struct{},
) *exec.Cmd {
	var cmd *exec.Cmd
	switch {
	case args == nil && launcher == "":
		cmd = exec.CommandContext(ctx, agentshell.Shell(), "-c", line) // #nosec G204 -- agent-controlled
	case args == nil:
		cmd = exec.CommandContext(ctx, launcher, "-c", line) // #nosec G204 -- agent-controlled
	default:
		cmd = exec.CommandContext(ctx, line, *args...) // #nosec G204 -- agent-controlled
		if launcher == "" {
			break
		}
		if program, ok := runnable(cmd, dir); ok {
			argv := append([]string{"-c", `exec -a "$0" "$@"`, line, program}, *args...)
			cmd = exec.CommandContext(ctx, launcher, argv...) // #nosec G204 -- agent-controlled
		}
	}
	cmd.Dir = dir
	env := termEnv(vars, allowed)
	if launcher != "" {
		env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, agentshell.DataLimitVar+"=") })
		env = append(env, agentshell.EnvVar+"="+launcher)
		env = append(env, agentshell.DataLimitEnv(memoryMiB)...)
	}
	kirorelease.SetCommandEnv(cmd, env)
	return cmd
}

// runnable is the program direct would exec, made absolute against dir, when it is an executable file.
func runnable(direct *exec.Cmd, dir string) (string, bool) {
	if direct.Err != nil {
		return "", false
	}
	program := direct.Path
	if !filepath.IsAbs(program) && dir != "" {
		program = filepath.Join(dir, program)
	}
	if _, err := exec.LookPath(program); err != nil {
		return "", false
	}
	return program, true
}

func derefArgs(args *[]string) []string {
	if args == nil {
		return nil
	}
	return *args
}

func permissionFilesRefusal(kiroHome string) string {
	user := filepath.Join(kiroHome, "settings", "permissions.yaml")
	return "refused: this command names Kiro's permission files (" + user + ", " +
		filepath.Join(kiroHome, "workspace-roots", "*", "permissions.yaml") +
		"), which Kiro reloads into every chat; only the person changes them, in Settings > Permissions " +
		"or by answering a request with Always allow. To read one, run a single plain command with no quotes, `~` or `$`, such as `cat " + user + "`."
}

// commandShape names a terminal command for logs and events by its program and the count of words and args after
// it: the line can carry a credential (`AUTH="Bearer tok" curl …`, `curl https://u:tok@host`), so no other part of it
// leaves. The program is the whole line with args, else its first word.
func commandShape(line string, args *[]string) (program string, argc int) {
	argc = len(derefArgs(args))
	if args != nil {
		return programName(line), argc
	}
	words := strings.Fields(line)
	if len(words) == 0 {
		return unnamedProgram, argc
	}
	return programName(words[0]), argc + len(words) - 1
}

// unnamedProgram stands for a program whose name commandShape will not log.
const unnamedProgram = "unnamed"

// plainPath is a path of plain bytes whose base name, at most 64 bytes, is the submatch. It is an allowlist: an
// assignment, a quote, a URL or percent-encoding can each carry a credential into a base name.
var plainPath = regexp.MustCompile(`^(?:[A-Za-z0-9._+-]*/)*([A-Za-z0-9._+-]{1,64})$`)

// programName is word's base name when word is a plainPath, else unnamedProgram.
func programName(word string) string {
	if m := plainPath.FindStringSubmatch(word); m != nil {
		return m[1]
	}
	return unnamedProgram
}

// causeText is err without the path or program name os/exec quotes in it, which with args is the agent's whole
// command.
func causeText(err error) string {
	if ee, ok := errors.AsType[*exec.Error](err); ok {
		return "exec: " + ee.Err.Error()
	}
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Op + ": " + pe.Err.Error()
	}
	return err.Error()
}

// failCreate answers a terminal/create that could not start with reason followed by cause, and logs it; without it
// a failed exec leaves no server-side trace.
func (at *agentTerminals) failCreate(
	ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse,
	line string, args *[]string, reason string, cause error,
) {
	answer, logged := reason, reason
	if cause != nil {
		answer += cause.Error()
		logged += causeText(cause)
	}
	program, argc := commandShape(line, args)
	slog.Warn("agent terminal create failed", "chat_id", chatID, "program", program, "args", argc, "reason", logged)
	at.fail(ctx, chatID, origin, msg, answer)
}

// failParse answers and logs a request whose params did not decode: KAS awaits these with no timeout.
func (at *agentTerminals) failParse(
	ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse, method string, err error,
) {
	slog.Warn("agent terminal request had undecodable params",
		"method", method, "chat_id", chatID, "error", err)
	at.fail(ctx, chatID, origin, msg, "invalid params")
}

func (at *agentTerminals) answer(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse, result any) {
	if err := respondOn(ctx, at.bridges, chatID, origin, msg, result, nil); err != nil {
		slog.Warn("agent terminal: answer write failed", "chat_id", chatID, "method", msg.Method, "error", err)
	}
}

func (at *agentTerminals) fail(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse, reason string) {
	if err := respondOn(ctx, at.bridges, chatID, origin, msg, nil, &marotte.RPCError{Code: -1, Message: reason}); err != nil {
		slog.Warn("agent terminal: error answer write failed", "chat_id", chatID, "method", msg.Method, "error", err)
	}
}

func (at *agentTerminals) respondCreate(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	var params struct {
		SessionID string `json:"sessionId"`
		Command   string `json:"command"`
		Cwd       string `json:"cwd"`
		// Args is a pointer so an explicit `[]` stays distinct from an omitted field.
		Args *[]string `json:"args"`
		// Env is KAS's own (KIRO_SESSION_ID, AWS_SDK_UA_APP_ID): its shell tool takes no env,
		// so no name here is the model's choice and the array passes unscreened.
		Env             []termEnvVar `json:"env"`
		OutputByteLimit int          `json:"outputByteLimit"`
	}
	if parseRequest(msg, &params) != nil {
		at.failCreate(ctx, chatID, origin, msg, params.Command, params.Args, "invalid params", nil)
		return
	}
	if params.Command == "" {
		at.failCreate(ctx, chatID, origin, msg, params.Command, params.Args, "command is required", nil)
		return
	}
	dir := at.lifecycle.workDir
	if params.Cwd != "" {
		abs, err := at.lifecycle.resolveCwd(ctx, params.Cwd)
		if err != nil {
			at.failCreate(ctx, chatID, origin, msg, params.Command, params.Args,
				"cwd is outside the workspace and every additional directory: ", err)
			return
		}
		dir = abs
	}
	home := at.kiroHome()
	run, refused := policyfile.GuardShellCommand(policyfile.ShellCommand{
		KiroHome: home, Cwd: dir, Line: params.Command, Args: params.Args,
	})
	if refused {
		program, argc := commandShape(params.Command, params.Args)
		slog.Warn("agent terminal create refused: the command names a permission file", "chat_id", chatID,
			"program", program, "args", argc)
		at.fail(ctx, chatID, origin, msg, permissionFilesRefusal(home))
		return
	}
	limit := outputBufferLimit
	if params.OutputByteLimit > 0 && params.OutputByteLimit < limit {
		limit = params.OutputByteLimit
	}

	// The command must outlive the per-event ctx, which translateACPEvent cancels on return;
	// the AfterFunc re-attaches shutdown.
	cmdCtx, cmdCancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(at.lifecycle.shutdownCtx, cmdCancel)
	memoryMiB := 0
	if at.memoryMiB != nil {
		memoryMiB = at.memoryMiB()
	}
	cmd := agentCommand(cmdCtx, at.lifecycle.agentShell, memoryMiB, run.Line, run.Args, dir, params.Env, at.envAllow)
	// Own session, so a group or session id read inside the command names only its tree, never
	// marotte's, and teardown signals the whole session. Headless, so no controlling tty to take.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = 2 * time.Second

	term := newAgentTerminal(cmd, chatID, limit)
	cmd.Cancel = func() error {
		_, err := term.signalSession(syscall.SIGTERM)
		return err
	}

	// One caller-owned pipe for both streams: os/exec closes the pipes it hands out inside
	// Wait, and one pipe preserves write order between stdout and stderr.
	pr, pw, err := os.Pipe()
	if err != nil {
		stop()
		cmdCancel()
		at.failCreate(ctx, chatID, origin, msg, params.Command, params.Args, "pipe: ", err)
		return
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	// procMu spans Start so a cancel racing the spawn signals the session, not the head alone.
	term.procMu.Lock()
	err = cmd.Start()
	if err == nil {
		if s, ok := procgroup.SessionOf(cmd.Process); ok {
			term.sid = s
		}
	}
	term.procMu.Unlock()
	if err != nil {
		_ = pw.Close()
		_ = pr.Close()
		stop()
		cmdCancel()
		at.failCreate(ctx, chatID, origin, msg, params.Command, params.Args, "", err)
		return
	}
	// The child holds its own write end; closing ours lets the reader see EOF.
	_ = pw.Close()

	termID := newMessageID() // reuse the ID generator for unique terminal IDs

	// Read before at.mu: it takes the turn lifecycle's mutex, and under at.mu that is a second lock order.
	turn := at.turnOf(chatID)

	// Register and broadcast terminal_created BEFORE starting the pump/exit goroutines: event
	// ids follow call order, and a client drops output for an unknown terminal id.
	at.mu.Lock()
	term.turn = turn
	term.origin = origin
	term.session = params.SessionID
	term.line = commandLine(params.Command, params.Args)
	at.terms[termID] = term
	at.byChatID[chatID] = append(at.byChatID[chatID], termID)
	at.mu.Unlock()

	program, argc := commandShape(params.Command, params.Args)
	slog.Info("agent terminal created", "chat_id", chatID, "term_id", termID, "program", program, "args", argc)
	at.broadcast(ctx, marotte.NewEvent(marotte.EventTerminalCreated, chatID, marotte.TerminalCreatedPayload{
		TerminalID: termID, Program: program, ArgCount: wirenum.Int(argc),
	}))
	at.answer(ctx, chatID, origin, msg, map[string]string{"terminalId": termID})

	drained := make(chan struct{})
	at.lifecycle.inflight.Go(func() {
		defer close(drained)
		defer func() { _ = pr.Close() }()
		at.pumpOutput(term, termID, chatID, pr)
	})

	at.lifecycle.inflight.Go(func() {
		at.awaitExit(term, termID, chatID, cmd, stop, cmdCancel, drained, pr)
	})
}

func (at *agentTerminals) pumpOutput(term *agentTerminal, termID string, chatID marotte.ChatID, r io.Reader) {
	// This goroutine outlives the per-event ctx, so it takes a runtime-scoped one.
	ctx, cancel := at.lifecycle.derivedContext()
	defer cancel()
	buf := getPumpBuf()
	defer pumpBufPool.Put(buf) //nolint:staticcheck // returned after loop exits

	// pending carries an incomplete trailing rune (≤3 bytes) into the next chunk so the live
	// stream stays valid UTF-8; the ring still gets every raw byte once.
	var pending []byte
	emit := at.emitter(ctx, term, termID, chatID)
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			term.mu.Lock()
			term.output.write(buf[:n]) // ring gets every raw byte, unchanged
			term.mu.Unlock()

			chunk := buf[:n]
			if len(pending) > 0 {
				chunk = append(pending, chunk...)
			}
			hold := incompleteTailLen(chunk)
			if out := chunk[:len(chunk)-hold]; len(out) > 0 {
				emit(string(out))
			}
			// Copied: buf is reused next Read.
			pending = append(pending[:0:0], chunk[len(chunk)-hold:]...)
		}
		if readErr != nil {
			break
		}
	}
	// Leftover incomplete bytes at EOF render as U+FFFD, like the ring.
	if len(pending) > 0 {
		emit(string(pending))
	}
	// Release an escape sequence the stream ended mid-way through.
	base := term.ansi.Offset()
	if text, parsed := term.ansi.Flush(); text != "" {
		at.publishText(ctx, termID, chatID, text, wireSpans(parsed), base)
	}
}

// emitter turns one raw chunk into transcript text: hidden Unicode stripped, escapes
// parsed into style spans. SanitizeUnicode, not SanitizeOutput: the latter strips ANSI
// before the parser sees it, so spans come out empty.
func (at *agentTerminals) emitter(
	ctx context.Context, term *agentTerminal, termID string, chatID marotte.ChatID,
) func(string) {
	return func(raw string) {
		base := term.ansi.Offset()
		text, parsed := term.ansi.Write(sanitize.Unicode(raw))
		if text == "" && len(parsed) == 0 {
			return
		}
		at.publishText(ctx, termID, chatID, text, wireSpans(parsed), base)
	}
}

// publishText broadcasts one rendered chunk. base is the chunk's start in UTF-16 code
// units, read off the parser's own counter: spans are absolute in the same units.
func (at *agentTerminals) publishText(
	ctx context.Context, termID string, chatID marotte.ChatID,
	text string, spans []marotte.TextSpan, base int,
) {
	at.broadcast(ctx, marotte.NewEvent(marotte.EventTerminalOutput, chatID, marotte.TerminalOutputPayload{
		TerminalID: termID,
		Data:       text,
		Spans:      spans,
		Offset:     wirenum.Int(base),
	}))
}

// A standalone invalid byte counts as complete.
func incompleteTailLen(b []byte) int {
	if r, size := utf8.DecodeLastRune(b); r != utf8.RuneError || size > 1 {
		return 0
	}
	for i := 1; i <= utf8.UTFMax && i <= len(b); i++ {
		if lead := b[len(b)-i]; utf8.RuneStart(lead) {
			if utf8.FullRune(b[len(b)-i:]) {
				return 0 // a complete (though possibly invalid) rune — don't hold
			}
			return i
		}
	}
	return 0
}

func (at *agentTerminals) awaitExit(
	term *agentTerminal, termID string, chatID marotte.ChatID, cmd *exec.Cmd,
	stop func() bool, cmdCancel context.CancelFunc,
	drained <-chan struct{}, pr *os.File,
) {
	ctx, cancel := at.lifecycle.derivedContext()
	defer cancel()

	term.procMu.Lock()
	sid := term.sid
	term.procMu.Unlock()

	// Wait first, then drain: safe only because the pipe is caller-owned.
	err := cmd.Wait()
	term.procMu.Lock()
	term.reaped = true
	term.procMu.Unlock()

	// The head is reaped but the session may not be empty, and the agent will read files a
	// backgrounded grandchild is still writing. Observe, not kill. Joined after the drain
	// so the two graces overlap.
	sessionEmptied := make(chan bool, 1)
	go func() { sessionEmptied <- sid == 0 || waitSessionGone(sid, terminalSessionGrace) }()

	// Bound the drain from exit: a grandchild can hold the pipe open forever. terminal_exited
	// must not be observable before its output (measured: exit as event 365, output as 368).
	select {
	case <-drained:
	case <-afterDrainGrace():
		slog.Warn("agent terminal: output still open after exit; releasing the reader",
			"chat_id", chatID, "term_id", termID, "grace", terminalDrainGrace)
		_ = pr.Close()
		<-drained
	}

	// Debug: a deliberate background process reaches this on every exit.
	if !<-sessionEmptied {
		slog.Debug("agent terminal: the command exited but its session did not empty",
			"chat_id", chatID, "term_id", termID, "sid", sid, "grace", terminalSessionGrace)
	}

	stop()      // unregister the AfterFunc
	cmdCancel() // release the command context
	term.mu.Lock()
	if err != nil {
		term.exitCode, term.signal = exitStatusFromState(cmd.ProcessState)
	}
	sig := term.signal
	code := term.exitCode
	term.mu.Unlock()
	close(term.done)
	payload := marotte.TerminalExitedPayload{TerminalID: termID}
	if sig != "" {
		payload.Signal = sig
	} else {
		payload.ExitCode = new(wirenum.Int(code))
	}
	at.broadcast(ctx, marotte.NewEvent(marotte.EventTerminalExited, chatID, payload))
}

func (at *agentTerminals) respondOutput(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	var params struct {
		TerminalID string `json:"terminalId"`
	}
	if err := parseRequest(msg, &params); err != nil {
		at.failParse(ctx, chatID, origin, msg, methodTermOutput, err)
		return
	}
	at.mu.Lock()
	term, ok := at.terms[params.TerminalID]
	at.mu.Unlock()
	if !ok {
		at.fail(ctx, chatID, origin, msg, "terminal not found")
		return
	}
	term.mu.Lock()
	output := term.output.String()
	truncated := term.output.wasTruncated()
	term.mu.Unlock()

	result := map[string]any{"output": output, "truncated": truncated}
	// KAS zTerminalOutputResponse requires exitStatus to be an object or null.
	select {
	case <-term.done:
		result["exitStatus"] = term.exitStatusObject()
	default:
	}
	at.answer(ctx, chatID, origin, msg, result)
}

func (at *agentTerminals) respondRelease(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	var params struct {
		TerminalID string `json:"terminalId"`
	}
	if err := parseRequest(msg, &params); err != nil {
		at.failParse(ctx, chatID, origin, msg, methodTermRelease, err)
		return
	}
	term, ok := at.release(chatID, params.TerminalID)
	if ok && term.cmd.Process != nil {
		// A finished command's backgrounded children are left running, matching KAS's own terminal.
		killReleased(term, params.TerminalID, releaseOnRequest)
	}
	slog.Info("agent terminal released", "term_id", params.TerminalID)
	// Acked for an unknown id too. KAS expects an empty object.
	at.answer(ctx, chatID, origin, msg, map[string]any{})
}

func (at *agentTerminals) respondWaitForExit(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	var params struct {
		TerminalID string `json:"terminalId"`
	}
	if err := parseRequest(msg, &params); err != nil {
		at.failParse(ctx, chatID, origin, msg, methodTermWaitForExit, err)
		return
	}
	at.mu.Lock()
	term, ok := at.terms[params.TerminalID]
	at.mu.Unlock()
	if !ok {
		at.fail(ctx, chatID, origin, msg, "terminal not found")
		return
	}
	// A fresh runtime-scoped context: the per-event ctx is cancelled before this runs, and
	// Bridge.Respond drops a write on a cancelled ctx.
	at.lifecycle.inflight.Go(func() {
		fctx, cancel := at.lifecycle.derivedContext()
		defer cancel()
		select {
		case <-term.done:
			at.answer(fctx, chatID, origin, msg, term.exitStatusObject())
		case <-at.lifecycle.done:
			return
		}
	})
}

func (at *agentTerminals) respondKill(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	var params struct {
		TerminalID string `json:"terminalId"`
	}
	if err := parseRequest(msg, &params); err != nil {
		at.failParse(ctx, chatID, origin, msg, methodTermKill, err)
		return
	}
	at.mu.Lock()
	term, ok := at.terms[params.TerminalID]
	at.mu.Unlock()
	if !ok {
		at.fail(ctx, chatID, origin, msg, "terminal not found")
		return
	}
	if term.cmd.Process != nil {
		// KAS sends terminal/kill on timeout and cancel, racing the command's own exit; losing that race is not a failure.
		if err := killTerminalSession(term, params.TerminalID); err != nil {
			if procgroup.AlreadyGone(err) {
				slog.Debug("terminal kill was a no-op, the process was already reaped",
					"term_id", params.TerminalID, "error", err)
			} else {
				slog.Warn("terminal kill failed", "term_id", params.TerminalID, "error", err)
			}
		}
	}
	// KAS zKillTerminalResponse is an empty object.
	at.answer(ctx, chatID, origin, msg, map[string]any{})
}

// Output returns a terminal's rendered output for translate.terminalReader, rendered on
// demand from the raw ring (released terminals included, via retire). ok reports whether
// the terminal is known, so a silent command answers ("", nil, true).
func (at *agentTerminals) Output(terminalID string) (string, []marotte.TextSpan, bool) {
	at.mu.Lock()
	term, live := at.terms[terminalID]
	at.mu.Unlock()

	var raw string
	if live {
		raw = term.rawOutput()
	} else {
		var known bool
		raw, known = at.peekRetired(terminalID)
		if !known {
			return "", nil, false
		}
	}
	if raw == "" {
		return "", nil, true
	}
	text, spans := ansitext.Parse(sanitize.Unicode(raw))
	return text, wireSpans(spans), true
}
