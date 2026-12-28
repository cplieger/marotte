package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

type fakeBridge struct {
	notifCh chan marotte.Notification
	// gen is the engine generation that opened the session (fakeEngine.open).
	gen uint64
	// deliveredSeq drives the sequence a parked settle waits for.
	deliveredSeq uint64
	// loadSeq is the position `session/load` answered at, recorded after the replay frames, as on the wire.
	loadSeq     uint64
	callResults map[string]json.RawMessage
	callErrs    map[string]error
	// callRPCErrs is KAS refusing in band; callErrs is the transport failing.
	callRPCErrs  map[string]*marotte.RPCError
	notifyErrs   map[string]error
	chunksOnCall map[string][]string
	// notifsOnCall are whole frames delivered after a named Call, unstamped (a replay); chunksOnCall stamps its
	// own id, which the own-session screen drops.
	notifsOnCall map[string][]*marotte.RPCResponse
	// blockOn parks Call, after recording it, until the method's channel is closed; blockNotifyOn parks Notify.
	blockOn       map[string]chan struct{}
	blockNotifyOn map[string]chan struct{}
	// blockWriteOn parks Call before its frame is written (writeRequest), the window between the send gate and the
	// engine's write lock.
	blockWriteOn map[string]chan struct{}
	// onCall answers a Call instead of the scripted result, delivering its frames before returning, as KAS does.
	onCall func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool)
	// onCallFails is onCall that may also fail the Call: the transport losing the write or its reply.
	onCallFails func(method string, params map[string]any) (res json.RawMessage, frames []*marotte.RPCResponse, ok bool, err error)
	// onNotify runs once a Notify is written, outside every lock: KAS's answer to a notification it read.
	onNotify func(method string)
	// refuseAfterCall is KAS refusing in band after onCall ran, so frames can fold before the refusal.
	refuseAfterCall map[string]*marotte.RPCError
	// failAfterCall is the transport failing after onCall ran: the words were written, then the reply was lost.
	failAfterCall map[string]error
	// refuseCancelled refuses a Call whose ctx is already done, unwritten, as the engine's request does.
	refuseCancelled bool
	// lateAnswers is KAS's answer to a CallLate whose caller stopped waiting after the write, handed to its late hook.
	lateAnswers map[string]json.RawMessage
	sessionID   string
	modelID     string
	effort      string
	// observedEffort is the level the SESSION reported, not the one asked for.
	observedEffort        string
	thinking              string
	observedThinking      string
	currentMode           string
	catalog               []marotte.SessionModel
	modes                 []marotte.SessionMode
	models                []marotte.SessionModel
	sessionTitle          string
	sessionTitleSetByUser bool
	// policyErrors is what the door's _meta.policyErrors reported.
	policyErrors []marotte.PolicyErrorItem
	// calls is every call the bridge recorded, in order (recordCallLocked): its scripted Calls and its model, effort
	// and thinking applies. The door, Close, EnsureMessaging and HealConfigOption keep their own fields.
	calls callRecord
	// callsChanged is closed and dropped at each recorded call; awaitRecorded waits on it.
	callsChanged chan struct{}
	notifies     []string
	// wire is every request and notification in write order (writeRequest, Notify).
	wire []string
	// abandonedAt is, per blocked method whose caller gave up, how many frames the wire held when it did.
	abandonedAt map[string]int
	// notifyParams holds each Notify's params as JSON, index-aligned with notifies.
	notifyParams []string
	// contentCollectionWrites is every content-collection notification attempted, failed ones included.
	contentCollectionWrites []marotte.ContentCollection
	// configOptionHeals is every "id=value" HealConfigOption was handed, in call order.
	configOptionHeals []string
	// messagingEnsures is every value EnsureMessaging was asked for, in call order, refused ones included;
	// messagingErr refuses the next EnsureMessaging once. observedMessaging is the last ObserveMessaging value.
	messagingEnsures  []bool
	messagingErr      error
	observedMessaging string
	// sessionOpts records what the most recent door was handed, engineOpts the engine it opened on.
	sessionOpts *marotte.SessionOpts
	engineOpts  *marotte.EngineOpts
	// startGate holds a door open, so a session-ready test is not saved by an instantaneous door.
	startGate chan struct{}
	// gateErr is what a door held at startGate answers once the gate opens, as kiro-cli answering a load its own stop
	// cut; nil goes on with the door.
	gateErr error
	// stopGate holds a Close open, as a slow session teardown does.
	stopGate chan struct{}
	// closeErr refuses every Close, leaving the session open.
	closeErr error
	// onCloseStart runs as Close is entered, before stopGate.
	onCloseStart func()
	// onEnsureEffort runs as EnsureEffort is entered, with no lock held.
	onEnsureEffort func()
	// onCloseReturn runs as Close returns, with its error.
	onCloseReturn func(error)
	// onStart runs at the top of the door, so a test can change the world while a session opens.
	onStart func()
	// onTitle runs as SessionTitle is entered, with no lock held: the load's last reads before it goes ready.
	onTitle func()
	// startErr fails every door.
	startErr error
	// loadErr fails every door that names a session, while session/new still opens.
	loadErr error
	// starts counts doors; one factory serves every session, so read it as a delta.
	starts int
	// notifsOnStart is the transcript a session/load replays, pushed before the door returns.
	notifsOnStart []*marotte.RPCResponse
	// withholdReplay holds back that many trailing replay frames, which the load's position still
	// counts, until releaseWithheld delivers them: a load that answered before its replay was read.
	withholdReplay int
	withheld       []*marotte.RPCResponse
	// abandoned is the session/prompt whose ctx ended after its write, as the real session records it, until a wait
	// spends it; unanswered stays for answerAbandonedPrompt.
	abandoned  *fakeAbandonedPrompt
	unanswered *fakeAbandonedPrompt
	mu         sync.Mutex
	// writeMu is the engine's write lock: one frame at a time, a request's commit inside it.
	writeMu sync.Mutex
	// sendMu orders a send against the close: a real bridge reads no frame once stopped.
	sendMu   sync.RWMutex
	responds int
	// respondedIDs are the ACP request ids answered, in order; responses holds each answer.
	respondedIDs []int64
	responses    map[int64]fakeResponse
	// setModelFailures fails the next N SetModel calls.
	setModelFailures int
	// setModelGate holds SetModel, after it is recorded, until it closes or the caller gives up.
	setModelGate chan struct{}
	// supervisedApplied is whether the session took `autopilot: off`, set by Start from opts.Supervised as the real bridge does.
	supervisedApplied bool
	// supervisedAssertFails makes Start refuse the assert, the fail-open a test observes.
	supervisedAssertFails bool
	stopped               bool
	// released is set by Release, which closes the stream at once and confirms the close once stopGate opens.
	released bool
	// onRelease runs once Release closed the stream, as a forward\'s exit follows it; nil for none.
	onRelease func()
	// beforeRelease runs in Release before the stream ends, so its delivered frames are queued at the release.
	beforeRelease            func()
	contentCollectionApplied marotte.ContentCollection
	contentCollectionKnown   bool
	// streamClosed guards the channel close apart from stopped, so endStream ends the stream without claiming a close.
	streamClosed bool
	started      bool
	// messagingHang holds every EnsureMessaging until its context ends, as a wedged set_config_option does.
	messagingHang bool
	// account is the profile an observer's door reports; nil is ungovernedAccount.
	account *fakeAccount
	// noGovernance withholds the governance frame an observer's door delivers, leaving the cache cold.
	noGovernance bool
	// noDoorSeeds withholds the slash menu and steering documents an observer's door delivers.
	noDoorSeeds bool
}

