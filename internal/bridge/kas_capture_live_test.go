package bridge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"iter"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/kascap"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/marotte/internal/workspace"
)

var kasCapture = flag.Bool("kas-capture", false,
	"run TestCaptureKASCorpus: drive the kiro-cli named by MAROTTE_LIVE_KIRO_CLI, signed in from the vault named by "+
		captureSignInEnv+", and rewrite internal/translate/testdata/kas")

const (
	corpusDir       = "../translate/testdata/kas"
	captureAttempts = 3
	turnBudget      = 5 * time.Minute
	scrubWork       = "/work"
	scrubHome       = "~/.kiro"
	scrubChats      = "/chats"
	scrubTemp       = "/tmp/"
	elicitServer    = "capture"
	elicitAnswer    = "teal-7341"
	notesPath       = "/var/cache/build"
	notesBody       = "The release train leaves on Thursday.\nThe build cache lives in " + notesPath + ".\nOwners rotate weekly.\n"
	holdWord        = "HOLD"
	specDemoDoc     = ".kiro/specs/demo/requirements.md"
	holdHook        = "hold-gate"
	steerGateHook   = "steer-gate"
	steerGateNote   = "Gate note: steer-gate checked this message."
	steerPassText   = "Also say how many lines the file has."
	subagentHook    = "subagent-stop-note"
	toolHook        = "read-note"
	// checkInBudget is past KAS's check-in rule (3.8.0 jobCheckIns policy: a running shell job silent for 5 min
	// while the chat is idle, polled every 5 s).
	checkInBudget = 8 * time.Minute
)

var (
	kiroCLIPinRe = regexp.MustCompile(`(?m)^KIRO_CLI_VERSION="([^"]+)"`)
	emailRe      = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[A-Za-z][A-Za-z.]+`)
	// A capture holding one of these would publish the host's layout or a credential: marotte is public.
	forbiddenInCapture = []string{"/config/", "/workspace/", "/root/", "/home/"}
	// kasWorkspaceMethods is KAS's editor-context method namespace, which holds /workspace/ and names no host path.
	kasWorkspaceMethods = []byte("_kiro/workspace/")
	// credentialMarkers sit next to a credential, so a refusal names their offset, never the bytes around them.
	credentialMarkers = []string{"_kiro/auth/", "accessToken"}
)

// TestCaptureKASCorpus records the KAS frames marotte's own bridge receives for each scenario and
// rewrites internal/translate/testdata/kas/*.jsonl, whose decode tests check invariants, not snapshots.
// It spends model credits, so it needs MAROTTE_LIVE_KIRO_CLI (a kiro-cli of the entrypoint's pinned
// version), MAROTTE_CAPTURE_SIGNIN (a signed-in marotte's config folder) and -kas-capture.
func TestCaptureKASCorpus(t *testing.T) {
	if !*kasCapture {
		t.Skip("-kas-capture not set: the capture spends credits and rewrites testdata")
	}
	env := liveCaptureEnv(t)
	env.elicitBin = buildElicitServer(t)
	for _, sc := range []scenario{
		{name: "steer", about: "A prompt that reads a file through fs/read_text_file, steered on its first tool call; then session/close and a same-id session/load on the same engine.", run: runSteer},
		{name: "compact", about: "Two one-word turns, _kiro/session/compact, a third turn; then a fresh engine and a session/load of the same id.", run: runCompact},
		{name: "compact_inturn", about: "A chat door at autoCompactionThreshold " + strconv.Itoa(inTurnThreshold) + " whose turn reads a large file and crosses it; while KAS's in-turn summary runs, a steer and a _kiro/session/compact; then a fresh engine and a session/load of the same id.", run: runCompactInTurn},
		{name: "delegate", about: "A workspace SubagentStop command hook; a prompt that delegates to a sub-agent with AutoDelegation on, whose stop fires the hook; then session/close and a same-id session/load on the same engine.", run: runDelegate},
		{name: "job_check_in", about: "A chat with Background jobs on starts a silent background shell job (tail -f /dev/null) and ends its turn; KAS's check-in row and the turn it wakes for the still-running job; then session/close and a same-id session/load on the same engine.", run: runJobCheckIn},
		{name: "prompt_blocked", about: "A workspace UserPromptSubmit command hook that exits 2 on a prompt holding " + holdWord + ": a prompt it blocks, then one it lets through; then session/close and a same-id session/load on the same engine.", run: runPromptBlocked},
		{name: "steer_blocked", about: "A workspace UserPromptSubmit command hook that exits 2 on a message holding " + holdWord + " and otherwise prints a note; on the turn's first tool call a steer it blocks, then a steer it lets through, its note added for the model only; then session/close and a same-id session/load on the same engine.", run: runSteerBlocked},
		{name: "two_wakes", about: "A chat with Background jobs on starts two background shell jobs that print a line and end about a minute apart, and ends its turn; each job's end wakes the chat for a turn; then session/close and a same-id session/load on the same engine.", run: runTwoWakes},
		{name: "tool_hook", about: "A workspace PreToolUse command hook that prints nothing and exits 0; a prompt that reads notes.txt, whose read fires the hook; then session/close and a same-id session/load on the same engine.", run: runToolHook},
		{name: "elicit", about: "An MCP tool that sends elicitation/create, answered accept with marotte.ElicitationResult, and the tool's completion.", run: runElicit},
		{name: "bot_role", about: "A regular chat's session/new; a Bot's session/new on its role and a prompt; reopens through the Bot door with the same role, with an edited role (goal changed, memory on as a context file, a prompt), with memory off (the file removed), and with no role, then session/set_mode to the role.", run: runBotRole},
		{name: "bot_policy", about: "Under each Permission profile, _kiro/policy/check on a Default chat and on a Bot for the same probes, then the Bot's memory write; under Trusted, each session lists its own tools with sub-agents on.", run: runBotPolicy},
		{name: "bot_memory", about: "A Bot whose memory file is a context file added before the file exists: a prompt, the file written, a prompt, an edit, a prompt, the file deleted and its listing, the file recreated, a prompt; then a regular session's context and a prompt, and a fork of the Bot loaded and its context.", run: runBotMemory},
		{name: "bot_memory_write", about: "A Bot with memory on and its directory in additionalDirectories writes its memory file in a turn; reopens with memory off (no directory) and on again, a prompt; then a regular session asked to write the same file, which the client refuses.", run: runBotMemoryWrite},
		{name: "content_collection", about: "An engine initialized with content collection disabled and a session/new; _kiro/contentCollection/settings_changed enabled, then disabled, each echoed to the session as a config_option_update.", run: runContentCollection},
		{name: "supervised_refused", about: "A supervised session asked to write a file; its turn review answered reject_once with the unattended floor's note, as the floor answers an automatic Bot turn nobody watched, and the workspace file read after the turn.", run: runSupervisedRefused},
		{name: "subagent_session", about: "A chat with Background jobs on delegates to a sub-agent that kiro-cli opens as its own session; a session/prompt to the child redirects it while it works; the job's end and the chat's wake; then session/close and a same-id session/load on the same engine.", run: runSubagentSession},
		{name: "subagent_cancel", about: "A chat with Background jobs on delegates to a sub-agent session whose shell command asks permission; the ask is left open while _kiro/job/cancel stops the child, then answered late.", run: runSubagentCancel},
		{name: "subagent_parent_close", about: "A chat with Background jobs on delegates to a sub-agent session that runs a long shell command; session/close of the chat while the child works, the frames that follow with no chat lane, then a same-id session/load of the chat.", run: runSubagentParentClose},
		{name: "spec_editor_context", about: "A session/new in spec mode with a spec document on disk and a prompt; KAS's _kiro/workspace/active_file and currently_open_files pulls, answered as marotte answers an open spec tab, then session/cancel.", run: runSpecEditorContext},
		{name: "local_session", about: "A chat door with Chats can start chats on asks for a local session with a one-line task that runs one shell command and messages the chat back; the ask approved, the child's task notify, its wake turn and its permission ask answered, the creator's completion and the child's message; then session/list for the workspace and a session/load of the child on the same engine.", run: runLocalSession},
		{name: "bot_tangent", about: "A Bot with memory on and a prompt; a tangent forked from it on the default mode, loaded as a regular chat, asked to read the Bot's memory file, which the client refuses.", run: runBotTangent},
	} {
		t.Run(sc.name, func(t *testing.T) { captureScenario(t, &env, sc) })
	}
}

type captureEnv struct {
	signIn                       *captureSignIn
	cli, kiroCLI, kas, elicitBin string
}

// liveCaptureEnv is the pinned kiro-cli and the sign-in vault a live capture runs on; it skips when either is unnamed.
func liveCaptureEnv(t *testing.T) captureEnv {
	t.Helper()
	bin, pin := liveKiroCLI(t)
	return captureEnv{cli: bin, kiroCLI: pin, signIn: liveSignIn(t)}
}

type scenario struct {
	run   func(ctx context.Context, c *capture) error
	name  string
	about string
}

func captureScenario(t *testing.T, env *captureEnv, sc scenario) {
	var lastErr error
	for attempt := 1; attempt <= captureAttempts; attempt++ {
		c := newCapture(t, env)
		ctx, cancel := context.WithTimeout(t.Context(), 4*turnBudget)
		err := sc.run(ctx, c)
		cancel()
		c.shutdown()
		if err == nil {
			// kiro-cli unpacks its runtime at its first engine start, so the version is read after one ran.
			env.kas = kasVersion(t, env.cli, env.kiroCLI)
			err = c.write(sc)
		}
		if err == nil {
			return
		}
		lastErr = err
		t.Logf("attempt %d/%d: %v", attempt, captureAttempts, err)
	}
	t.Fatalf("%s: no attempt met its preconditions: %v", sc.name, lastErr)
}

// capLine is one corpus line. laneSeq orders a reply among its lane's frames.
type capLine struct {
	Dir     string          `json:"dir"`
	Frame   json.RawMessage `json:"frame"`
	lane    int
	laneSeq uint64
	isFrame bool
}

type capture struct {
	t    *testing.T
	env  *captureEnv
	work string
	home string
	// chats is the capture's chat store directory, which holds a Bot's memory folder.
	chats   string
	reached map[int]uint64
	cutoff  map[int]uint64
	// grants are the directories past the workspace a session's file requests reach, as marotte grants a Bot's own
	// directory to the sessions of its chain alone.
	grants map[marotte.SessionID][]string
	// onFrame is the scenario's hook, run on the pump goroutine after the frame is recorded.
	onFrame func(s *bridge.Session, msg *marotte.RPCResponse)
	// permAnswer answers a permission ask in place of allow_once when set.
	permAnswer func(params json.RawMessage) any
	// holdAsk, when set and true for a request, leaves it unanswered for the scenario to answer.
	holdAsk func(msg *marotte.RPCResponse) bool
	// router, when set, is the engines' Router.
	router  *childRouter
	cond    *sync.Cond
	engines []*bridge.Engine
	cancels []context.CancelFunc
	lines   []*capLine
	pumps   sync.WaitGroup
	mu      sync.Mutex
	lanes   int
	// engineLane, when not 0, is the lane the engine lane's frames are recorded on, its requests answered as a
	// session lane's are.
	engineLane int
}

func newCapture(t *testing.T, env *captureEnv) *capture {
	t.Helper()
	c := &capture{
		t:       t,
		env:     env,
		work:    t.TempDir(),
		home:    filepath.Join(t.TempDir(), ".kiro"),
		chats:   filepath.Join(t.TempDir(), "chats"),
		reached: map[int]uint64{},
		cutoff:  map[int]uint64{},
		grants:  map[marotte.SessionID][]string{},
	}
	c.cond = sync.NewCond(&c.mu)
	testhome.Set(t, filepath.Dir(c.home))
	if err := os.Mkdir(c.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.chats, 0o700); err != nil {
		t.Fatal(err)
	}
	// Unset, the pinned binary replaces itself with the newest release during a capture, so the next run on the same
	// path is refused by checkBinaryVersion.
	gate := exec.CommandContext(t.Context(), env.cli, kirorelease.AutoUpdateGate().Args...)
	kirorelease.SetCommandEnv(gate, os.Environ())
	// The child's own home, as its environment hands it over, before it writes a byte.
	testhome.CheckEnv(t, gate.Env)
	bridge.SetSpawnCheck(t, c.checkEngineEnv)
	if out, err := gate.CombinedOutput(); err != nil {
		t.Fatalf("turn off kiro-cli's self-update: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(c.work, "notes.txt"), []byte(notesBody), 0o600); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *capture) startEngine(ctx context.Context, features marotte.EngineFeatures) (*bridge.Engine, error) {
	return c.startEngineWith(ctx, &marotte.EngineOpts{Features: features})
}

// startEngineWith starts an engine on o, whose Lifetime and AuthArgs (the sign-in declaration's) it sets.
func (c *capture) startEngineWith(ctx context.Context, o *marotte.EngineOpts) (*bridge.Engine, error) {
	var opts []bridge.Option
	if c.router != nil {
		opts = append(opts, bridge.WithRouter(c.router))
	}
	e := bridge.NewEngine(c.env.cli, c.work, opts...)
	lifetime, cancel := context.WithCancel(context.Background())
	c.engines = append(c.engines, e)
	c.cancels = append(c.cancels, cancel)
	go c.drainEngineLane(e)
	o.Lifetime, o.AuthArgs = lifetime, slices.Clone(c.env.signIn.decl.SpawnArgs)
	if err := e.Start(ctx, o); err != nil {
		return nil, fmt.Errorf("engine start: %w", err)
	}
	return e, nil
}

// checkEngineEnv refuses an engine env that testhome refuses or whose kiro home is not this capture's: the last
// KIRO_HOME, else HOME's .kiro, as os/exec keeps a key's last value.
func (c *capture) checkEngineEnv(env []string) error {
	if err := testhome.EnvRefusal(env); err != nil {
		return err
	}
	var home, kiro string
	for _, kv := range env {
		switch key, value, _ := strings.Cut(kv, "="); key {
		case "HOME":
			home = value
		case "KIRO_HOME":
			kiro = value
		}
	}
	if kiro == "" {
		kiro = filepath.Join(home, ".kiro")
	}
	if kiro != c.home {
		return fmt.Errorf("the engine resolves the kiro home %q, want the capture's %q", kiro, c.home)
	}
	return nil
}

// drainEngineLane answers the engine's own requests (answerEngineRequest), unless the scenario records the engine
// lane: then its session frames are recorded and their requests answered on engineLane.
func (c *capture) drainEngineLane(e *bridge.Engine) {
	for n := range e.EngineNotifCh() {
		c.mu.Lock()
		lane := c.engineLane
		c.mu.Unlock()
		var p struct {
			SessionID marotte.SessionID `json:"sessionId"`
		}
		if lane != 0 && json.Unmarshal(n.Msg.Params, &p) == nil && p.SessionID != "" {
			if c.record(lane, n) && n.Msg.ID != nil && n.Msg.Method != "" {
				c.answerVia(e.Respond, lane, n.Msg)
			}
			continue
		}
		c.answerEngineRequest(e, n.Msg)
	}
}

func (c *capture) shutdown() {
	for i, e := range c.engines {
		e.Stop()
		<-e.Done()
		c.cancels[i]()
	}
	c.pumps.Wait()
}

// attach returns the door's attach hook: it starts the lane pump before the door writes anything.
func (c *capture) attach() (lane int, attach func(*bridge.Session) error) {
	c.mu.Lock()
	c.lanes++
	lane = c.lanes
	c.mu.Unlock()
	return lane, func(s *bridge.Session) error {
		c.pumps.Go(func() { c.pump(s, lane) })
		return nil
	}
}

func (c *capture) pump(s *bridge.Session, lane int) {
	for n := range s.NotifCh() {
		if !c.record(lane, n) {
			continue
		}
		c.mu.Lock()
		hook, hold := c.onFrame, c.holdAsk
		c.mu.Unlock()
		if n.Msg.ID != nil && n.Msg.Method != "" && (hold == nil || !hold(n.Msg)) {
			c.answer(s, lane, n.Msg)
		}
		if hook != nil {
			hook(s, n.Msg)
		}
	}
}

// record appends n to lane's recorded frames, and reports false for a frame past the lane's freeze, which it drops.
func (c *capture) record(lane int, n marotte.Notification) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stop, frozen := c.cutoff[lane]; frozen && n.Seq > stop {
		return false
	}
	raw, _ := json.Marshal(n.Msg)
	c.lines = append(c.lines, &capLine{Dir: "in", Frame: raw, lane: lane, laneSeq: n.Seq, isFrame: true})
	c.reached[lane] = n.Seq
	c.cond.Broadcast()
	return true
}

// waitReached blocks until the lane's pump recorded the frame at seq.
func (c *capture) waitReached(lane int, seq uint64) error {
	deadline := time.Now().Add(30 * time.Second)
	stop := time.AfterFunc(30*time.Second, func() {
		c.mu.Lock()
		c.cond.Broadcast()
		c.mu.Unlock()
	})
	defer stop.Stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.reached[lane] < seq {
		if time.Now().After(deadline) {
			return fmt.Errorf("lane %d never reached frame %d", lane, seq)
		}
		c.cond.Wait()
	}
	return nil
}

// freeze records nothing on lane after seq: the frames a door's own appliers cause are not the scenario's.
func (c *capture) freeze(lane int, seq uint64) error {
	if err := c.waitReached(lane, seq); err != nil {
		return err
	}
	c.mu.Lock()
	c.cutoff[lane] = seq
	c.mu.Unlock()
	return nil
}

func (c *capture) out(lane int, frame map[string]any) *capLine {
	frame["jsonrpc"] = "2.0"
	raw, _ := json.Marshal(frame)
	c.mu.Lock()
	defer c.mu.Unlock()
	l := &capLine{Dir: "out", Frame: raw, lane: lane, laneSeq: c.reached[lane]}
	c.lines = append(c.lines, l)
	return l
}

// reply records the response to req at the lane position it arrived at and gives req the id the
// engine wrote it under.
func (c *capture) reply(lane int, req *capLine, resp *marotte.RPCResponse, seq uint64) {
	if resp == nil {
		return
	}
	raw, _ := json.Marshal(resp)
	c.mu.Lock()
	defer c.mu.Unlock()
	if resp.ID != nil {
		var f map[string]any
		_ = json.Unmarshal(req.Frame, &f)
		f["id"] = *resp.ID
		req.Frame, _ = json.Marshal(f)
	}
	l := &capLine{Dir: "in", Frame: raw, lane: lane, laneSeq: seq}
	at := len(c.lines)
	for i, x := range c.lines {
		if x.lane == lane && x.isFrame && x.laneSeq > seq {
			at = i
			break
		}
	}
	c.lines = slices.Insert(c.lines, at, l)
}

func (c *capture) call(ctx context.Context, s *bridge.Session, lane int, method string, params map[string]any) (*marotte.RPCResponse, error) {
	req := c.out(lane, map[string]any{"method": method, "params": params})
	resp, seq, err := s.CallAt(ctx, method, params)
	c.reply(lane, req, resp, seq)
	if err == nil && resp != nil && resp.Error != nil {
		err = resp.Error
	}
	return resp, err
}

// prompt sends text with marotte's own prompt door and waits for the turn's stop reason.
func (c *capture) prompt(ctx context.Context, s *bridge.Session, lane int, text string) error {
	params := map[string]any{
		marotte.KeySessionID: s.SessionID(),
		marotte.KeyPrompt:    []map[string]any{{"type": marotte.ContentTypeText, "text": text}},
	}
	if meta := kascap.PromptMeta(&kascap.Prompt{Tag: ids.NewMessageID()}); len(meta) > 0 {
		params["_meta"] = map[string]any{"kiro": meta}
	}
	req := c.out(lane, map[string]any{"method": marotte.MethodPrompt, "params": params})
	tctx, cancel := context.WithTimeout(ctx, turnBudget)
	defer cancel()
	resp, seq, err := s.PromptAt(tctx, params, nil)
	c.reply(lane, req, resp, seq)
	if err != nil {
		return fmt.Errorf("prompt %q: %w", text, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("prompt %q: %w", text, resp.Error)
	}
	return c.waitReached(lane, seq)
}

func (c *capture) newSession(ctx context.Context, e *bridge.Engine) (*bridge.Session, int, error) {
	return c.newSessionWith(ctx, e, &marotte.SessionOpts{Role: marotte.SessionRoleChat})
}

func (c *capture) newSessionWith(ctx context.Context, e *bridge.Engine, o *marotte.SessionOpts) (*bridge.Session, int, error) {
	lane, attach := c.attach()
	c.out(lane, map[string]any{"method": marotte.MethodSessionNew, "params": map[string]any{"cwd": c.work}})
	s, err := e.NewSession(ctx, o, attach)
	if err != nil {
		return nil, 0, fmt.Errorf("session/new: %w", err)
	}
	return s, lane, nil
}

// closeSession is marotte's release before a reopen.
func (c *capture) closeSession(ctx context.Context, s *bridge.Session, lane int) error {
	c.out(lane, map[string]any{"method": marotte.MethodSessionClose, "params": map[string]any{marotte.KeySessionID: s.SessionID()}})
	if err := s.Close(ctx); err != nil {
		return fmt.Errorf("session/close: %w", err)
	}
	return nil
}

// loadSession reopens id and records its replay up to the load's own response.
func (c *capture) loadSession(ctx context.Context, e *bridge.Engine, id marotte.SessionID) error {
	lane, attach := c.attach()
	c.out(lane, map[string]any{"method": marotte.MethodSessionLoad, "params": map[string]any{marotte.KeySessionID: id, "cwd": c.work}})
	s, err := e.LoadSession(ctx, &marotte.SessionOpts{SessionID: string(id), Role: marotte.SessionRoleChat}, attach)
	if err != nil {
		return fmt.Errorf("session/load: %w", err)
	}
	return c.freeze(lane, s.SessionLoadSeq())
}

// answer replies to a session-lane request the way a chat with every ask approved would.
func (c *capture) answer(s *bridge.Session, lane int, msg *marotte.RPCResponse) {
	c.answerVia(s.Respond, lane, msg)
}

// answerVia is answer through respond, a session's or the engine's.
func (c *capture) answerVia(respond func(context.Context, int64, any, error) error, lane int, msg *marotte.RPCResponse) {
	result, err := c.resolve(msg)
	frame := map[string]any{"id": *msg.ID}
	var rpcErr *marotte.RPCError
	switch {
	case errors.As(err, &rpcErr):
		frame["error"] = map[string]any{"code": rpcErr.Code, "message": rpcErr.Message}
	case err != nil:
		rpcErr = &marotte.RPCError{Code: -32603, Message: err.Error()}
		frame["error"] = map[string]any{"code": rpcErr.Code, "message": rpcErr.Message}
		err = rpcErr
	default:
		frame["result"] = result
	}
	c.out(lane, frame)
	if rErr := respond(context.Background(), *msg.ID, result, err); rErr != nil {
		c.t.Logf("answer %s: %v", msg.Method, rErr)
	}
}

func (c *capture) resolve(msg *marotte.RPCResponse) (any, error) {
	var p struct {
		SessionID marotte.SessionID `json:"sessionId"`
		Path      string            `json:"path"`
		Content   string            `json:"content"`
		Options   []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	_ = json.Unmarshal(msg.Params, &p)
	switch msg.Method {
	case marotte.MethodRequestPermission:
		c.mu.Lock()
		answer := c.permAnswer
		c.mu.Unlock()
		if answer != nil {
			return answer(msg.Params), nil
		}
		for _, o := range p.Options {
			if o.Kind == "allow_once" {
				return marotte.PermissionOutcomeSelected(o.OptionID), nil
			}
		}
		return nil, errors.New("no allow_once option offered")
	case marotte.MethodFSRead:
		data, err := c.readScratch(p.SessionID, p.Path)
		if err != nil {
			return nil, err
		}
		return map[string]any{"content": string(data)}, nil
	case marotte.MethodFSWrite:
		if err := c.writeScratch(p.SessionID, p.Path, p.Content); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "_kiro/fs/stat":
		info, err := c.statScratch(p.SessionID, p.Path)
		if err != nil {
			return nil, err
		}
		kind := "file"
		if info.IsDir() {
			kind = "directory"
		}
		return map[string]any{"type": kind, "size": info.Size()}, nil
	case "_kiro/fs/read_directory":
		return c.listScratch(p.SessionID, p.Path)
	case "_kiro/search/text_search", "_kiro/search/find_files":
		return c.search(msg)
	case "_kiro/workspace/active_file":
		return map[string]any{}, nil
	case "_kiro/workspace/currently_open_files":
		return map[string]any{"paths": []string{specDemoDoc}}, nil
	case marotte.MethodElicitationCreate:
		return marotte.ElicitationResult{
			Action:  marotte.ElicitationActionAccept,
			Content: map[string]any{"value": elicitAnswer},
		}, nil
	}
	return nil, &marotte.RPCError{Code: -32601, Message: "method not found: " + msg.Method}
}

// grant sets the directories past the workspace session's file requests reach; none takes them away.
func (c *capture) grant(session marotte.SessionID, dirs ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.grants[session] = dirs
}

// scratchRoot opens the root holding path for session's request: the workspace, or a directory granted to it.
func (c *capture) scratchRoot(session marotte.SessionID, path string) (*os.Root, string, error) {
	c.mu.Lock()
	dirs := append([]string{c.work}, c.grants[session]...)
	c.mu.Unlock()
	for _, dir := range dirs {
		rel, err := filepath.Rel(dir, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			root, err := os.OpenRoot(dir)
			return root, rel, err
		}
	}
	return nil, "", fmt.Errorf("%s is outside the capture workspace", path)
}

func (c *capture) readScratch(session marotte.SessionID, path string) ([]byte, error) {
	root, rel, err := c.scratchRoot(session, path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(rel)
}

func (c *capture) writeScratch(session marotte.SessionID, path, content string) error {
	root, rel, err := c.scratchRoot(session, path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile(rel, []byte(content), 0o600)
}

func (c *capture) statScratch(session marotte.SessionID, path string) (os.FileInfo, error) {
	root, rel, err := c.scratchRoot(session, path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Stat(rel)
}

func (c *capture) listScratch(session marotte.SessionID, path string) (any, error) {
	root, rel, err := c.scratchRoot(session, path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	entries := make([]map[string]any, 0, len(des))
	for _, d := range des {
		kind := "file"
		if d.IsDir() {
			kind = "directory"
		}
		entries = append(entries, map[string]any{"name": d.Name(), "type": kind})
	}
	return map[string]any{"entries": entries}, nil
}

// write scrubs the scratch paths and the model catalog, refuses a capture that would leak, and writes the
// corpus file.
func (c *capture) write(sc scenario) error {
	c.mu.Lock()
	lines := slices.Clone(c.lines)
	c.mu.Unlock()
	header, _ := json.Marshal(map[string]any{"_meta": map[string]any{
		"recorded": "live", "kiroCli": c.env.kiroCLI, "kas": c.env.kas,
		"date": time.Now().UTC().Format(time.DateOnly), "scenario": sc.about,
	}})
	var buf bytes.Buffer
	buf.Write(header)
	buf.WriteByte('\n')
	for _, l := range lines {
		raw, _ := json.Marshal(l)
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	out, err := publishable(c.scrub(buf.Bytes()), os.TempDir(), c.env.signIn.heldValues())
	if err != nil {
		return fmt.Errorf("capture %w", err)
	}
	if err := os.MkdirAll(corpusDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(corpusDir, sc.name+".jsonl"), out, 0o644)
}

// publishable scrubs the model catalog from out, already scrubbed of scratch paths, and refuses bytes that would
// publish the host's layout, a credential or an email address. Every writer of a committed fixture calls it: marotte
// is public. tempDir is the temp root whose top directory a cut scratch path leaves behind; notesPath, which
// notesBody plants, sits under /var on purpose and is not one. signIn are the sign-in vault's values.
func publishable(out []byte, tempDir string, signIn [][]byte) ([]byte, error) {
	if err := refuseSignInValues(out, signIn); err != nil {
		return nil, err
	}
	for _, bad := range credentialMarkers {
		if i := bytes.Index(out, []byte(bad)); i >= 0 {
			return nil, fmt.Errorf("holds %q at byte %d", bad, i)
		}
	}
	out, err := scrubModels(out)
	if err != nil {
		return nil, err
	}
	paths := bytes.ReplaceAll(out, kasWorkspaceMethods, nil)
	for _, bad := range forbiddenInCapture {
		if i := bytes.Index(paths, []byte(bad)); i >= 0 {
			return nil, fmt.Errorf("holds %q near %q", bad, excerpt(paths, i))
		}
	}
	if top, ok := tempRootTop(tempDir); ok {
		rest := bytes.ReplaceAll(out, []byte(notesPath), nil)
		if i := bytes.Index(rest, []byte(top)); i >= 0 {
			return nil, fmt.Errorf("holds %q near %q", top, excerpt(rest, i))
		}
	}
	if m := emailRe.Find(out); m != nil {
		return nil, fmt.Errorf("holds an email address %q", m)
	}
	return out, nil
}

// tempRootTop is the top directory of the temp root dir, such as "/data/", which a scratch path KAS cut inside the
// temp root leaves behind once scrub cannot match it whole. A temp root under /tmp has none: scrubTemp is /tmp/.
func tempRootTop(dir string) (string, bool) {
	first, _, _ := strings.Cut(strings.TrimPrefix(filepath.Clean(dir), "/"), "/")
	if first == "" || "/"+first+"/" == scrubTemp {
		return "", false
	}
	return "/" + first + "/", true
}

// scrub replaces the scratch paths. The temp root goes last: KAS truncates a long title inside the scratch path, so
// a prefix of it survives the two longer replacements.
func (c *capture) scrub(b []byte) []byte {
	for _, r := range []struct{ from, to string }{{c.work, scrubWork}, {c.home, scrubHome}, {c.chats, scrubChats}, {filepath.Clean(os.TempDir()) + "/", scrubTemp}} {
		b = bytes.ReplaceAll(b, []byte(r.from), []byte(r.to))
		quoted, _ := json.Marshal(r.from)
		b = bytes.ReplaceAll(b, quoted[1:len(quoted)-1], []byte(r.to))
	}
	return b
}

var (
	// modelTagRe is one bracketed tag in a model description; modeltext.Hidden reads [Deprecated]
	// and [Legacy] from these, so the scrub keeps every tag.
	modelTagRe = regexp.MustCompile(`\[[^\]]*\]`)
	// modelStemRe is a word of an id or display name: digits and punctuation split it, and a run of
	// one or two letters (k3, m2.5, 1m) is a version, not a name.
	modelStemRe  = regexp.MustCompile(`\pL{3,}`)
	wordRe       = regexp.MustCompile(`\pL+`)
	jsonStringRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	// genericModelWords are catalog words ordinary prose also uses ("check next"); refusing them
	// would refuse a capture for plain prose.
	genericModelWords = []string{
		"auto", "beta", "coder", "deprecated", "experimental", "internal", "latest", "legacy", "max",
		"mini", "model", "next", "preview", "pro", "thinking",
	}
)

type modelOption struct{ value, name, desc string }

// scrubModels replaces each model the catalog offers, other than Auto, with a placeholder in order of
// first appearance (model-a, "Model A"): every JSON string equal to an option's id, name or
// description becomes the placeholder id, name, or the description's bracketed tags plus the name.
// Upstream retires model ids, and the corpus is public. It refuses a capture that still names an
// offered model.
func scrubModels(b []byte) ([]byte, error) {
	var opts []modelOption
	for line := range bytes.Lines(b) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var v any
		if err := json.Unmarshal(line, &v); err != nil {
			return nil, fmt.Errorf("decode capture line: %w", err)
		}
		collectModelOptions(v, &opts)
	}
	placeholder := map[string]string{}
	placeholders := map[string]bool{}
	replace := map[string]string{}
	set := func(from, to string) {
		// An empty old string would turn every empty JSON string in the capture into a model name.
		if _, taken := replace[from]; from != "" && !taken {
			replace[from] = to
		}
	}
	for _, o := range opts {
		if _, ok := placeholder[o.value]; !ok {
			placeholder[o.value] = "model-" + modelLetters(len(placeholder))
		}
		// Ids are set before any name or description: a catalog may name a model by its id.
		set(o.value, placeholder[o.value])
	}
	for _, o := range opts {
		id := placeholder[o.value]
		name := "Model " + strings.ToUpper(id[len("model-"):])
		placeholders[id], placeholders[strings.ToLower(name)] = true, true
		set(o.desc, strings.Join(append(modelTagRe.FindAllString(o.desc, -1), name), " "))
		set(o.name, name)
	}
	out := jsonStringRe.ReplaceAllFunc(b, func(tok []byte) []byte {
		var s string
		if json.Unmarshal(tok, &s) != nil {
			return tok
		}
		if to, ok := replace[s]; ok {
			return []byte(quoteJSON(to))
		}
		return tok
	})
	return out, refuseModelMentions(out, opts, placeholders)
}

// refuseModelMentions errors when a decoded string in b holds an offered model's id, display name,
// a word of either, or a vendor word from its description, in any case and with no letter right
// before or after it, unless that text is itself a placeholder or a generic word.
func refuseModelMentions(b []byte, opts []modelOption, placeholders map[string]bool) error {
	seen := map[string]bool{}
	var words []string
	add := func(s string) {
		l := strings.ToLower(s)
		if l == "" || seen[l] || placeholders[l] || slices.Contains(genericModelWords, l) {
			return
		}
		seen[l] = true
		words = append(words, regexp.QuoteMeta(l))
	}
	for _, o := range opts {
		add(o.value)
		add(o.name)
		for _, s := range modelStemRe.FindAllString(o.value+" "+o.name, -1) {
			add(s)
		}
		for _, s := range wordRe.FindAllString(o.desc, -1) {
			if isVendorWord(s) {
				add(s)
			}
		}
	}
	if len(words) == 0 {
		return nil
	}
	re := regexp.MustCompile(`(?i)(?:^|\PL)(` + strings.Join(words, "|") + `)(?:$|\PL)`)
	for line := range bytes.Lines(b) {
		var v any
		if json.Unmarshal(line, &v) != nil {
			continue
		}
		for s := range jsonStrings(v) {
			if m := re.FindStringSubmatchIndex(s); m != nil {
				return fmt.Errorf("capture still names an offered model near %q", excerpt([]byte(s), m[2]))
			}
		}
	}
	return nil
}

// isVendorWord reports a description word spelled in mixed case after its first letter (eCorp,
// QuillSoft), the shape of a vendor name; title-case and all-caps description words are ordinary prose.
func isVendorWord(w string) bool {
	r := []rune(w)
	return len(r) >= 3 && slices.ContainsFunc(r[1:], unicode.IsUpper) && slices.ContainsFunc(r, unicode.IsLower)
}

// jsonStrings yields every key and string value under v. The check reads decoded strings so a JSON
// escape such as \n before a word does not hide its word boundary.
func jsonStrings(v any) iter.Seq[string] {
	return func(yield func(string) bool) {
		var walk func(any) bool
		walk = func(v any) bool {
			switch t := v.(type) {
			case string:
				return yield(t)
			case map[string]any:
				for k, child := range t {
					if !yield(k) || !walk(child) {
						return false
					}
				}
			case []any:
				for _, child := range t {
					if !walk(child) {
						return false
					}
				}
			}
			return true
		}
		walk(v)
	}
}

// collectModelOptions appends the options of every model select under v, once per distinct option.
func collectModelOptions(v any, opts *[]modelOption) {
	switch t := v.(type) {
	case map[string]any:
		if list, ok := t["options"].([]any); ok && t["id"] == "model" {
			for _, item := range list {
				m, _ := item.(map[string]any)
				o := modelOption{}
				o.value, _ = m["value"].(string)
				o.name, _ = m["name"].(string)
				o.desc, _ = m["description"].(string)
				if o.value != "" && o.value != marotte.ModelAuto && !slices.Contains(*opts, o) {
					*opts = append(*opts, o)
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(t)) {
			collectModelOptions(t[k], opts)
		}
	case []any:
		for _, child := range t {
			collectModelOptions(child, opts)
		}
	}
}

// modelLetters is i in bijective base 26: a to z, then aa.
func modelLetters(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('a'+(i-1)%26)) + s
	}
	return s
}

// quoteJSON is s as a JSON string without HTML escaping, the form KAS writes.
func quoteJSON(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

func excerpt(b []byte, i int) string {
	lo, hi := max(0, i-60), min(len(b), i+60)
	return string(b[lo:hi])
}

func (l *capLine) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Dir   string          `json:"dir"`
		Frame json.RawMessage `json:"frame"`
	}{l.Dir, l.Frame})
}

// frameView is the part of a recorded frame a precondition reads.
type frameView struct {
	Method string `json:"method"`
	Params struct {
		SessionID marotte.SessionID `json:"sessionId"`
		// JobID, JobKind and JobStatus are a _kiro/job/update's id, kind and status.
		JobID     string `json:"id"`
		JobKind   string `json:"kind"`
		JobStatus string `json:"status"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			ToolCallID    string          `json:"toolCallId"`
			Status        string          `json:"status"`
			Content       json.RawMessage `json:"content"`
			RawOutput     json.RawMessage `json:"rawOutput"`
			ConfigOptions []struct {
				ID           string `json:"id"`
				CurrentValue string `json:"currentValue"`
			} `json:"configOptions"`
			Meta struct {
				Kiro map[string]any `json:"kiro"`
			} `json:"_meta"`
		} `json:"update"`
	} `json:"params"`
}