// ungovernedAccount is KAS 2.37.1's profile for an ungoverned account: MCP, web tools, autonomous agents and content
// collection on, the rest off.
var ungovernedAccount = marotte.GovernanceStatePayload{Features: marotte.GovernanceFeatures{
	MCPEnabled: true, WebToolsEnabled: true, AutonomousAgents: true, ContentCollection: true,
}}

// governanceFrame is the `_kiro/governance/state` KAS sends at every session/new, reporting p and, when
// policyInForce, the organization's policy in force.
func governanceFrame(sid string, p marotte.GovernanceStatePayload, policyInForce bool) *marotte.RPCResponse {
	var reason any
	if p.DisabledReason != "" {
		reason = p.DisabledReason
	}
	f := p.Features
	frame := map[string]any{
		"sessionId": sid, "isEnterprise": p.IsEnterprise, "disabledReason": reason,
		"features": map[string]bool{
			"mcpEnabled": f.MCPEnabled, "webToolsEnabled": f.WebToolsEnabled, "usageAnalytics": f.UsageAnalytics,
			"contentCollection": f.ContentCollection, "promptLogging": f.PromptLogging,
			"codeReferenceTracker": f.CodeReferenceTracker, "autonomousAgents": f.AutonomousAgents,
		},
	}
	if policyInForce {
		frame["policyState"] = "in-force"
	}
	params, _ := json.Marshal(frame)
	return &marotte.RPCResponse{JSONRPC: "2.0", Method: methodV3Governance, Params: params}
}

// doorSeedFrames are the slash menu and steering document list KAS sends at every session/new: one builtin command,
// which the menu leaves out, and no documents.
func doorSeedFrames(sid string) []*marotte.RPCResponse {
	commands, _ := json.Marshal(map[string]any{"sessionId": sid, "update": map[string]any{
		"sessionUpdate": "available_commands_update", "availableCommands": []any{map[string]any{
			"name": "clear", "description": "Clear the conversation", "_meta": map[string]any{"kiro": map[string]any{"type": "builtin"}},
		}},
	}})
	documents, _ := json.Marshal(map[string]any{"sessionId": sid, "status": "success", "documents": []any{}})
	return []*marotte.RPCResponse{
		{JSONRPC: "2.0", Method: marotte.MethodSessionUpdate, Params: commands},
		{JSONRPC: "2.0", Method: methodV3SteeringDocs, Params: documents},
	}
}

// fakeAccount is the account profile the fake engine reports at every door, ungovernedAccount until set.
type fakeAccount struct {
	profile       *marotte.GovernanceStatePayload
	policyInForce bool
	mu            sync.Mutex
}

func (a *fakeAccount) set(p marotte.GovernanceStatePayload, policyInForce bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.profile, a.policyInForce = &p, policyInForce
}

func (a *fakeAccount) current() (p marotte.GovernanceStatePayload, policyInForce bool) {
	if a == nil {
		return ungovernedAccount, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.profile == nil {
		return ungovernedAccount, false
	}
	return *a.profile, a.policyInForce
}

// newFakeBridge is an open session, as a door hands one out.
func newFakeBridge() *fakeBridge {
	return &fakeBridge{
		sessionID: "sess_fake-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "_"),
		modelID:   "fake-model",
		notifCh:   make(chan marotte.Notification, 16),
		started:   true,
	}
}

// reopen makes a closed fake a new session handle: a fresh stream, as the engine gives each door. The engine fake
// calls it before attach, since an attached forward may read NotifCh before the door runs.
func (b *fakeBridge) reopen() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		b.stopped, b.streamClosed = false, false
		b.notifCh = make(chan marotte.Notification, 16)
	}
}