func (c *capture) inFrames(lane int) []frameView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inFramesLocked(lane)
}

// inFramesLocked is inFrames for a caller holding c.mu.
func (c *capture) inFramesLocked(lane int) []frameView {
	var out []frameView
	for _, l := range c.lines {
		if l.Dir != "in" || !l.isFrame || l.lane != lane {
			continue
		}
		var f frameView
		_ = json.Unmarshal(l.Frame, &f)
		out = append(out, f)
	}
	return out
}

func (f *frameView) kind() string {
	k, _ := f.Params.Update.Meta.Kiro["kind"].(string)
	return k
}

func (f *frameView) metaString(key string) string {
	v, _ := f.meta(key).(string)
	return v
}

// meta is the update's _meta.kiro member key.
func (f *frameView) meta(key string) any { return f.Params.Update.Meta.Kiro[key] }

func (f *frameView) text() string {
	var block struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(f.Params.Update.Content, &block)
	return block.Text
}

// agentText is the agent_message_chunk text from frame from on, joined: KAS splits a reply at any byte.
func agentText(frames []frameView, from int) string {
	var b strings.Builder
	for i := max(from, 0); i < len(frames); i++ {
		if frames[i].Params.Update.SessionUpdate == "agent_message_chunk" {
			b.WriteString(frames[i].text())
		}
	}
	return b.String()
}