// door is the fake's session/new (load false) or session/load: it records the options and, on a load, replays the
// transcript before returning, as KAS does.
func (b *fakeBridge) door(ctx context.Context, so *marotte.SessionOpts, eo *marotte.EngineOpts, load bool) error {
	if b.onStart != nil {
		b.onStart()
	}
	b.mu.Lock()
	gate, gateErr := b.startGate, b.gateErr
	startErr := b.startErr
	if load && b.loadErr != nil {
		startErr = b.loadErr
	}
	b.mu.Unlock()
	if startErr != nil {
		return startErr
	}
	if gate != nil {
		select {
		case <-gate:
			if gateErr != nil {
				return gateErr
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.mu.Lock()
	b.started = true
	b.starts++
	b.sessionOpts, b.engineOpts = so, eo
	if so.SessionID != "" {
		b.sessionID = so.SessionID
	}
	// Mirrors the door recording the accepted assert; false would make every supervised chat look refused.
	b.supervisedApplied = so.Supervised && !b.supervisedAssertFails
	notifs := b.notifsOnStart
	keep := len(notifs) - min(b.withholdReplay, len(notifs))
	governance := !load && so.Role == marotte.SessionRoleObserver && !b.noGovernance
	seeds := !load && so.Role == marotte.SessionRoleObserver && !b.noDoorSeeds
	sid, account := b.sessionID, b.account
	b.mu.Unlock()
	if governance {
		p, inForce := account.current()
		b.deliver(governanceFrame(sid, p, inForce))
	}
	if seeds {
		for _, f := range doorSeedFrames(sid) {
			b.deliver(f)
		}
	}
	if !load {
		return nil
	}
	for _, n := range notifs[:keep] {
		b.deliver(n)
	}
	// After the replay: CallAt's position counts the frames already delivered.
	b.mu.Lock()
	b.withheld = notifs[keep:]
	b.loadSeq = b.deliveredSeq + uint64(len(b.withheld))
	b.mu.Unlock()
	return nil
}

func (b *fakeBridge) releaseWithheld() {
	b.mu.Lock()
	frames := b.withheld
	b.withheld = nil
	b.mu.Unlock()
	for _, n := range frames {
		b.deliver(n)
	}
}

// Zero until a Start names a session.
func (b *fakeBridge) SessionLoadSeq() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loadSeq
}

func (b *fakeBridge) lastSessionOpts() *marotte.SessionOpts {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessionOpts
}

// Read it as a delta.
func (b *fakeBridge) startCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts
}

// isClosed reports whether a Close landed, which also ends the frame stream.
func (b *fakeBridge) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stopped
}

// Close is session/close: the frame stream ends and the session is no longer open. closeErr refuses it.
func (b *fakeBridge) Close(ctx context.Context) (err error) {
	b.mu.Lock()
	gate, refusal, returned, started := b.stopGate, b.closeErr, b.onCloseReturn, b.onCloseStart
	b.mu.Unlock()
	if started != nil {
		started()
	}
	if returned != nil {
		defer func() { returned(err) }()
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if refusal != nil {
		return refusal
	}
	b.end()
	return nil
}

// Release is bridge.Session.Release: the stream ends at the call and the close is confirmed once stopGate opens,
// with nothing returned to the caller. closeErr does not reopen a released session.
func (b *fakeBridge) Release() {
	b.mu.Lock()
	if b.released {
		b.mu.Unlock()
		return
	}
	b.released = true
	gate, hook, before := b.stopGate, b.onRelease, b.beforeRelease
	b.mu.Unlock()
	if before != nil {
		before()
	}
	b.endStream()
	if hook != nil {
		hook()
	}
	confirm := func() {
		b.mu.Lock()
		b.stopped = true
		b.mu.Unlock()
	}
	if gate == nil {
		confirm()
		return
	}
	go func() {
		<-gate
		confirm()
	}()
}

func (b *fakeBridge) Released() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.released
}

// end closes the session's stream as an engine end does: no session/close is written.
func (b *fakeBridge) end() {
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	b.mu.Lock()
	b.stopped = true
	if !b.streamClosed {
		b.streamClosed = true
		close(b.notifCh)
	}
	b.mu.Unlock()
}

func (b *fakeBridge) Open() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.started && !b.stopped && !b.released
}

// endStream ends the frame stream without marking the bridge stopped.
func (b *fakeBridge) endStream() {
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	b.mu.Lock()
	if !b.streamClosed {
		b.streamClosed = true
		close(b.notifCh)
	}
	b.mu.Unlock()
}

// forgetCalls drops the call record, so a test reads only the calls its own act made.
func (b *fakeBridge) forgetCalls() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = nil
}

// errFakePromptNotACall is the fake's copy of the engine refusing a session/prompt asked of a plain call.
var errFakePromptNotACall = errors.New("fake: session/prompt is written only by PromptAt")

func (b *fakeBridge) Call(ctx context.Context, method string, params any) (*marotte.RPCResponse, error) {
	if method == marotte.MethodPrompt {
		return nil, errFakePromptNotACall
	}
	return b.callScript(ctx, method, params, b.deliver, nil)
}

// PromptAt answers the session/prompt from the script, its commit run as the engine runs it (writeRequest).
func (b *fakeBridge) PromptAt(ctx context.Context, params any, commit func() error) (*marotte.RPCResponse, uint64, error) {
	resp, err := b.callScript(ctx, marotte.MethodPrompt, params, b.deliver, commit)
	return resp, b.seqNow(), err
}