// indexOf is the first frame at or after from that match accepts, or -1.
func indexOf(frames []frameView, from int, match func(*frameView) bool) int {
	for i := max(from, 0); i < len(frames); i++ {
		if match(&frames[i]) {
			return i
		}
	}
	return -1
}

func infoKind(kind string) func(*frameView) bool {
	return func(f *frameView) bool {
		return f.Params.Update.SessionUpdate == "session_info_update" && f.kind() == kind
	}
}

func runContentCollection(ctx context.Context, c *capture) error {
	var collect atomic.Bool
	e, err := c.startEngineWith(ctx, &marotte.EngineOpts{ContentCollection: func(context.Context) (marotte.ContentCollection, bool) {
		return marotte.ContentCollection{Enabled: collect.Load(), OptIn: collect.Load()}, true
	}})
	if err != nil {
		return err
	}
	_, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	if err := c.awaitContentCollection(lane, 0, "disabled"); err != nil {
		return fmt.Errorf("after an initialize that sent disabled: %w", err)
	}
	for _, want := range []bool{true, false} {
		from := len(c.inFrames(lane))
		collect.Store(want)
		c.out(lane, map[string]any{
			"method": marotte.MethodContentCollectionSettingsChanged,
			"params": marotte.ContentCollectionSettingsParams(marotte.ContentCollection{Enabled: want, OptIn: want}),
		})
		if _, err := e.RefreshContentCollection(ctx); err != nil {
			return fmt.Errorf("notify %v: %w", want, err)
		}
		value := "disabled"
		if want {
			value = "enabled"
		}
		if err := c.awaitContentCollection(lane, from, value); err != nil {
			return fmt.Errorf("after notifying %v: %w", want, err)
		}
	}
	return nil
}

// awaitContentCollection waits up to 60 s for a config_option_update at or after frame from whose contentCollection
// option is value. One holding another value is skipped: a model-registry broadcast can still carry the old value
// after the notification.
func (c *capture) awaitContentCollection(lane, from int, value string) error {
	const wait = 60 * time.Second
	deadline := time.Now().Add(wait)
	stop := time.AfterFunc(wait, func() {
		c.mu.Lock()
		c.cond.Broadcast()
		c.mu.Unlock()
	})
	defer stop.Stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	last := ""
	for {
		frames := c.inFramesLocked(lane)
		for i := from; i < len(frames); i++ {
			u := &frames[i].Params.Update
			if u.SessionUpdate != "config_option_update" {
				continue
			}
			for _, o := range u.ConfigOptions {
				if o.ID != "contentCollection" {
					continue
				}
				if o.CurrentValue == value {
					return nil
				}
				last = o.CurrentValue
			}
		}
		from = max(from, len(frames))
		if time.Now().After(deadline) {
			if last == "" {
				return fmt.Errorf("no config_option_update reported contentCollection %q", value)
			}
			return fmt.Errorf("the session last reported contentCollection %q, want %q", last, value)
		}
		c.cond.Wait()
	}
}

func runSteer(ctx context.Context, c *capture) error {
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	msgID := ids.NewMessageID()
	steerID := marotte.SteerIDFor(msgID)
	var once sync.Once
	steerErr := make(chan error, 1)
	c.mu.Lock()
	c.onFrame = func(s *bridge.Session, msg *marotte.RPCResponse) {
		var f frameView
		if msg.Method != marotte.MethodSessionUpdate || json.Unmarshal(msg.Params, &f.Params) != nil || f.Params.Update.SessionUpdate != "tool_call" {
			return
		}
		once.Do(func() {
			go func() {
				_, err := c.call(ctx, s, lane, marotte.MethodSessionSteer, map[string]any{
					marotte.KeySessionID: s.SessionID(),
					"message":            "Also say how many lines the file has.",
					"messageId":          msgID,
				})
				steerErr <- err
			}()
		})
	}
	c.mu.Unlock()
	if err := c.prompt(ctx, s, lane, "Read the file notes.txt in the workspace with your file-reading tool, then summarize it in one sentence."); err != nil {
		return err
	}
	c.mu.Lock()
	c.onFrame = nil
	c.mu.Unlock()
	select {
	case err := <-steerErr:
		if err != nil {
			return fmt.Errorf("steer: %w", err)
		}
	default:
		return errors.New("the turn made no tool call to steer on")
	}
	live := c.inFrames(lane)
	queued := indexOf(live, 0, func(f *frameView) bool { return infoKind("steering_queued")(f) && f.metaString("messageId") == steerID })
	injected := indexOf(live, queued, func(f *frameView) bool {
		return infoKind("steering_injected")(f) && f.metaString("messageId") == steerID
	})
	marker := injected >= 0 && strings.Contains(agentText(live, injected), "[STEERING "+steerID)
	end := indexOf(live, 0, infoKind("turn_end"))
	cleared := indexOf(live, end, infoKind("steering_cleared"))
	if queued < 0 || injected < 0 || !marker || cleared < 0 {
		return fmt.Errorf("live half: steering_queued %d, steering_injected %d, [STEERING marker after it %t, steering_cleared after turn_end %d", queued, injected, marker, cleared)
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		if indexOf(replay, 0, func(f *frameView) bool {
			return f.Params.Update.SessionUpdate == "user_message_chunk" && f.metaString("source") == "steer"
		}) < 0 {
			return errors.New("replay holds no user_message_chunk with source steer")
		}
		return nil
	})
}

// reopenAndCheck closes s and loads its id on the same engine, then runs check on the replay.
func (c *capture) reopenAndCheck(ctx context.Context, e *bridge.Engine, s *bridge.Session, lane int, check func([]frameView) error) error {
	if err := c.closeSession(ctx, s, lane); err != nil {
		return err
	}
	if err := c.loadSession(ctx, e, s.SessionID()); err != nil {
		return err
	}
	return check(c.inFrames(c.lanes))
}