// paramsMap is a call's params as a JSON object: a map as given, a typed params struct read back through its JSON,
// nil when they are not a JSON object.
func paramsMap(params any) map[string]any {
	if p, ok := params.(map[string]any); ok {
		return p
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil
	}
	var p map[string]any
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return p
}

// callScript answers one call from the script, pushing the frames it carries through deliver before returning.
func (b *fakeBridge) callScript(
	ctx context.Context, method string, params any, deliver func(*marotte.RPCResponse), commit func() error,
) (*marotte.RPCResponse, error) {
	b.mu.Lock()
	refuse := b.refuseCancelled
	b.mu.Unlock()
	if err := ctx.Err(); refuse && err != nil {
		return nil, fmt.Errorf("%w: %w", marotte.ErrNotWritten, err)
	}
	if err := b.writeRequest(ctx, method, commit); err != nil {
		return nil, err
	}
	p := paramsMap(params)
	deadline, _ := ctx.Deadline()
	b.mu.Lock()
	b.recordCallLocked(fakeCall{method: method, params: p, deadline: deadline})
	if err, ok := b.callErrs[method]; ok {
		b.mu.Unlock()
		return nil, err
	}
	if rpcErr, ok := b.callRPCErrs[method]; ok {
		b.mu.Unlock()
		return refusedCall(rpcErr)
	}
	res := json.RawMessage(`{"stopReason":"end_turn"}`)
	if method == methodKiroWorkflowList {
		// KAS lists no runs as an empty array; a reply without one is a partial list (errRunListPartial).
		res = json.RawMessage(`{"runs":[]}`)
	}
	if method == marotte.MethodSessionContext {
		res = json.RawMessage(`{"success":true}`)
	}
	if r, ok := b.callResults[method]; ok {
		res = r
	}
	chunks := b.chunksOnCall[method]
	frames := b.notifsOnCall[method]
	blocker := b.blockOn[method]
	sessionID := b.sessionID
	hook := b.onCall
	failingHook := b.onCallFails
	refusal := b.refuseAfterCall[method]
	failure := b.failAfterCall[method]
	b.mu.Unlock()
	// The hooks get their own decode, so a hook that edits a typed call's params leaves its record as sent.
	hp := paramsMap(params)
	if hook != nil {
		if r, hooked, ok := hook(method, hp); ok {
			res, frames = r, hooked
		}
	}
	if failingHook != nil {
		r, hooked, ok, err := failingHook(method, hp)
		if err != nil {
			return nil, err
		}
		if ok {
			res, frames = r, hooked
		}
	}
	if refusal != nil {
		return refusedCall(refusal)
	}
	if failure != nil {
		return nil, failure
	}
	// Blocked outside the mutex, so other methods' Calls proceed.
	if blocker != nil {
		select {
		case <-blocker:
		case <-ctx.Done():
			b.mu.Lock()
			if b.abandonedAt == nil {
				b.abandonedAt = map[string]int{}
			}
			b.abandonedAt[method] = len(b.wire)
			b.mu.Unlock()
			if method == marotte.MethodPrompt {
				b.mu.Lock()
				b.abandoned = &fakeAbandonedPrompt{done: make(chan struct{})}
				b.unanswered = b.abandoned
				b.mu.Unlock()
			}
			return nil, ctx.Err()
		}
	}
	// After unlocking, once the Call has begun; notifCh is buffered. Stamped with this bridge's session id, or the own-session screen drops them.
	for _, text := range chunks {
		deliver(newSessionChunkMsg(sessionID, text))
	}
	// Before the return, which the settle barrier relies on.
	for _, f := range frames {
		deliver(f)
	}
	return &marotte.RPCResponse{Result: res}, nil
}

// refusedCall answers an in-band refusal as the engine's Call does (bridge.replyOutcome): the response and an error
// wrapping its RPCError.
func refusedCall(rpcErr *marotte.RPCError) (*marotte.RPCResponse, error) {
	if rpcErr.Code == marotte.RPCCodeSessionBusy {
		return &marotte.RPCResponse{Error: rpcErr}, fmt.Errorf("ACP error %d: %w: %w", rpcErr.Code, marotte.ErrSessionBusy, rpcErr)
	}
	return &marotte.RPCResponse{Error: rpcErr}, fmt.Errorf("ACP error %d: %w", rpcErr.Code, rpcErr)
}

// deliver stamps the next sequence and pushes, as the real read loop does.
func (b *fakeBridge) deliver(msg *marotte.RPCResponse) {
	b.sendMu.RLock()
	defer b.sendMu.RUnlock()
	b.mu.Lock()
	if b.streamClosed {
		b.mu.Unlock()
		return
	}
	b.deliveredSeq++
	seq := b.deliveredSeq
	ch := b.notifCh
	b.mu.Unlock()
	ch <- marotte.Notification{Msg: msg, Seq: seq}
}

type fakeAbandonedPrompt struct {
	done chan struct{}
	seq  uint64
}

// answerAbandonedPrompt is KAS answering the abandoned prompt now, at the position delivered so far.
func (b *fakeBridge) answerAbandonedPrompt() {
	b.mu.Lock()
	p := b.unanswered
	b.unanswered = nil
	seq := b.deliveredSeq
	b.mu.Unlock()
	if p == nil {
		panic("fakeBridge: no abandoned prompt to answer")
	}
	p.seq = seq
	close(p.done)
}

// AwaitAbandonedPrompt mirrors bridge.Session's: the record is spent by the first wait.
func (b *fakeBridge) AwaitAbandonedPrompt(ctx context.Context) (uint64, bool) {
	b.mu.Lock()
	p := b.abandoned
	b.abandoned = nil
	b.mu.Unlock()
	if p == nil {
		return 0, false
	}
	select {
	case <-p.done:
		return p.seq, true
	case <-ctx.Done():
		return 0, false
	}
}