func runCompact(ctx context.Context, c *capture) error {
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	for _, word := range []string{"alpha", "beta"} {
		if err := c.prompt(ctx, s, lane, "Reply with the single word "+word+" and nothing else."); err != nil {
			return err
		}
	}
	resp, err := c.call(ctx, s, lane, marotte.MethodSessionCompact, map[string]any{marotte.KeySessionID: s.SessionID()})
	if err != nil {
		return fmt.Errorf("compact: %w", err)
	}
	var result struct {
		Success bool `json:"success"`
	}
	if json.Unmarshal(resp.Result, &result) != nil || !result.Success {
		return fmt.Errorf("compact answered %s", resp.Result)
	}
	if indexOf(c.inFrames(lane), 0, infoKind("summarization_completed")) < 0 {
		return errors.New("no summarization_completed before the compact's answer")
	}
	if err := c.prompt(ctx, s, lane, "Reply with the single word gamma and nothing else."); err != nil {
		return err
	}
	id := s.SessionID()
	if err := c.closeSession(ctx, s, lane); err != nil {
		return err
	}
	e.Stop()
	<-e.Done()
	fresh, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	if err := c.loadSession(ctx, fresh, id); err != nil {
		return err
	}
	replay := c.inFrames(c.lanes)
	sep := indexOf(replay, 0, infoKind("summarization_separator"))
	if sep < 0 || indexOf(replay, sep, infoKind("summary_message")) < 0 {
		return fmt.Errorf("replay: summarization_separator at %d, no summary_message after it", sep)
	}
	return nil
}

// inTurnThreshold sits below marotte's settings range, so the turn's first read of ledger.txt crosses it.
const (
	inTurnThreshold = 1
	bigFileLines    = 300
	inTurnSteer     = "Also name the last line's number."
)

// runCompactInTurn records KAS's own in-turn compaction with rows persisted into the session while it runs, the
// shape a workflow step's send_message gives a busy chat.
func runCompactInTurn(ctx context.Context, c *capture) error {
	var big strings.Builder
	for i := 1; i <= bigFileLines; i++ {
		fmt.Fprintf(&big, "line %04d: the release train leaves on Thursday and the build cache stays warm.\n", i)
	}
	if err := os.WriteFile(filepath.Join(c.work, "ledger.txt"), []byte(big.String()), 0o600); err != nil {
		return err
	}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	lane, attach := c.attach()
	c.out(lane, map[string]any{"method": marotte.MethodSessionNew, "params": map[string]any{"cwd": c.work}})
	s, err := e.NewSession(ctx, &marotte.SessionOpts{Role: marotte.SessionRoleChat, AutoCompactionThreshold: inTurnThreshold}, attach)
	if err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	msgID := ids.NewMessageID()
	var once sync.Once
	steerErr := make(chan error, 1)
	var pressed atomic.Value
	c.mu.Lock()
	c.onFrame = func(s *bridge.Session, msg *marotte.RPCResponse) {
		var f frameView
		if msg.Method != marotte.MethodSessionUpdate || json.Unmarshal(msg.Params, &f.Params) != nil || summarizationStatus(&f) != "running" {
			return
		}
		once.Do(func() {
			go func() {
				_, err := c.call(ctx, s, lane, marotte.MethodSessionSteer, map[string]any{
					marotte.KeySessionID: s.SessionID(), "message": inTurnSteer, "messageId": msgID,
				})
				c.t.Logf("steer during the summary answered: %v", err)
				steerErr <- err
			}()
			go func() {
				resp, err := c.call(ctx, s, lane, marotte.MethodSessionCompact, map[string]any{marotte.KeySessionID: s.SessionID()})
				switch {
				case err != nil:
					pressed.Store(err.Error())
				default:
					pressed.Store(string(resp.Result))
				}
				c.t.Logf("compact during the summary answered: %v", pressed.Load())
			}()
		})
	}
	c.mu.Unlock()
	if err := c.prompt(ctx, s, lane, "Read the file ledger.txt in the workspace with your file-reading tool, then tell me in one sentence what every line says."); err != nil {
		return err
	}
	c.mu.Lock()
	c.onFrame = nil
	c.mu.Unlock()
	c.t.Logf("the prompt answered")
	if summarized := indexOf(c.inFrames(lane), 0, func(f *frameView) bool { return summarizationStatus(f) == "running" }); summarized < 0 {
		return errors.New("the turn crossed no threshold: no summarization running frame")
	}
	select {
	case err := <-steerErr:
		if err != nil {
			return fmt.Errorf("steer: %w", err)
		}
	case <-ctx.Done():
		return fmt.Errorf("the steer sent during the summary never answered: %w", ctx.Err())
	}
	if p, _ := pressed.Load().(string); strings.Contains(p, `"success":true`) {
		return fmt.Errorf("a compact pressed during the in-turn summary answered %s", p)
	}
	live := c.inFrames(lane)
	start := indexOf(live, 0, infoKind("turn_start"))
	running := indexOf(live, start, func(f *frameView) bool { return summarizationStatus(f) == "running" })
	done := indexOf(live, running, func(f *frameView) bool { return summarizationStatus(f) == "success" })
	end := indexOf(live, done, infoKind("turn_end"))
	if start < 0 || running < 0 || done < 0 || end < 0 {
		return fmt.Errorf("live half: turn_start %d, summarization running %d, success %d, turn_end after it %d", start, running, done, end)
	}
	id := s.SessionID()
	if err := c.closeSession(ctx, s, lane); err != nil {
		return err
	}
	e.Stop()
	<-e.Done()
	fresh, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	if err := c.loadSession(ctx, fresh, id); err != nil {
		return err
	}
	replay := c.inFrames(c.lanes)
	sep := indexOf(replay, 0, infoKind("summarization_separator"))
	steered := indexOf(replay, 0, func(f *frameView) bool {
		return f.Params.Update.SessionUpdate == "user_message_chunk" && f.metaString("messageId") == marotte.SteerIDFor(msgID)
	})
	if sep < 0 || steered < 0 {
		return fmt.Errorf("replay: summarization_separator at %d, the steer's row at %d", sep, steered)
	}
	return nil
}

// summarizationStatus is a session_info_update's _meta.kiro.summarization status, or "".
func summarizationStatus(f *frameView) string {
	block, _ := f.Params.Update.Meta.Kiro["summarization"].(map[string]any)
	status, _ := block["status"].(string)
	return status
}

func runDelegate(ctx context.Context, c *capture) error {
	if err := c.writeHook(subagentHook, "SubagentStop", "*", "cat > /dev/null"); err != nil {
		return err
	}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{AutoDelegation: "on"})
	if err != nil {
		return err
	}
	s, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	if err := c.prompt(ctx, s, lane, "Delegate this to a sub-agent rather than doing it yourself: the sub-agent reads notes.txt in the workspace and reports its first line. Then tell me what it reported."); err != nil {
		return err
	}
	live := c.inFrames(lane)
	call := indexOf(live, 0, func(f *frameView) bool {
		return f.Params.Update.SessionUpdate == "tool_call" && f.kind() == "agent-subtask"
	})
	if call < 0 {
		return errors.New("no agent-subtask tool_call: KAS did not delegate")
	}
	callID := live[call].Params.Update.ToolCallID
	if indexOf(live, call, func(f *frameView) bool {
		return f.Params.Update.SessionUpdate == "tool_call_update" && f.Params.Update.ToolCallID == callID &&
			slices.Contains([]string{"completed", "failed"}, f.Params.Update.Status)
	}) < 0 {
		return fmt.Errorf("delegate call %s never reached a terminal update", callID)
	}
	if indexOf(live, call, func(f *frameView) bool {
		return f.Params.Update.SessionUpdate == "agent_message_chunk" && f.metaString("agentSubtaskId") != ""
	}) < 0 {
		return errors.New("no delegate prose stamped agentSubtaskId")
	}
	if indexOf(live, call, hookFrame(subagentHook)) < 0 {
		return fmt.Errorf("no hook_update for the %s SubagentStop hook after the delegate call", subagentHook)
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		if indexOf(replay, 0, func(f *frameView) bool {
			return f.Params.Update.SessionUpdate == "tool_call" && strings.HasSuffix(f.Params.Update.ToolCallID, "-sub-agent-start")
		}) < 0 {
			return errors.New("replay holds no -sub-agent-start tool_call")
		}
		return nil
	})
}

func runJobCheckIn(ctx context.Context, c *capture) error {
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSessionWith(ctx, e, &marotte.SessionOpts{
		Role: marotte.SessionRoleChat, Features: marotte.SessionFeatures{BackgroundJobs: true, BackgroundJobsAutoMove: true},
	})
	if err != nil {
		return err
	}
	if err := c.prompt(ctx, s, lane, "Run the shell command `tail -f /dev/null` with start_in_background set, so it keeps running after your reply. Do not wait for it or check on it. Then reply with the one word: started."); err != nil {
		return err
	}
	// KAS never moves a command that starts with sleep to the background, so the job is a silent tail.
	from := len(c.inFrames(lane))
	checkIn, err := c.awaitFrame(lane, from, checkInBudget, isCheckInRow)
	if err != nil {
		return fmt.Errorf("check-in row: %w", err)
	}
	if _, err := c.awaitFrame(lane, checkIn, turnBudget, infoKind("turn_end")); err != nil {
		return fmt.Errorf("the check-in's wake: %w", err)
	}
	live := c.inFrames(lane)
	if indexOf(live, checkIn, func(f *frameView) bool { return f.metaString("agentInitiatedReason") == "job-end-wake" }) < 0 {
		return errors.New("no job-end-wake content after the check-in row")
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		row := indexOf(replay, 0, isCheckInRow)
		if row < 0 {
			return errors.New("replay holds no check-in row")
		}
		if indexOf(replay, row, func(f *frameView) bool { return f.meta("agentInitiated") == true }) < 0 {
			return errors.New("replay holds no agentInitiated content after the check-in row")
		}
		return nil
	})
}

func runPromptBlocked(ctx context.Context, c *capture) error {
	gate := "if grep -q " + holdWord + "; then echo 'This workspace holds prompts that say " + holdWord + ".' >&2; exit 2; fi"
	if err := c.writeHook(holdHook, "UserPromptSubmit", "", gate); err != nil {
		return err
	}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	var rpcErr *marotte.RPCError
	err = c.prompt(ctx, s, lane, holdWord+": summarize notes.txt in one sentence.")
	if !errors.As(err, &rpcErr) || !bytes.Contains(rpcErr.Data, []byte(`"UserPromptBlockedError"`)) {
		return fmt.Errorf("the held prompt: got %v, want KAS's UserPromptBlockedError", err)
	}
	if err := c.prompt(ctx, s, lane, "Reply with the one word: ready."); err != nil {
		return err
	}
	live := c.inFrames(lane)
	if n := countOf(live, hookFrame(holdHook)); n < 2 {
		return fmt.Errorf("%d hook_update frames for %s, want the blocked and the passed prompt's", n, holdHook)
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		if indexOf(replay, 0, func(f *frameView) bool {
			return f.Params.Update.SessionUpdate == "user_message_chunk" && strings.Contains(f.text(), "ready")
		}) < 0 {
			return errors.New("replay holds no user_message_chunk of the prompt the hook let through")
		}
		return nil
	})
}