// CallAt is Call plus the read loop position at which the response arrived.
func (b *fakeBridge) CallAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, uint64, error) {
	resp, err := b.Call(ctx, method, params)
	return resp, b.seqNow(), err
}

// CallLate is Call, with lateAnswers[method] handed to late once a written call failed on its caller's ctx.
func (b *fakeBridge) CallLate(
	ctx context.Context, method string, params any, late func(*marotte.RPCResponse, error),
) (*marotte.RPCResponse, error) {
	resp, err := b.Call(ctx, method, params)
	b.mu.Lock()
	answer, ok := b.lateAnswers[method]
	b.mu.Unlock()
	if ok && isCtxErr(err) && !errors.Is(err, marotte.ErrNotWritten) {
		go late(&marotte.RPCResponse{Result: answer}, nil)
	}
	return resp, err
}

// seqNow is the read loop position the fake has delivered up to.
func (b *fakeBridge) seqNow() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.deliveredSeq
}

// paramsFor is the params of the last Call to method, nil for none.
func (b *fakeBridge) paramsFor(method string) map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls.last(method).params
}

func (b *fakeBridge) Notify(ctx context.Context, method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	b.mu.Lock()
	blocker := b.blockNotifyOn[method]
	b.mu.Unlock()
	if blocker != nil {
		select {
		case <-blocker:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	hook, err := b.writeNotify(method, raw)
	if err != nil {
		return err
	}
	if hook != nil {
		hook(method)
	}
	return nil
}

// writeNotify puts a notification on the wire under writeMu, as the engine writes one.
func (b *fakeBridge) writeNotify(method string, raw []byte) (func(string), error) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.notifyErrs[method]; err != nil {
		return nil, err
	}
	b.notifies = append(b.notifies, method)
	b.notifyParams = append(b.notifyParams, string(raw))
	b.wire = append(b.wire, method)
	return b.onNotify, nil
}

// writeRequest is a request's frame going out as the engine writes one: parked on blockWriteOn before the write,
// then its commit and its place on the wire under writeMu, which every Notify also takes.
func (b *fakeBridge) writeRequest(ctx context.Context, method string, commit func() error) error {
	b.mu.Lock()
	gate := b.blockWriteOn[method]
	b.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if commit != nil {
		if err := commit(); err != nil {
			return err
		}
	}
	b.mu.Lock()
	b.wire = append(b.wire, method)
	b.mu.Unlock()
	return nil
}

// wireLog is every request and notification method in the order its frame went out.
func (b *fakeBridge) wireLog() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.wire)
}

func (b *fakeBridge) notified(method string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for i, m := range b.notifies {
		if m == method {
			out = append(out, b.notifyParams[i])
		}
	}
	return out
}

// fakeResponse is one answer a fake session wrote.
type fakeResponse struct {
	result any
	err    error
}

func (b *fakeBridge) Respond(_ context.Context, id int64, result any, err error) error {
	b.mu.Lock()
	b.responds++
	b.respondedIDs = append(b.respondedIDs, id)
	if b.responses == nil {
		b.responses = map[int64]fakeResponse{}
	}
	b.responses[id] = fakeResponse{result: result, err: err}
	b.mu.Unlock()
	return nil
}

func (b *fakeBridge) responseTo(id int64) (fakeResponse, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.responses[id]
	return r, ok
}

func (b *fakeBridge) answeredIDs() []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.respondedIDs)
}

func (b *fakeBridge) respondCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.responds
}

// callLog is the method of every Call the bridge took, in order.
func (b *fakeBridge) callLog() []string {
	return b.record().methods()
}

// record is a copy of the call record. Its params maps are the record's own: read them, never write them.
func (b *fakeBridge) record() callRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

// fakeCall is one call the bridge recorded: its method, its params as a JSON object (paramsMap; a map is the
// caller's own, so readers leave it unchanged) and its context's deadline (zero for none).
type fakeCall struct {
	deadline time.Time
	params   map[string]any
	method   string
}

// callRecord is the Calls a bridge took, in the order it took them.
type callRecord []fakeCall

// methods is each call's method, in order.
func (r callRecord) methods() []string {
	out := make([]string, len(r))
	for i, c := range r {
		out[i] = c.method
	}
	return out
}

// count is how many of the calls were to method.
func (r callRecord) count(method string) int {
	n := 0
	for _, c := range r {
		if c.method == method {
			n++
		}
	}
	return n
}

// has reports whether any call was to method.
func (r callRecord) has(method string) bool {
	return slices.ContainsFunc(r, func(c fakeCall) bool { return c.method == method })
}

// hasParam reports whether any call to method has value at key in its params.
func (r callRecord) hasParam(method, key string, value any) bool {
	return slices.ContainsFunc(r, func(c fakeCall) bool { return c.method == method && c.params[key] == value })
}

// last is the last call to method, the zero fakeCall for none.
func (r callRecord) last(method string) fakeCall {
	for _, c := range slices.Backward(r) {
		if c.method == method {
			return c
		}
	}
	return fakeCall{}
}

// recordCallLocked appends c to the call record and wakes every awaitRecorded. b.mu is held.
func (b *fakeBridge) recordCallLocked(c fakeCall) {
	b.calls = append(b.calls, c)
	if b.callsChanged != nil {
		close(b.callsChanged)
		b.callsChanged = nil
	}
}

// recordAndChange is a copy of the call record and a channel closed at the next recorded call, both read under one
// lock, so every call recorded after the copy closes the channel.
func (b *fakeBridge) recordAndChange() (callRecord, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.callsChanged == nil {
		b.callsChanged = make(chan struct{})
	}
	return slices.Clone(b.calls), b.callsChanged
}

// awaitRecorded waits until cond holds on the call record. It returns the record cond judged last and whether cond
// held on it, false once testsupport.WaitLimit fired first. cond is judged again after each recorded call; calls that
// land together are judged once, on a record that holds each of them. A bridge's calls and its waits run in the same
// synctest bubble or both outside one, since a channel made in a bubble cannot be closed outside it.
func (b *fakeBridge) awaitRecorded(cond func(callRecord) bool) (callRecord, bool) {
	return b.awaitRecordedOr(nil, cond)
}

// awaitRecordedOr is awaitRecorded that also gives up once stop closes.
func (b *fakeBridge) awaitRecordedOr(stop <-chan struct{}, cond func(callRecord) bool) (callRecord, bool) {
	limit := testsupport.WaitLimit()
	for {
		rec, changed := b.recordAndChange()
		if cond(rec) {
			return rec, true
		}
		select {
		case <-changed:
		case <-stop:
			rec = b.record()
			return rec, cond(rec)
		case <-limit:
			rec = b.record()
			return rec, cond(rec)
		}
	}
}

// awaitBridge waits until cond holds on the call record (awaitRecorded) and returns the record it held on; it
// fails the test with what and the calls cond judged last when it never does.
func awaitBridge(t *testing.T, br *fakeBridge, what string, cond func(callRecord) bool) callRecord {
	t.Helper()
	rec, ok := br.awaitRecorded(cond)
	if !ok {
		t.Fatalf("%s; calls = %v", what, rec.methods())
	}
	return rec
}

// waitForCalls waits until the bridge has recorded want Calls to method (awaitRecorded), then fails if the record it
// judged holds any other count: the waits that name an exact count.
func waitForCalls(t *testing.T, br *fakeBridge, method string, want int) {
	t.Helper()
	rec, _ := br.awaitRecorded(func(r callRecord) bool { return r.count(method) >= want })
	if n := rec.count(method); n != want {
		t.Fatalf("bridge received %s %d times, want %d; calls = %v", method, n, want, rec.methods())
	}
}

// deadlineOf is the deadline method's last Call carried, zero for none.
func (b *fakeBridge) deadlineOf(method string) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls.last(method).deadline
}

// setCallResult re-arms one method's reply under the fake's mutex, for use after the bridge runs (openBridge's
// tryLoadSession calls Call concurrently). Assigning the map before openBridge is fine.
func (b *fakeBridge) setCallResult(method string, res json.RawMessage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.callResults == nil {
		b.callResults = map[string]json.RawMessage{}
	}
	b.callResults[method] = res
}

// setBlockOn holds every later call of method open until gate closes or the call's ctx ends, for a bridge already in use.
func (b *fakeBridge) setBlockOn(method string, gate chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blockOn = maps.Clone(b.blockOn)
	if b.blockOn == nil {
		b.blockOn = map[string]chan struct{}{}
	}
	b.blockOn[method] = gate
}

// setCallErr re-arms a transport failure and setCallRPCErr an in-band refusal, under the mutex.
func (b *fakeBridge) setCallErr(method string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.callErrs == nil {
		b.callErrs = map[string]error{}
	}
	b.callErrs[method] = err
}

// clearCallErr lifts setCallErr's failure.
func (b *fakeBridge) clearCallErr(method string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.callErrs, method)
}

// clearCallRPCErr lifts setCallRPCErr's refusal.
func (b *fakeBridge) clearCallRPCErr(method string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.callRPCErrs, method)
}

func (b *fakeBridge) setNotifyErr(method string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.notifyErrs == nil {
		b.notifyErrs = map[string]error{}
	}
	b.notifyErrs[method] = err
}

func (b *fakeBridge) setCallRPCErr(method string, err *marotte.RPCError) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.callRPCErrs == nil {
		b.callRPCErrs = map[string]*marotte.RPCError{}
	}
	b.callRPCErrs[method] = err
}

// setOnCall installs a call hook under the mutex, for a bridge whose background readers already call.
func (b *fakeBridge) setOnCall(hook func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onCall = hook
}

// setStartGate parks every later Start until the returned channel closes.
func (b *fakeBridge) setStartGate(gate chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.startGate = gate
}

func (b *fakeBridge) lastCall() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) == 0 {
		return ""
	}
	return b.calls[len(b.calls)-1].method
}

func (b *fakeBridge) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gen
}

func (b *fakeBridge) openedBy(gen uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gen = gen
}

func (b *fakeBridge) SessionID() marotte.SessionID {
	b.mu.Lock()
	defer b.mu.Unlock()
	return marotte.SessionID(b.sessionID)
}

// SupervisedApplied reports whether the session accepted `autopilot: off`. False by default, the honest zero:
// a refusal-report test sets it itself.
func (b *fakeBridge) SupervisedApplied() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.supervisedApplied
}

func (b *fakeBridge) ModelID() marotte.ModelID {
	b.mu.Lock()
	defer b.mu.Unlock()
	return marotte.ModelID(b.modelID)
}

// CurrentMode is the mode the session ended in, settable to simulate a divergence.
func (b *fakeBridge) CurrentMode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.currentMode
}

// SessionTitle returns whatever a test set, so the adoption guard can be exercised.
func (b *fakeBridge) SessionTitle() string {
	if b.onTitle != nil {
		b.onTitle()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessionTitle
}

func (b *fakeBridge) SessionTitleSetByUser() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessionTitleSetByUser
}

func (b *fakeBridge) PolicyErrors() []marotte.PolicyErrorItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.policyErrors)
}