// runSteerBlocked records kiro-cli's UserPromptSubmit hook on _session/steer: a blocked steer's -32000 answer and its
// hook_update frames, and a passing steer whose injected content carries the hook's note while the replay's
// displayText keeps the user's words.
func runSteerBlocked(ctx context.Context, c *capture) error {
	gate := "if grep -q " + holdWord + "; then echo 'This workspace holds messages that say " + holdWord + ".' >&2; exit 2; fi; echo '" + steerGateNote + "'"
	if err := c.writeHook(steerGateHook, "UserPromptSubmit", "", gate); err != nil {
		return err
	}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	blockedID, passID := ids.NewMessageID(), ids.NewMessageID()
	var once sync.Once
	steerErrs := make(chan [2]error, 1)
	var blockedFrom atomic.Int64
	var steered atomic.Bool
	c.mu.Lock()
	c.onFrame = func(s *bridge.Session, msg *marotte.RPCResponse) {
		var f frameView
		if msg.Method != marotte.MethodSessionUpdate || json.Unmarshal(msg.Params, &f.Params) != nil || f.Params.Update.SessionUpdate != "tool_call" {
			return
		}
		once.Do(func() {
			steered.Store(true)
			go func() {
				blockedFrom.Store(int64(len(c.inFrames(lane))))
				var errs [2]error
				for i, st := range []struct{ id, text string }{{blockedID, holdWord + ": also count the words."}, {passID, steerPassText}} {
					_, errs[i] = c.call(ctx, s, lane, marotte.MethodSessionSteer, map[string]any{
						marotte.KeySessionID: s.SessionID(), "message": st.text, "messageId": st.id,
					})
				}
				steerErrs <- errs
			}()
		})
	}
	c.mu.Unlock()
	if err := c.prompt(ctx, s, lane, "Read the file notes.txt in the workspace with your file-reading tool, then summarize it in one sentence."); err != nil {
		return err
	}
	c.mu.Lock()
	c.onFrame = nil
	c.mu.Unlock()
	if !steered.Load() {
		return errors.New("the turn made no tool call to steer on")
	}
	var errs [2]error
	select {
	case errs = <-steerErrs:
	case <-ctx.Done():
		return fmt.Errorf("the steers sent on the turn's tool call never returned: %w", ctx.Err())
	}
	var rpcErr *marotte.RPCError
	if !errors.As(errs[0], &rpcErr) || rpcErr.Code != -32000 || !bytes.Contains(rpcErr.Data, []byte(`"UserPromptBlockedError"`)) {
		return fmt.Errorf("the held steer: got %v, want KAS's -32000 UserPromptBlockedError", errs[0])
	}
	if errs[1] != nil {
		return fmt.Errorf("the passing steer: %w", errs[1])
	}
	live := c.inFrames(lane)
	c.t.Logf("hook_update frames for %s after the held steer was sent: %d", steerGateHook, countOf(live[blockedFrom.Load():], hookFrame(steerGateHook)))
	pass := marotte.SteerIDFor(passID)
	if indexOf(live, 0, func(f *frameView) bool {
		return infoKind("steering_injected")(f) && f.metaString("messageId") == pass && f.metaString("content") == steerPassText
	}) < 0 {
		return errors.New("no steering_injected for the passing steer carrying the user's words")
	}
	if indexOf(live, int(blockedFrom.Load()), func(f *frameView) bool {
		hook, _ := f.meta("hook").(map[string]any)
		out, _ := hook["output"].(map[string]any)
		result, _ := out["result"].(map[string]any)
		text, _ := result["output"].(string)
		return hookFrame(steerGateHook)(f) && result["exitCode"] == float64(0) && strings.Contains(text, steerGateNote)
	}) < 0 {
		return fmt.Errorf("no %s hook_update after the held steer whose exit 0 printed its note", steerGateHook)
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		if indexOf(replay, 0, func(f *frameView) bool {
			return f.Params.Update.SessionUpdate == "user_message_chunk" && f.metaString("source") == "steer" &&
				f.metaString("displayText") == steerPassText
		}) < 0 {
			return errors.New("replay holds no steer user_message_chunk whose displayText is the user's words")
		}
		return nil
	})
}

func runTwoWakes(ctx context.Context, c *capture) error {
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSessionWith(ctx, e, &marotte.SessionOpts{
		Role: marotte.SessionRoleChat, Features: marotte.SessionFeatures{BackgroundJobs: true, BackgroundJobsAutoMove: true},
	})
	if err != nil {
		return err
	}
	// Each command opens with echo: KAS never moves a command that starts with sleep to the background.
	if err := c.prompt(ctx, s, lane, "Start two shell commands, each with start_in_background set so it keeps running after your reply: "+
		"`echo first; sleep 30; echo first done` and `echo second; sleep 100; echo second done`. Do not wait for them or check on them. "+
		"Then reply with the one word: started. When a job ends, reply with one short sentence naming it."); err != nil {
		return err
	}
	from := len(c.inFrames(lane))
	wakes := map[string]bool{}
	for len(wakes) < 2 {
		i, err := c.awaitFrame(lane, from, 2*turnBudget, func(f *frameView) bool {
			return f.metaString("agentInitiatedReason") == "job-end-wake" && !wakes[f.metaString("turnId")]
		})
		if err != nil {
			return fmt.Errorf("wake %d: %w", len(wakes)+1, err)
		}
		wakes[c.inFrames(lane)[i].metaString("turnId")] = true
		if from, err = c.awaitFrame(lane, i, turnBudget, infoKind("turn_end")); err != nil {
			return fmt.Errorf("wake %d's turn_end: %w", len(wakes), err)
		}
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		seen := map[string]bool{}
		for i := range replay {
			if replay[i].meta("agentInitiated") == true {
				seen[replay[i].metaString("turnId")] = true
			}
		}
		if len(seen) < 2 {
			return fmt.Errorf("replay holds agentInitiated content of %d turns, want both wakes'", len(seen))
		}
		return nil
	})
}

func runToolHook(ctx context.Context, c *capture) error {
	if err := c.writeHook(toolHook, "PreToolUse", "*", "cat > /dev/null"); err != nil {
		return err
	}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	if err := c.prompt(ctx, s, lane, "Read notes.txt in the workspace and tell me its first line."); err != nil {
		return err
	}
	if indexOf(c.inFrames(lane), 0, hookFrame(toolHook)) < 0 {
		return fmt.Errorf("no hook_update for the %s PreToolUse hook", toolHook)
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		if indexOf(replay, 0, hookFrame(toolHook)) < 0 {
			return fmt.Errorf("replay holds no hook_update for %s", toolHook)
		}
		return nil
	})
}

// runSpecEditorContext cancels the turn once both pulls are answered: they precede the turn's first model call, and a
// whole spec turn would spend credits on frames no test reads.
func runSpecEditorContext(ctx context.Context, c *capture) error {
	if err := os.MkdirAll(filepath.Join(c.work, filepath.Dir(specDemoDoc)), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.work, specDemoDoc), []byte("# Requirements\n\nShow the build time in the footer.\n"), 0o600); err != nil {
		return err
	}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSessionWith(ctx, e, &marotte.SessionOpts{Role: marotte.SessionRoleChat, Mode: "spec"})
	if err != nil {
		return err
	}
	var once sync.Once
	pulled := map[string]bool{}
	c.mu.Lock()
	c.onFrame = func(s *bridge.Session, msg *marotte.RPCResponse) {
		if msg.ID == nil || !strings.HasPrefix(msg.Method, "_kiro/workspace/") {
			return
		}
		c.mu.Lock()
		pulled[msg.Method] = true
		both := len(pulled) == 2
		c.mu.Unlock()
		if both {
			once.Do(func() {
				params := map[string]any{marotte.KeySessionID: s.SessionID()}
				c.out(lane, map[string]any{"method": marotte.MethodCancel, "params": params})
				if err := s.Notify(context.Background(), marotte.MethodCancel, params); err != nil {
					c.t.Logf("session/cancel: %v", err)
				}
			})
		}
	}
	c.mu.Unlock()
	if err := c.prompt(ctx, s, lane, "Plan the footer change described in the demo spec."); err != nil {
		return err
	}
	c.mu.Lock()
	c.onFrame = nil
	c.mu.Unlock()
	for _, m := range []string{"_kiro/workspace/active_file", "_kiro/workspace/currently_open_files"} {
		if indexOf(c.inFrames(lane), 0, func(f *frameView) bool { return f.Method == m }) < 0 {
			return fmt.Errorf("the spec turn sent no %s", m)
		}
	}
	return nil
}

// isCheckInRow is KAS's job check-in row, whose id is job-<id>-check-in-<n> under the notification prefix.
func isCheckInRow(f *frameView) bool {
	return f.Params.Update.SessionUpdate == "user_message_chunk" && strings.Contains(f.metaString("messageId"), "-check-in-")
}

// writeHook writes a workspace command hook as the New hook form does, before the engine that loads it starts.
func (c *capture) writeHook(name, trigger, matcher, command string) error {
	dir := filepath.Join(c.work, ".kiro", "hooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	hook := map[string]any{"name": name, "trigger": trigger, "action": map[string]any{"type": "command", "command": command}, "enabled": true}
	if matcher != "" {
		hook["matcher"] = matcher
	}
	raw, _ := json.Marshal(map[string]any{"version": "v1", "hooks": []any{hook}})
	return os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o600)
}

func hookFrame(name string) func(*frameView) bool {
	return func(f *frameView) bool {
		hook, _ := f.meta("hook").(map[string]any)
		return infoKind("hook_update")(f) && hook["name"] == name
	}
}

func countOf(frames []frameView, match func(*frameView) bool) int {
	n := 0
	for i := range frames {
		if match(&frames[i]) {
			n++
		}
	}
	return n
}

// awaitFrame waits up to budget for a frame at or after from on lane that match accepts, and returns its index.
func (c *capture) awaitFrame(lane, from int, budget time.Duration, match func(*frameView) bool) (int, error) {
	deadline := time.Now().Add(budget)
	stop := time.AfterFunc(budget, func() {
		c.mu.Lock()
		c.cond.Broadcast()
		c.mu.Unlock()
	})
	defer stop.Stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		frames := c.inFramesLocked(lane)
		if i := indexOf(frames, from, match); i >= 0 {
			return i, nil
		}
		if time.Now().After(deadline) {
			return -1, fmt.Errorf("no matching frame on lane %d within %s", lane, budget)
		}
		c.cond.Wait()
	}
}

func runElicit(ctx context.Context, c *capture) error {
	settings := filepath.Join(c.work, ".kiro", "settings")
	if err := os.MkdirAll(settings, 0o755); err != nil {
		return err
	}
	cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		elicitServer: map[string]any{"command": c.env.elicitBin, "args": []string{}},
	}})
	if err := os.WriteFile(filepath.Join(settings, "mcp.json"), cfg, 0o600); err != nil {
		return err
	}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSession(ctx, e)
	if err != nil {
		return err
	}
	if err := c.awaitFrameMentioning(lane, "ask_value", 60*time.Second); err != nil {
		c.t.Logf("elicit: %v; prompting anyway", err)
	}
	if err := c.prompt(ctx, s, lane, "Call the ask_value tool of the "+elicitServer+" MCP server once, then tell me the value it recorded."); err != nil {
		return err
	}
	live := c.inFrames(lane)
	if indexOf(live, 0, func(f *frameView) bool { return f.Method == marotte.MethodElicitationCreate }) < 0 {
		return errors.New("no _kiro/mcp/elicitation request reached the session lane")
	}
	if indexOf(live, 0, func(f *frameView) bool {
		u := &f.Params.Update
		return u.SessionUpdate == "tool_call_update" && u.Status == "completed" &&
			(bytes.Contains(u.Content, []byte(elicitAnswer)) || bytes.Contains(u.RawOutput, []byte(elicitAnswer)))
	}) < 0 {
		return errors.New("no completed tool_call_update echoes the accepted value")
	}
	return nil
}

// awaitFrameMentioning waits for a recorded frame on lane whose bytes hold needle: KAS connects
// MCP servers after the session opens, so a prompt sent at once can find no tool.
func (c *capture) awaitFrameMentioning(lane int, needle string, budget time.Duration) error {
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		found := slices.ContainsFunc(c.lines, func(l *capLine) bool {
			return l.lane == lane && l.Dir == "in" && bytes.Contains(l.Frame, []byte(needle))
		})
		c.mu.Unlock()
		if found {
			return nil
		}
		timer := time.NewTimer(500 * time.Millisecond)
		<-timer.C
	}
	return fmt.Errorf("no frame mentioned %q within %s", needle, budget)
}

// liveKiroCLI is the kiro-cli MAROTTE_LIVE_KIRO_CLI names and the entrypoint pin it must report. It skips when
// the variable is unset, so a caller checks its own opt-in flag first.
func liveKiroCLI(t *testing.T) (bin, pin string) {
	t.Helper()
	bin = os.Getenv("MAROTTE_LIVE_KIRO_CLI")
	if bin == "" {
		t.Skip("MAROTTE_LIVE_KIRO_CLI names no kiro-cli binary")
	}
	pin = pinnedKiroCLI(t)
	checkBinaryVersion(t, bin, pin)
	return bin, pin
}

func pinnedKiroCLI(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := kiroCLIPinRe.FindSubmatch(raw)
	if m == nil {
		t.Fatal(`entrypoint.sh holds no KIRO_CLI_VERSION="..." pin`)
	}
	return string(m[1])
}

func checkBinaryVersion(t *testing.T, bin, pin string) {
	t.Helper()
	probe := exec.CommandContext(t.Context(), bin, "--version")
	kirorelease.SetCommandEnv(probe, os.Environ())
	out, err := probe.Output()
	if err != nil {
		t.Fatalf("%s --version: %v", bin, err)
	}
	if got := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "kiro-cli")); got != pin {
		t.Fatalf("%s is kiro-cli %s; the corpus is captured on the pinned %s only", bin, got, pin)
	}
}

// kasVersion reads @kiro/agent's version from the runtime the pinned kiro-cli at bin unpacked, found as
// kiro-cli finds it.
func kasVersion(t *testing.T, bin, pin string) string {
	t.Helper()
	server := workspace.KASLookupFromEnv().Find(workspace.KiroCLI{Binary: bin, Version: pin}).Server
	if server == "" {
		t.Fatalf("no unpacked agent runtime for kiro-cli %s after an engine start", pin)
	}
	pkgJSON := filepath.Join(filepath.Dir(server), "..", "..", "package.json")
	raw, err := os.ReadFile(pkgJSON)
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &pkg) != nil || pkg.Version == "" {
		t.Fatalf("%s carries no version", pkgJSON)
	}
	return pkg.Version
}

func buildElicitServer(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "kas_elicit_server")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", out, "./testdata/kas_elicit_server")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the elicitation MCP server: %v\n%s", err, msg)
	}
	return out
}

const (
	modelFallbackFixture = "../translate/testdata/configuration_model_fallback.json"
	modelFallbackKRN     = "krn:::setting/modelFallback/"
)