// Modes and Models are nil by default, a fresh bridge's answer for omitted fields.
func (b *fakeBridge) Modes() []marotte.SessionMode {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.modes
}

func (b *fakeBridge) Catalog() []marotte.SessionModel {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.catalog != nil {
		return b.catalog
	}
	return b.models
}

func (b *fakeBridge) SetModel(ctx context.Context, modelID string) error {
	b.mu.Lock()
	gate := b.setModelGate
	b.recordCallLocked(fakeCall{method: marotte.MethodSetConfigOption, params: map[string]any{"configId": "model", "value": modelID}})
	b.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// Fail the next N swaps.
	if b.setModelFailures > 0 {
		b.setModelFailures--
		return errors.New("fake: model swap refused")
	}
	b.modelID = modelID
	return nil
}

func (b *fakeBridge) EnsureEffort(_ context.Context, level string) error {
	b.mu.Lock()
	hook := b.onEnsureEffort
	b.mu.Unlock()
	if hook != nil {
		hook()
	}
	b.mu.Lock()
	b.effort = level
	b.recordCallLocked(fakeCall{method: marotte.MethodSetConfigOption, params: map[string]any{"configId": "effortLevel", "value": level}})
	b.mu.Unlock()
	return nil
}

// ObserveEffort records the level without a second copy of EnsureEffort's cache rule; the healEffort tests
// assert what the heal decided to call.
func (b *fakeBridge) ObserveEffort(level string) {
	b.mu.Lock()
	b.observedEffort = level
	b.mu.Unlock()
}

func (b *fakeBridge) EnsureThinking(_ context.Context, choice string) error {
	b.mu.Lock()
	b.thinking = choice
	b.recordCallLocked(fakeCall{method: marotte.MethodSetConfigOption, params: map[string]any{"configId": "thinking", "value": choice}})
	b.mu.Unlock()
	return nil
}

func (b *fakeBridge) HealConfigOption(_ context.Context, id, reported string) error {
	b.mu.Lock()
	b.configOptionHeals = append(b.configOptionHeals, id+"="+reported)
	b.mu.Unlock()
	return nil
}

func (b *fakeBridge) ObserveThinking(value string) {
	b.mu.Lock()
	b.observedThinking = value
	b.mu.Unlock()
}

func (b *fakeBridge) EnsureMessaging(ctx context.Context, on bool) error {
	b.mu.Lock()
	b.messagingEnsures = append(b.messagingEnsures, on)
	err, hang := b.messagingErr, b.messagingHang
	b.messagingErr = nil
	b.mu.Unlock()
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return err
}

func (b *fakeBridge) ObserveMessaging(value string) {
	b.mu.Lock()
	b.observedMessaging = value
	b.mu.Unlock()
}

func (b *fakeBridge) messagingAsks() []bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.messagingEnsures)
}

func (b *fakeBridge) refuseNextMessaging(err error) {
	b.mu.Lock()
	b.messagingErr = err
	b.mu.Unlock()
}

// Empty if never told.
func (b *fakeBridge) lastObservedEffort() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.observedEffort
}

// Empty if never called.
func (b *fakeBridge) lastEffort() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.effort
}

func (b *fakeBridge) NotifCh() <-chan marotte.Notification {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.notifCh
}

type testChatStore struct {
	*chat.Store
	db *store.DB
	// ownerScan, when set, rewrites every SessionOwners answer, for a test about a scan's timing or completeness.
	ownerScan func(ctx context.Context, scan chat.OwnerScan) chat.OwnerScan
	// onLookup, when set, runs before every Lookup, for a test that lands a write inside a caller's read.
	onLookup atomic.Pointer[func(id marotte.ChatID)]
	// Lookups counts Lookup calls, for a test about how often the store is read.
	Lookups atomic.Int64
	// Lists and OwnerScans count List and SessionOwners calls: each scans every chat header.
	Lists      atomic.Int64
	OwnerScans atomic.Int64
	// runtime receives the store's broadcasts once wire names it (storeRelay).
	runtime atomic.Pointer[Runtime]
	// mutated runs after each Mutate returns, and beforeDeleteIf before each DeleteIf, for a test that lands a write
	// in another command's window.
	mutated        atomic.Pointer[func(id marotte.ChatID)]
	beforeDeleteIf atomic.Pointer[func(id marotte.ChatID)]
	// mutateFault, when set, fails every Mutate with it and writes nothing, for a test about a header write lost.
	mutateFault atomic.Pointer[error]
	// lookupFault, when set, fails every Lookup with it, for a test about a record that cannot be read.
	lookupFault atomic.Pointer[error]
	// onRecordSubagent, when set, runs before every RecordSubagent, for a test that parks the lane writing a record.
	onRecordSubagent atomic.Pointer[func(child chat.SubagentChild)]
	// tornDown names sessions SessionInTeardown reports in teardown besides the store's own, set through tearDown.
	tornDown   map[string]bool
	tornDownMu sync.Mutex
}

// tearDown makes SessionInTeardown report sessionID, as a chat's retention teardown in progress does.
func (s *testChatStore) tearDown(sessionID string) {
	s.tornDownMu.Lock()
	defer s.tornDownMu.Unlock()
	if s.tornDown == nil {
		s.tornDown = map[string]bool{}
	}
	s.tornDown[sessionID] = true
}

func (s *testChatStore) SessionInTeardown(sessionID string) bool {
	s.tornDownMu.Lock()
	torn := s.tornDown[sessionID]
	s.tornDownMu.Unlock()
	return torn || s.Store.SessionInTeardown(sessionID)
}

func (s *testChatStore) List(ctx context.Context) ([]marotte.ChatHeader, error) {
	s.Lists.Add(1)
	return s.Store.List(ctx)
}