// TestCaptureModelFallbackView rewrites internal/translate/testdata/configuration_model_fallback.json from a signed-in
// engine: the connection view, one model's fallback written at user-synced with its answer and the view after it, two
// writes KAS refuses, and the clearing write. It changes the account's real choice for that model and puts the
// chain it found back before it returns.
func TestCaptureModelFallbackView(t *testing.T) {
	if !*kasCapture {
		t.Skip("-kas-capture not set: the capture writes the account's model fallback and rewrites testdata")
	}
	env := liveCaptureEnv(t)
	c := newCapture(t, &env)
	t.Cleanup(c.shutdown)
	ctx, cancel := context.WithTimeout(t.Context(), turnBudget)
	defer cancel()
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.newSession(ctx, e); err != nil {
		t.Fatal(err)
	}
	catalog := c.awaitModelCatalog(t)
	call := func(method string, params any) map[string]any {
		resp, err := e.Call(ctx, method, params)
		out := map[string]any{"params": params}
		if rpc, refused := errors.AsType[*marotte.RPCError](err); refused {
			out["error"] = rpc
			return out
		}
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		out["result"] = resp.Result
		return out
	}
	getState := func() json.RawMessage {
		got := call("_kiro/configuration/getState", map[string]any{"observer": "connection"})
		raw, ok := got["result"].(json.RawMessage)
		if !ok {
			t.Fatalf("connection getState refused: %v", got["error"])
		}
		return raw
	}
	set := func(model string, value []string) map[string]any {
		return call("_kiro/configuration/set", map[string]any{
			"krn": modelFallbackKRN + model, "value": value, "layer": "user-synced",
		})
	}

	before := getState()
	rows := modelFallbackRows(t, before)
	// Auto routes by itself, so KAS refuses a fallback for it.
	picks := slices.DeleteFunc(slices.Clone(rows), func(r fallbackRow) bool { return r.model == marotte.ModelAuto })
	if len(picks) < 3 {
		t.Fatalf("the connection view states %d modelFallback rows past Auto, want one per served model", len(picks))
	}
	model, target, other := picks[0], picks[1].model, picks[2].model
	t.Cleanup(func() {
		if _, err := e.Call(context.Background(), "_kiro/configuration/set", map[string]any{
			"krn": modelFallbackKRN + model.model, "value": model.account, "layer": "user-synced",
		}); err != nil {
			t.Errorf("put %s's fallback back to %v: %v", model.model, model.account, err)
		}
	})
	fx := map[string]any{
		"note": "_kiro/configuration/getState and set captured from kiro-cli " + env.kiroCLI + " on a signed-in account: the " +
			"connection view, one model's fallback set at user-synced, the view after it, a write naming the model " +
			"itself, a write naming two targets, a write for Auto, and the clearing write.",
		"connection":            before,
		"set":                   set(model.model, []string{target}),
		"connection_configured": getState(),
		"refused_self":          set(model.model, []string{model.model}),
		"refused_two_targets":   set(model.model, []string{target, other}),
		"refused_auto":          set(marotte.ModelAuto, []string{target}),
		"clear":                 set(model.model, []string{}),
	}
	raw, err := json.Marshal(fx)
	if err != nil {
		t.Fatal(err)
	}
	out, err := scrubFallbackCapture(catalog, c.scrub(raw), rows, c.env.signIn.heldValues())
	if err != nil {
		t.Fatal(err)
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, out, "", " "); err != nil {
		t.Fatal(err)
	}
	pretty.WriteByte('\n')
	if err := os.WriteFile(modelFallbackFixture, pretty.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fallbackRow is one modelFallback row of a view: its model and the chain the account layer states (empty when none).
type fallbackRow struct {
	model   string
	account []string
}

func modelFallbackRows(t *testing.T, view json.RawMessage) []fallbackRow {
	t.Helper()
	var v struct {
		Settings []struct {
			KRN           string `json:"krn"`
			Contributions []struct {
				Layer  string `json:"layer"`
				Stated *struct {
					Value json.RawMessage `json:"value"`
				} `json:"stated"`
			} `json:"contributions"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(view, &v); err != nil {
		t.Fatalf("decode the connection view: %v", err)
	}
	var rows []fallbackRow
	for _, s := range v.Settings {
		model, ok := strings.CutPrefix(s.KRN, modelFallbackKRN)
		if !ok {
			continue
		}
		row := fallbackRow{model: model, account: []string{}}
		for _, k := range s.Contributions {
			if k.Layer == "user-synced" && k.Stated != nil {
				if err := json.Unmarshal(k.Stated.Value, &row.account); err != nil {
					t.Fatalf("%s's account chain: %v", model, err)
				}
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// awaitModelCatalog waits up to 60 s for a frame carrying the model catalog and answers the scrubbed frames so far,
// which scrubModels reads the catalog from.
func (c *capture) awaitModelCatalog(t *testing.T) []byte {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		var buf bytes.Buffer
		for _, l := range c.lines {
			buf.Write(l.Frame)
			buf.WriteByte('\n')
		}
		c.mu.Unlock()
		var opts []modelOption
		for line := range bytes.Lines(buf.Bytes()) {
			var v any
			if json.Unmarshal(line, &v) == nil {
				collectModelOptions(v, &opts)
			}
		}
		if len(opts) > 0 {
			return c.scrub(buf.Bytes())
		}
		time.Sleep(time.Second)
	}
	t.Fatal("no model catalog reached the session within 60 s")
	return nil
}

// scrubFallbackCapture replaces each row's model id with scrubModels' placeholder wherever it appears in fx, the
// setting keys and KAS's refusal prose included, then runs publishable over the catalog and fx together, so a model
// the catalog does not name is refused rather than published.
func scrubFallbackCapture(catalog, fx []byte, rows []fallbackRow, signIn [][]byte) ([]byte, error) {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.model)
	}
	list, _ := json.Marshal(ids)
	scrubbed, err := scrubModels(append(slices.Clone(catalog), list...))
	if err != nil {
		return nil, err
	}
	lines := slices.Collect(bytes.Lines(scrubbed))
	var placeholders []string
	if err := json.Unmarshal(lines[len(lines)-1], &placeholders); err != nil || len(placeholders) != len(ids) {
		return nil, fmt.Errorf("map the row models to placeholders: %v", err)
	}
	pairs := make([][2]string, len(ids))
	for i := range ids {
		if !strings.HasPrefix(placeholders[i], "model-") && placeholders[i] != marotte.ModelAuto {
			return nil, fmt.Errorf("row model %d is not in the catalog, so it cannot be scrubbed", i)
		}
		pairs[i] = [2]string{ids[i], placeholders[i]}
	}
	slices.SortFunc(pairs, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
	for _, p := range pairs {
		fx = bytes.ReplaceAll(fx, []byte(p[0]), []byte(p[1]))
	}
	checked, err := publishable(append(append(slices.Clone(catalog), '\n'), fx...), os.TempDir(), signIn)
	if err != nil {
		return nil, fmt.Errorf("capture %w", err)
	}
	checkedLines := slices.Collect(bytes.Lines(checked))
	return bytes.TrimSpace(checkedLines[len(checkedLines)-1]), nil
}

// childRouter puts every frame of a session other than the chat's on the chat's lane, as marotte's router puts a
// sub-agent session's frames on its parent's, so the corpus keeps KAS's pipe order across the chat and its children.
// With the chat's lane closed the frames fall to the engine lane.
type childRouter struct {
	parent atomic.Value // marotte.SessionID
}

func (r *childRouter) Route(h *bridge.FrameHead) marotte.SessionID {
	parent, _ := r.parent.Load().(marotte.SessionID)
	if h.SessionID == "" || h.SessionID == parent {
		return ""
	}
	return parent
}

const jobUpdateMethod = "_kiro/job/update"

func isSubagentJob(f *frameView) bool {
	return f.Method == jobUpdateMethod && f.Params.JobKind == "subagent"
}

// startSubagentChat starts an engine routed by a childRouter and a chat with Background jobs on, the door under which
// KAS opens a sub-agent as its own session.
func (c *capture) startSubagentChat(ctx context.Context) (*bridge.Engine, *bridge.Session, int, error) {
	c.router = &childRouter{}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{AutoDelegation: "on"})
	if err != nil {
		return nil, nil, 0, err
	}
	s, lane, err := c.newSessionWith(ctx, e, &marotte.SessionOpts{
		Role: marotte.SessionRoleChat, Features: marotte.SessionFeatures{BackgroundJobs: true},
	})
	if err != nil {
		return nil, nil, 0, err
	}
	c.router.parent.Store(s.SessionID())
	return e, s, lane, nil
}

// awaitChild is the sub-agent session KAS opened for the chat on lane: the id of its subagent job.
func (c *capture) awaitChild(lane int) (marotte.SessionID, error) {
	i, err := c.awaitFrame(lane, 0, turnBudget, isSubagentJob)
	if err != nil {
		return "", fmt.Errorf("no _kiro/job/update of kind subagent: KAS opened no sub-agent session: %w", err)
	}
	return marotte.SessionID(c.inFrames(lane)[i].Params.JobID), nil
}

// awaitJobEnd waits for the job update that ends job on lane.
func (c *capture) awaitJobEnd(lane int, job marotte.SessionID, budget time.Duration) (int, error) {
	return c.awaitFrame(lane, 0, budget, func(f *frameView) bool {
		return f.Method == jobUpdateMethod && f.Params.JobID == string(job) && f.Params.JobStatus != "running"
	})
}

// promptChild writes a session/prompt to the sub-agent session child through the chat's session, as a redirect does,
// and records KAS's answer, a refusal included.
func (c *capture) promptChild(ctx context.Context, s *bridge.Session, lane int, child marotte.SessionID, text string) {
	params := map[string]any{
		marotte.KeySessionID: child,
		marotte.KeyPrompt:    []map[string]any{{"type": marotte.ContentTypeText, "text": text}},
	}
	req := c.out(lane, map[string]any{"method": marotte.MethodPrompt, "params": params})
	tctx, cancel := context.WithTimeout(ctx, turnBudget)
	defer cancel()
	resp, seq, err := s.PromptAt(tctx, params, nil)
	c.reply(lane, req, resp, seq)
	if err != nil {
		c.t.Logf("redirect prompt to %s: %v", child, err)
	}
}

func runSubagentSession(ctx context.Context, c *capture) error {
	e, s, lane, err := c.startSubagentChat(ctx)
	if err != nil {
		return err
	}
	if err := c.prompt(ctx, s, lane, "Delegate this to a sub-agent rather than doing it yourself: the sub-agent first runs the shell command `sleep 20; echo checked` in the foreground, then reads notes.txt in the workspace and reports its first line. Do not wait for it: reply with the one word: delegated. When it ends, tell me what it reported."); err != nil {
		return err
	}
	child, err := c.awaitChild(lane)
	if err != nil {
		return err
	}
	if _, err := c.awaitFrame(lane, 0, turnBudget, func(f *frameView) bool {
		return f.Params.SessionID == child && f.Params.Update.SessionUpdate == "tool_call"
	}); err != nil {
		return fmt.Errorf("the sub-agent session ran no tool: %w", err)
	}
	c.promptChild(ctx, s, lane, child, "Also report the last line of notes.txt.")
	end, err := c.awaitJobEnd(lane, child, 2*turnBudget)
	if err != nil {
		return fmt.Errorf("the sub-agent job never ended: %w", err)
	}
	if _, err := c.awaitFrame(lane, end, turnBudget, func(f *frameView) bool {
		return f.Params.SessionID == s.SessionID() && infoKind("turn_end")(f)
	}); err != nil {
		return fmt.Errorf("the job end's wake: %w", err)
	}
	return c.reopenAndCheck(ctx, e, s, lane, func(replay []frameView) error {
		if len(replay) == 0 {
			return errors.New("the chat's replay is empty")
		}
		return nil
	})
}

func runSubagentCancel(ctx context.Context, c *capture) error {
	e, s, lane, err := c.startSubagentChat(ctx)
	if err != nil {
		return err
	}
	held := make(chan *marotte.RPCResponse, 1)
	c.holdAsk = func(msg *marotte.RPCResponse) bool {
		var p struct {
			SessionID marotte.SessionID `json:"sessionId"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		if msg.Method != marotte.MethodRequestPermission || p.SessionID == s.SessionID() {
			return false
		}
		select {
		case held <- msg:
			return true
		default:
			return false
		}
	}
	if err := c.prompt(ctx, s, lane, "Delegate this to a sub-agent rather than doing it yourself: the sub-agent runs the shell command `echo cancel-probe` and reports its output. Do not wait for it: reply with the one word: delegated."); err != nil {
		return err
	}
	child, err := c.awaitChild(lane)
	if err != nil {
		return err
	}
	var ask *marotte.RPCResponse
	select {
	case ask = <-held:
	case <-time.After(turnBudget):
		return errors.New("the sub-agent session asked no permission")
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, err := c.call(ctx, s, lane, methodJobCancel, map[string]any{marotte.KeySessionID: s.SessionID(), "jobId": child}); err != nil {
		return fmt.Errorf("cancel the sub-agent job: %w", err)
	}
	if _, err := c.awaitJobEnd(lane, child, turnBudget); err != nil {
		return fmt.Errorf("the cancelled sub-agent job never ended: %w", err)
	}
	// The frames that settle the withdrawn ask, then the ask's late answer.
	time.Sleep(5 * time.Second)
	c.answer(s, lane, ask)
	time.Sleep(3 * time.Second)
	return c.reopenAndCheck(ctx, e, s, lane, func([]frameView) error { return nil })
}

const methodJobCancel = "_kiro/job/cancel"

func runSubagentParentClose(ctx context.Context, c *capture) error {
	e, s, lane, err := c.startSubagentChat(ctx)
	if err != nil {
		return err
	}
	if err := c.prompt(ctx, s, lane, "Delegate this to a sub-agent rather than doing it yourself: the sub-agent runs the shell command `sleep 45; echo finished` in the foreground and reports its output. Do not wait for it: reply with the one word: delegated."); err != nil {
		return err
	}
	child, err := c.awaitChild(lane)
	if err != nil {
		return err
	}
	if _, err := c.awaitFrame(lane, 0, turnBudget, func(f *frameView) bool {
		return f.Params.SessionID == child && f.Method == marotte.MethodRequestPermission
	}); err != nil {
		return fmt.Errorf("the sub-agent session asked no permission for its command: %w", err)
	}
	time.Sleep(3 * time.Second)
	c.mu.Lock()
	c.lanes++
	after := c.lanes
	c.engineLane = after
	c.mu.Unlock()
	if err := c.closeSession(ctx, s, lane); err != nil {
		return err
	}
	// Whatever KAS sends for the child with the chat closed: its frames, its job's end, or nothing.
	if _, err := c.awaitJobEnd(after, child, 90*time.Second); err != nil {
		c.t.Logf("with the chat closed: %v", err)
	}
	reload, attach := c.attach()
	c.out(reload, map[string]any{"method": marotte.MethodSessionLoad, "params": map[string]any{marotte.KeySessionID: s.SessionID(), "cwd": c.work}})
	opts := &marotte.SessionOpts{
		SessionID: string(s.SessionID()), Role: marotte.SessionRoleChat,
		Features: marotte.SessionFeatures{BackgroundJobs: true},
	}
	if _, err := e.LoadSession(ctx, opts, attach); err != nil {
		return fmt.Errorf("session/load: %w", err)
	}
	// The running job updates KAS re-sends on load, if any.
	time.Sleep(10 * time.Second)
	return nil
}

// localTask is the task the creating chat hands its local session, quoted so the corpus can name the child's first
// prompt.
const localTask = "Run the shell command `mkdir -p probe && echo child-ok > probe/out.txt`, then send a message to the session that created you saying: done."

func runLocalSession(ctx context.Context, c *capture) error {
	c.router = &childRouter{}
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		return err
	}
	s, lane, err := c.newSessionWith(ctx, e, &marotte.SessionOpts{
		Role: marotte.SessionRoleChat,
		Features: marotte.SessionFeatures{
			Workflows: true, BackgroundJobs: true, BackgroundJobsAutoMove: true, LocalSessions: true,
		},
	})
	if err != nil {
		return err
	}
	c.router.parent.Store(s.SessionID())
	if err := c.prompt(ctx, s, lane, "Use the create_session tool with location local to start a new session whose prompt is exactly: "+
		localTask+" Do not do the task yourself. Reply with the one word: started."); err != nil {
		return err
	}
	created, err := c.awaitFrame(lane, 0, turnBudget, func(f *frameView) bool {
		return f.Params.SessionID == s.SessionID() && f.Params.Update.SessionUpdate == "tool_call_update" &&
			f.Params.Update.Status == "completed" && bytes.Contains(f.Params.Update.RawOutput, []byte(`"relationshipRecorded"`))
	})
	if err != nil {
		return fmt.Errorf("no create_session completion carrying KAS's creation result: %w", err)
	}
	var out struct {
		SessionID marotte.SessionID `json:"sessionId"`
	}
	if err := json.Unmarshal(c.inFrames(lane)[created].Params.Update.RawOutput, &out); err != nil || out.SessionID == "" {
		return fmt.Errorf("the create_session result names no session: %v", err)
	}
	child := out.SessionID
	asked, err := c.awaitFrame(lane, 0, 2*turnBudget, func(f *frameView) bool {
		return f.Params.SessionID == child && f.Method == marotte.MethodRequestPermission
	})
	if err != nil {
		return fmt.Errorf("the local session asked no permission for its command: %w", err)
	}
	ended, err := c.awaitFrame(lane, asked, 2*turnBudget, func(f *frameView) bool {
		return f.Params.SessionID == child && infoKind("turn_end")(f)
	})
	if err != nil {
		return fmt.Errorf("the local session's wake turn never ended: %w", err)
	}
	if _, err := c.awaitFrame(lane, ended, 2*turnBudget, func(f *frameView) bool {
		return f.Params.SessionID == s.SessionID() && infoKind("turn_end")(f)
	}); err != nil {
		return fmt.Errorf("the local session's message never woke the chat: %w", err)
	}
	if _, err := c.call(ctx, s, lane, marotte.MethodSessionList, map[string]any{"cwd": c.work}); err != nil {
		return fmt.Errorf("session/list: %w", err)
	}
	return c.loadSession(ctx, e, child)
}