func (s *testChatStore) SessionOwners(ctx context.Context) chat.OwnerScan {
	s.OwnerScans.Add(1)
	scan := s.Store.SessionOwners(ctx)
	if s.ownerScan != nil {
		return s.ownerScan(ctx, scan)
	}
	return scan
}

// testChatRoot holds every test hub's chat directory, created and removed by TestMain.
var (
	testChatRoot string
	testChatSeq  atomic.Int64
)

func newTestChatStore(t testing.TB) *testChatStore {
	t.Helper()
	return newTestChatStoreAt(t, filepath.Join(testChatRoot, strconv.FormatInt(testChatSeq.Add(1), 10)))
}

// newTestChatStoreAt is newTestChatStore on the directory dir, for a test about where the store's directory is.
func newTestChatStoreAt(t testing.TB, dir string) *testChatStore {
	t.Helper()
	s := &testChatStore{db: testsupport.ChatDB(t, dir)}
	st, err := chattest.Open(t, dir, chat.WithBroadcaster(storeRelay{s}))
	if err != nil {
		t.Fatalf("test chat store: %v", err)
	}
	s.Store = st
	return s
}

func (s *testChatStore) database() *store.DB { return s.db }

// storeRelay is the store's broadcaster from construction, forwarding to the runtime wire names. A test seeds the
// store before its runtime exists, and the seed's coalesced header publish reads the broadcaster on a timer, so wire
// must not write the store's field under it.
type storeRelay struct{ s *testChatStore }

func (r storeRelay) Broadcast(ctx context.Context, e marotte.ServerEvent) {
	if h := r.s.runtime.Load(); h != nil {
		h.Broadcast(ctx, e)
	}
}

// wire hands the store the runtime seams the composition root wires after New.
func (s *testChatStore) wire(h *Runtime) {
	s.runtime.Store(h)
	chat.WithLiveTurn(h.TurnLiveAt)(s.Store)
	chat.WithOpenTurns(h.OpenTurns)(s.Store)
}

func (s *testChatStore) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	s.Lookups.Add(1)
	if hook := s.onLookup.Load(); hook != nil {
		(*hook)(id)
	}
	if fault := s.lookupFault.Load(); fault != nil {
		return nil, false, *fault
	}
	return s.Store.Lookup(ctx, id)
}

func (s *testChatStore) Mutate(ctx context.Context, id marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (string, error) {
	if fault := s.mutateFault.Load(); fault != nil {
		return "", *fault
	}
	version, err := s.Store.Mutate(ctx, id, mutate)
	if hook := s.mutated.Load(); hook != nil {
		(*hook)(id)
	}
	return version, err
}

func (s *testChatStore) DeleteIf(ctx context.Context, id marotte.ChatID, record marotte.RecordID, doomed func(*marotte.Chat) bool) ([]string, bool, error) {
	if hook := s.beforeDeleteIf.Load(); hook != nil {
		(*hook)(id)
	}
	return s.Store.DeleteIf(ctx, id, record, doomed)
}

func (s *testChatStore) DeleteDoomed(ctx context.Context, sample chat.DoomedSample, doomed func(*marotte.Chat) bool) (chat.DoomedOutcome, []string, error) {
	if hook := s.beforeDeleteIf.Load(); hook != nil {
		(*hook)(sample.Chat)
	}
	return s.Store.DeleteDoomed(ctx, sample, doomed)
}

// seed writes a header for id through Mutate, staging a chat before the runtime touches it.
func (s *testChatStore) RecordSubagent(ctx context.Context, chatID marotte.ChatID, child *chat.SubagentChild) (chat.SubagentChild, error) {
	if fn := s.onRecordSubagent.Load(); fn != nil {
		(*fn)(*child)
	}
	return s.Store.RecordSubagent(ctx, chatID, child)
}

func (s *testChatStore) seed(tb testing.TB, id marotte.ChatID, fill func(c *marotte.Chat)) {
	tb.Helper()
	if _, err := s.Mutate(tb.Context(), id, func(c *marotte.Chat, _ bool) bool {
		if fill != nil {
			fill(c)
		}
		return true
	}); err != nil {
		tb.Fatalf("seed chat %s: %v", id, err)
	}
}

// Forward runs one session's forward loop in the caller, taking the chat's forward attachment first.
func (bc *bridgeCoordinator) Forward(chatID marotte.ChatID, bridge engineSession) {
	bc.forwardAt(chatID, bridge, bridge.NotifCh(), bc.turns.attachForwardNow(chatID))
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// deleteCmd is the delete_chat a page sends for whatever record holds id now (pressAt).
func deleteCmd(t *testing.T, h *Runtime, id marotte.ChatID) marotte.ClientCommand {
	t.Helper()
	c := pressAt(t.Context(), h.chatStore.(*testChatStore), id)
	if c.Record == "" {
		t.Fatalf("Setup: no record holds %s to delete", id)
	}
	body, err := json.Marshal(map[string]any{"record": c.Record, "bot": c.Bot})
	if err != nil {
		t.Fatal(err)
	}
	return marotte.ClientCommand{Type: marotte.CmdDeleteChat, ChatID: id, Payload: body}
}

// pressAt is the check a delete press makes of whatever record holds id now: its identity and its kind.
func pressAt(ctx context.Context, chats interface {
	Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error)
}, id marotte.ChatID,
) command.DeleteCheck {
	c, found, err := chats.Lookup(ctx, id)
	if err != nil || !found {
		return command.DeleteCheck{}
	}
	return command.DeleteCheck{Record: c.Record, Bot: c.Bot != nil}
}
