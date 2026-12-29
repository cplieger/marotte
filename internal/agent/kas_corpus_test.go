package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// The corpus is internal/translate/testdata/kas, KAS's live answer to marotte's own bridge
// (internal/bridge TestCaptureKASCorpus). Each file is the session lane in order: inbound frames
// verbatim, outbound the capture's own calls and answers, the live half before session/load.
const kasCorpusDir = "../translate/testdata/kas"

// captureWorkDir is the capture's scratch workspace as the harness scrubbed it.
const captureWorkDir = "/work"

type kasLine struct {
	Dir   string          `json:"dir"`
	Frame json.RawMessage `json:"frame"`
}

type kasFrame struct {
	ID     *int64            `json:"id"`
	Method string            `json:"method"`
	Params json.RawMessage   `json:"params"`
	Result json.RawMessage   `json:"result"`
	Error  *marotte.RPCError `json:"error"`
}

func (l kasLine) frame(t *testing.T) kasFrame {
	t.Helper()
	var f kasFrame
	if err := json.Unmarshal(l.Frame, &f); err != nil {
		t.Fatalf("decode frame %s: %v", l.Frame, err)
	}
	return f
}

// kasCorpusFile is one capture split at its outbound session/load: Replay is empty when the
// scenario reopens nothing.
type kasCorpusFile struct {
	Live, Replay []kasLine
}

// loadKASCorpusLines is every line of a capture after its provenance header, in order.
func loadKASCorpusLines(t *testing.T, name string) []kasLine {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(kasCorpusDir, name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(nil, 4<<20)
	sc.Scan()
	var out []kasLine
	for sc.Scan() {
		var l kasLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out = append(out, l)
	}
	return out
}

// recaptureOwed is the captures recorded before marotte declared clientCapabilities.session.compaction: KAS sent
// them the summarization frames marotte no longer reads, so their live half makes no compaction row. Every check that
// reads one leaves them out until they are recorded live again (marotte#3007); their names then leave this set.
var recaptureOwed = map[string]bool{"compact": true, "compact_inturn": true}

// skipOwedRecapture skips a check that reads the compaction row of a capture recorded before the declaration.
func skipOwedRecapture(t *testing.T, name string) {
	t.Helper()
	if recaptureOwed[name] {
		t.Skipf("the %s capture predates the session.compaction declaration: record it again (marotte#3007)", name)
	}
}

// withoutOwedCompactions is projected less its compaction rows when name's capture is owed a re-capture, whose live
// half has none to compare them with.
func withoutOwedCompactions(name string, projected []translate.ProjectedTurn) []translate.ProjectedTurn {
	if !recaptureOwed[name] {
		return projected
	}
	out := make([]translate.ProjectedTurn, len(projected))
	for i, p := range projected {
		p.Entries = slices.DeleteFunc(slices.Clone(p.Entries), func(e marotte.Entry) bool {
			return e.Kind == marotte.EntryKindCompaction
		})
		out[i] = p
	}
	return out
}

func loadKASCorpusFile(t *testing.T, name string) kasCorpusFile {
	t.Helper()
	path := filepath.Join(kasCorpusDir, name+".jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(nil, 4<<20)
	sc.Scan() // the provenance header, which internal/translate's TestKASCorpus_Provenance checks
	var c kasCorpusFile
	replay := false
	for sc.Scan() {
		var l kasLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if l.Dir == "out" && l.frame(t).Method == marotte.MethodSessionLoad {
			replay = true
			continue
		}
		if replay {
			c.Replay = append(c.Replay, l)
		} else {
			c.Live = append(c.Live, l)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return c
}

// projectReplay projects the capture's replayed session/update frames as a chat's load does (replayProjection): the
// frames translate.DecodeSessionUpdate tags as replay reach the chat's projection, which names hook triggers through
// the drive's runtime, and a live frame KAS sends during the load is left out.
func (d *kasDrive) projectReplay(lines []kasLine) []translate.ProjectedTurn {
	t := d.t
	t.Helper()
	workDir := d.workDir
	n := 0
	p := translate.NewEntryProjection(func() string {
		n++
		return fmt.Sprintf("P%d", n)
	}, workDir).ForChat().WithHookTriggers(d.h.hookTriggers)
	for _, l := range lines {
		f := l.frame(t)
		if l.Dir != "in" || f.Method != marotte.MethodSessionUpdate {
			continue
		}
		env, base, ok := translate.DecodeSessionUpdate(f.Params)
		if !ok {
			t.Fatalf("decode replayed update %s", l.Frame)
		}
		if base.Meta.Kiro.Replay {
			p.Ingest(base.Kind, rewriteWorkDir(env.Update, workDir))
		}
	}
	return p.Turns()
}

func rewriteWorkDir(raw []byte, workDir string) []byte {
	raw = bytes.ReplaceAll(raw, []byte(`"`+captureWorkDir+`"`), []byte(`"`+workDir+`"`))
	return bytes.ReplaceAll(raw, []byte(captureWorkDir+"/"), []byte(workDir+"/"))
}

// kasDrive replays a capture's live half into a runtime the way a chat produced it: each outbound
// prompt, steer, compact and ask answer goes through the hub's own command, and the fake engine
// answers the resulting call with the captured frames and reply.
type kasDrive struct {
	t       *testing.T
	h       *Runtime
	cs      *testChatStore
	br      *fakeBridge
	workDir string
	sid     string
	// answers are the capture's replies to marotte's calls and its answers to KAS's requests, by id.
	replies map[int64]json.RawMessage
	// refusals are the capture's error replies to marotte's calls, by id.
	refusals map[int64]*marotte.RPCError
	answers  map[int64]kasFrame
	lines    []kasLine
	// subst rewrites an inbound frame: the capture's prompt tags become the ones this runtime sent.
	subst [][2]string
	// early are the frames before the first prompt, held until the prompt opens the chat's session.
	early []kasLine
	// midTurnPresses are the answers to the captured compacts sent while a turn streamed, in order.
	midTurnPresses []*httptest.ResponseRecorder
	mu             sync.Mutex
	pos            int
	prompts        int
}

const kasChat marotte.ChatID = "c1"

func newKASDrive(t *testing.T, lines []kasLine) *kasDrive {
	t.Helper()
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "notes.txt"),
		[]byte("The release train leaves on Thursday.\nThe build cache lives in /var/cache/build.\nOwners rotate weekly.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, cs, br := newTestHubIn(t, workDir)
	t.Cleanup(func() { shutdownHub(t, h) })
	// A capture's workspace rescan owes the standing a retry when the fake engine's read fails; one firing while settle
	// waits on inflight would add to it during the wait. The drive does not read the standing.
	h.standing.mu.Lock()
	h.standing.retryMin, h.standing.retryMax = time.Hour, time.Hour
	h.standing.mu.Unlock()
	seedChat(t, cs, kasChat)
	d := &kasDrive{
		t: t, h: h, cs: cs, br: br, workDir: workDir, lines: lines,
		replies: map[int64]json.RawMessage{}, refusals: map[int64]*marotte.RPCError{}, answers: map[int64]kasFrame{},
	}
	for _, l := range lines {
		f := l.frame(t)
		if f.ID == nil || f.Method != "" {
			continue
		}
		if l.Dir == "in" {
			d.replies[*f.ID] = f.Result
			if f.Error != nil {
				d.refusals[*f.ID] = f.Error
			}
		} else {
			d.answers[*f.ID] = f
		}
	}
	for _, l := range lines {
		if sid := sessionIDOf(l.frame(t).Params); sid != "" {
			d.sid = sid
			break
		}
	}
	br.mu.Lock()
	br.sessionID = d.sid
	br.onCallFails = d.onCall
	br.mu.Unlock()
	return d
}

func sessionIDOf(params json.RawMessage) string {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(params, &p)
	return p.SessionID
}

func (d *kasDrive) run() {
	t := d.t
	for {
		d.mu.Lock()
		if d.pos >= len(d.lines) {
			d.mu.Unlock()
			break
		}
		l := d.lines[d.pos]
		d.mu.Unlock()
		f := l.frame(t)
		if l.Dir == "in" && f.Method == "" {
			d.mu.Lock()
			d.pos++
			d.mu.Unlock()
			continue
		}
		if l.Dir == "in" {
			d.mu.Lock()
			if d.prompts == 0 {
				d.early = append(d.early, l)
			} else {
				d.deliverLocked(l)
			}
			d.pos++
			d.mu.Unlock()
			continue
		}
		switch f.Method {
		case marotte.MethodPrompt:
			d.prompt(f)
		case marotte.MethodSessionCompact:
			if rec := postCmd(t, d.h, marotte.ClientCommand{Type: marotte.CmdCompact, ChatID: kasChat}); rec.Code != http.StatusOK {
				t.Fatalf("compact = %d %s", rec.Code, rec.Body.String())
			}
			// The press answers while its call runs; the capture's next frame came after KAS answered it.
			waitForWithin(t, 30*time.Second, func() bool { return !chatRecord(t, d.cs, kasChat).Compacting })
		case marotte.MethodSessionClose:
			// What KAS sent on the session after the close, a job the close stopped among it, reached the chat.
			d.mu.Lock()
			for _, l := range d.lines[d.pos+1:] {
				if f := l.frame(t); l.Dir == "in" && f.Method != "" {
					d.deliverLocked(l)
				}
			}
			d.pos = len(d.lines)
			d.mu.Unlock()
			d.settle()
			return
		default:
			d.mu.Lock()
			d.pos++
			d.mu.Unlock()
		}
	}
	d.settle()
}

// settle ends the session, as the capture's close did, and waits for the forward to fold every frame.
func (d *kasDrive) settle() {
	d.br.end()
	joinInflight(d.h)
}

func (d *kasDrive) prompt(f kasFrame) {
	t := d.t
	var p struct {
		Prompt []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if json.Unmarshal(f.Params, &p) != nil || len(p.Prompt) == 0 {
		t.Fatalf("captured prompt carries no text: %s", f.Params)
	}
	d.prompts++
	payload, _ := json.Marshal(map[string]any{"text": p.Prompt[0].Text, "message_id": fmt.Sprintf("m-%d", d.prompts)})
	// The previous turn's close is logged before its holder lets go, so the next prompt may meet it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := postCmd(t, d.h, marotte.ClientCommand{Type: marotte.CmdPrompt, ChatID: kasChat, Payload: payload})
		if rec.Code == http.StatusOK {
			break
		}
		if rec.Code != http.StatusConflict || time.Now().After(deadline) {
			t.Fatalf("prompt = %d %s", rec.Code, rec.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitForWithin(t, 30*time.Second, func() bool { return len(closesOf(t, logOf(t, d.cs, kasChat))) >= d.prompts })
	// KAS may send the turn's closing focus_update after the prompt's answer (kiro-cli 3.10.0, a job running), so it
	// reaches the chat before the chat is waited on.
	d.mu.Lock()
	for ; d.pos < len(d.lines) && d.lines[d.pos].Dir == "in" && turnInactive(t, d.lines[d.pos]); d.pos++ {
		d.deliverLocked(d.lines[d.pos])
	}
	d.mu.Unlock()
	// The close is logged before the run list ends its entry; the capture's next prompt was sent on an idle chat.
	waitForWithin(t, 30*time.Second, func() bool { return !listLive(d.h, kasChat) })
}

// turnInactive reports whether l is a focus_update saying no turn is active.
func turnInactive(t *testing.T, l kasLine) bool {
	var p struct {
		Update struct {
			Meta struct {
				Kiro struct {
					Kind     string `json:"kind"`
					Activity *struct {
						TurnActive bool `json:"turnActive"`
					} `json:"activity"`
				} `json:"kiro"`
			} `json:"_meta"`
		} `json:"update"`
	}
	f := l.frame(t)
	if f.Method != marotte.MethodSessionUpdate || json.Unmarshal(f.Params, &p) != nil {
		return false
	}
	k := p.Update.Meta.Kiro
	return k.Kind == "focus_update" && k.Activity != nil && !k.Activity.TurnActive
}

// onCall answers marotte's call with the capture: a prompt or compact delivers every captured
// frame up to its reply first, as KAS streams a turn before answering, and a captured refusal
// fails the call as the engine's Call does.
func (d *kasDrive) onCall(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
	t := d.t
	switch method {
	case marotte.MethodPrompt, marotte.MethodSessionCompact, marotte.MethodSessionSteer:
	default:
		return nil, nil, false, nil
	}
	d.mu.Lock()
	if d.pos >= len(d.lines) {
		d.mu.Unlock()
		return nil, nil, false, nil
	}
	out := d.lines[d.pos].frame(t)
	if d.lines[d.pos].Dir != "out" || out.Method != method {
		d.mu.Unlock()
		if method == marotte.MethodSessionSteer {
			reply, err := d.steerReply(params)
			return reply, nil, err == nil, err
		}
		return nil, nil, false, nil
	}
	for _, l := range d.early {
		d.deliverLocked(l)
	}
	d.early = nil
	if method == marotte.MethodPrompt {
		if captured := promptTagOfRaw(out.Params); captured != "" {
			d.subst = append(d.subst, [2]string{captured, promptTagOf(params)})
		}
	}
	d.pos++
	d.mu.Unlock()
	reply := d.streamUntilReply(*out.ID)
	if reply.Error != nil {
		_, err := refusedCall(reply.Error)
		return nil, nil, false, err
	}
	return reply.Result, nil, true, nil
}

// steerReply is KAS's captured answer to the steer marotte sent under params' message id: its result, or the refusal
// (a UserPromptSubmit hook's block) failing the call as the engine's Call does.
func (d *kasDrive) steerReply(params map[string]any) (json.RawMessage, error) {
	wire, _ := params["messageId"].(string)
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, l := range d.lines {
		f := l.frame(d.t)
		if l.Dir == "out" && f.Method == marotte.MethodSessionSteer && strings.Contains(string(f.Params), `"messageId":"`+wire+`"`) {
			if refusal, ok := d.refusals[*f.ID]; ok {
				_, err := refusedCall(refusal)
				return nil, err
			}
			return d.replies[*f.ID], nil
		}
	}
	d.t.Errorf("marotte steered with message id %q, which the capture never sent", wire)
	return json.RawMessage(`{"queued":false}`), nil
}

func promptTagOfRaw(params json.RawMessage) string {
	var p map[string]any
	_ = json.Unmarshal(params, &p)
	return promptTagOf(p)
}

func (d *kasDrive) streamUntilReply(id int64) kasFrame {
	t := d.t
	for {
		d.mu.Lock()
		if d.pos >= len(d.lines) {
			d.mu.Unlock()
			t.Fatalf("the capture ends before the reply to request %d", id)
		}
		l := d.lines[d.pos]
		d.pos++
		f := l.frame(t)
		switch {
		case l.Dir == "in" && f.Method == "" && f.ID != nil && *f.ID == id:
			d.mu.Unlock()
			return f
		case l.Dir == "in" && f.Method == "":
			d.mu.Unlock()
		case l.Dir == "in":
			d.deliverLocked(l)
			d.mu.Unlock()
			if f.ID != nil {
				d.answerAsk(f)
			}
		case f.Method == marotte.MethodSessionSteer:
			d.mu.Unlock()
			d.steer(f)
		case f.Method == marotte.MethodSessionCompact:
			d.mu.Unlock()
			// The capture sent it once the frames before it arrived.
			if !d.h.coord.turns.awaitPosition(t.Context(), kasChat, d.br.seqNow()) {
				t.Fatal("the frames before the press never folded")
			}
			rec := postCmd(t, d.h, marotte.ClientCommand{Type: marotte.CmdCompact, ChatID: kasChat})
			d.mu.Lock()
			d.midTurnPresses = append(d.midTurnPresses, rec)
			d.mu.Unlock()
		default:
			d.mu.Unlock()
		}
	}
}

func (d *kasDrive) deliverLocked(l kasLine) {
	raw := rewriteWorkDir(l.Frame, d.workDir)
	for _, s := range d.subst {
		raw = bytes.ReplaceAll(raw, []byte(s[0]), []byte(s[1]))
	}
	var msg marotte.RPCResponse
	if err := json.Unmarshal(raw, &msg); err != nil {
		d.t.Fatalf("decode %s: %v", raw, err)
	}
	d.br.deliver(&msg)
}

// steer sends the captured steer through the chat's own steer command, under the captured id.
func (d *kasDrive) steer(f kasFrame) {
	t := d.t
	var p struct {
		Message   string `json:"message"`
		MessageID string `json:"messageId"`
	}
	_ = json.Unmarshal(f.Params, &p)
	// The capture sent it once the frames before it arrived; the steer's own entries are written beside theirs.
	if !d.h.coord.turns.awaitPosition(t.Context(), kasChat, d.br.seqNow()) {
		t.Fatal("the frames before the steer never folded")
	}
	before := d.br.callCount(marotte.MethodSessionSteer)
	payload, _ := json.Marshal(map[string]any{"text": p.Message, "message_id": p.MessageID})
	if rec := postCmd(t, d.h, marotte.ClientCommand{Type: marotte.CmdSteer, ChatID: kasChat, Payload: payload}); rec.Code != http.StatusOK {
		t.Fatalf("steer = %d %s", rec.Code, rec.Body.String())
	}
	awaitCalls(t, d.br, marotte.MethodSessionSteer, before+1, "no further steer reached the engine")
}

// answerAsk answers a captured permission or elicitation request the way the capture did, through
// the chat's answer command; every other request the runtime answers itself.
func (d *kasDrive) answerAsk(req kasFrame) {
	t := d.t
	ans, ok := d.answers[*req.ID]
	if !ok {
		return
	}
	var cmd marotte.ClientCommand
	switch req.Method {
	case marotte.MethodRequestPermission:
		var r struct {
			Outcome struct {
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(ans.Result, &r)
		payload, _ := json.Marshal(map[string]any{"request_id": *req.ID, "option_id": r.Outcome.OptionID})
		cmd = marotte.ClientCommand{Type: marotte.CmdPermissionResponse, ChatID: kasChat, Payload: payload}
	case marotte.MethodElicitationCreate:
		var r marotte.ElicitationResult
		_ = json.Unmarshal(ans.Result, &r)
		payload, _ := json.Marshal(marotte.ElicitationResponseCommand{RequestID: *req.ID, Action: r.Action, Content: r.Content})
		cmd = marotte.ClientCommand{Type: marotte.CmdElicitationResponse, ChatID: kasChat, Payload: payload}
	default:
		return
	}
	// The runtime registers the ask on its own goroutine, so the answer is retried until it lands. A
	// permission the chat's policy settled itself is already answered.
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := postCmd(t, d.h, cmd)
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "already_answered") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("answer %s %d = %d %s", req.Method, *req.ID, rec.Code, rec.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForWithin(t *testing.T, budget time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(budget)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %s", budget)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestKASCorpus_LiveAndReplayAgree pins that marotte's record of a live session and its own
// projection of KAS's replay of that session agree: a replay of a completely recorded session
// adds nothing, and an entry the record lost comes back looking as it did live.
func TestKASCorpus_LiveAndReplayAgree(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"steer", "steer_blocked", "compact", "compact_inturn", "delegate", "job_check_in", "prompt_blocked", "two_wakes", "tool_hook"} {
		t.Run(name, func(t *testing.T) {
			c := loadKASCorpusFile(t, name)
			d := newKASDrive(t, c.Live)
			d.run()
			log := logOf(t, d.cs, kasChat)
			projected := withoutOwedCompactions(name, d.projectReplay(c.Replay))

			merged, changed := mergeEntries(recordTurnsOf(log, nil), projected, d.sid)
			if changed {
				t.Errorf("the replay of a completely recorded session changed the record:\nrecord:\n%s\nmerged:\n%s",
					dumpEntries(log), dumpMerged(merged))
			}
			blocked := d.hookBlockedSteers()
			for i, lost := range log {
				// KAS saves no steer a hook blocked, so no replay holds one.
				if !restorable(lost.Kind) || blocked[lost.ID] {
					continue
				}
				rest := slices.Delete(slices.Clone(log), i, i+1)
				merged, _ := mergeEntries(recordTurnsOf(rest, nil), projected, d.sid)
				back, ok := restoredInPlace(t, log, projected, merged, lost, d.sid)
				if !ok {
					continue
				}
				back = storedAs(t, d.cs, back)
				settled := slices.ContainsFunc(log, func(e marotte.Entry) bool {
					return e.Kind == marotte.EntryKindToolResult && e.ID == lost.ID+":result"
				})
				if want, got := rendered(t, lost, settled), rendered(t, back, settled); want != got {
					t.Errorf("lost %s %q came back as\n  %s\nwant the live\n  %s", lost.Kind, lost.ID, got, want)
				}
			}
		})
	}
}

// hookBlockedSteers is the steer entry ids whose captured steer KAS answered with a -32000 UserPromptBlockedError.
func (d *kasDrive) hookBlockedSteers() map[string]bool {
	blocked := map[string]bool{}
	for _, l := range d.lines {
		f := l.frame(d.t)
		if l.Dir != "out" || f.Method != marotte.MethodSessionSteer {
			continue
		}
		refusal, ok := d.refusals[*f.ID]
		var data struct {
			ErrorType string `json:"errorType"`
		}
		if !ok || refusal.Code != -32000 || json.Unmarshal(refusal.Data, &data) != nil || data.ErrorType != "UserPromptBlockedError" {
			continue
		}
		var p struct {
			MessageID string `json:"messageId"`
		}
		if err := json.Unmarshal(f.Params, &p); err != nil || p.MessageID == "" {
			d.t.Fatalf("captured steer carries no message id: %s", f.Params)
		}
		blocked[marotte.SteerIDFor(p.MessageID)] = true
	}
	return blocked
}

// storedAs is e as the store keeps it: a restored entry is written through the store, which bounds a large tool
// payload as it bounded the live one.
func storedAs(t *testing.T, cs *testChatStore, e marotte.Entry) marotte.Entry {
	t.Helper()
	const scratch marotte.ChatID = "c-restored"
	if _, ok, _ := cs.Lookup(t.Context(), scratch); !ok {
		seedChat(t, cs, scratch)
	}
	open := entryOf(t, e.Turn, 0, marotte.EntryKindTurnOpen, e.Turn, "", marotte.EntryTurnOpen{})
	if !slices.ContainsFunc(logOf(t, cs, scratch), func(x marotte.Entry) bool { return x.ID == open.ID }) {
		if err := cs.Append(t.Context(), scratch, &open); err != nil {
			t.Fatalf("open the restored entry's turn: %v", err)
		}
	}
	if err := cs.Append(t.Context(), scratch, &e); err != nil {
		t.Fatalf("store the restored %s %q: %v", e.Kind, e.ID, err)
	}
	log := logOf(t, cs, scratch)
	return log[len(log)-1]
}

// restorable is an entry kind the replay carries; turn brackets are the merge's own spine.
func restorable(k marotte.EntryKind) bool {
	switch k {
	case marotte.EntryKindText, marotte.EntryKindToolCall, marotte.EntryKindToolResult,
		marotte.EntryKindCompaction, marotte.EntryKindSteer, marotte.EntryKindTurnWake, marotte.EntryKindJobEnded:
		return true
	default:
	}
	return false
}

// restoredInPlace is lost as the merge gave it back: once, in the turn that held it live, after the turn's head
// (its open and marotte's entries recorded before the first one the replay holds), and ordered against each entry
// KAS replayed as KAS replayed them. marotte's own entries later in the turn are not compared: the replay carries
// nothing that places them. A wake's id is minted by whichever reader filed it, so a wake matches by its turn and
// lane, against the replayed turn the merge pairs with it; any other entry's id is stable and must appear once in
// the whole merge.
func restoredInPlace(t *testing.T, live []marotte.Entry, projected []translate.ProjectedTurn, merged []mergedTurn, lost marotte.Entry, sid string) (marotte.Entry, bool) {
	t.Helper()
	var back marotte.Entry
	var owners []int
	for i, turn := range merged {
		for _, e := range turn.Entries {
			if entryKey(e) != entryKey(lost) {
				continue
			}
			if lost.Kind == marotte.EntryKindTurnWake && e.Turn != lost.Turn {
				continue
			}
			if lost.Kind == marotte.EntryKindTurnWake || e.ID == lost.ID {
				back = e
				owners = append(owners, i)
			}
		}
	}
	if len(owners) != 1 || back.Turn != lost.Turn {
		t.Errorf("lost %s %q: the merge holds it in turns %v, want once in its live turn %s:\n%s",
			lost.Kind, lost.ID, owners, lost.Turn, dumpMerged(merged))
		return back, false
	}
	kasOrder := projectedKeysHolding(projected, entryKey(lost))
	if lost.Kind == marotte.EntryKindTurnWake {
		kasOrder = pairedProjectedKeys(live, projected, lost.Turn, sid)
	}
	if !slices.Contains(kasOrder, entryKey(lost)) {
		t.Errorf("lost %s %q: no replayed turn holds it (KAS order %q)", lost.Kind, lost.ID, kasOrder)
		return back, false
	}
	liveTurn := entryKeys(slices.DeleteFunc(slices.Clone(live), func(e marotte.Entry) bool { return e.Turn != lost.Turn }))
	head := liveTurn[:1+slices.IndexFunc(liveTurn[1:], func(k string) bool { return slices.Contains(kasOrder, k) })]
	got := entryKeys(merged[owners[0]].Entries)
	ok := true
	for _, other := range got {
		var want []string
		switch {
		case other == entryKey(lost):
			continue
		case slices.Contains(kasOrder, other) && slices.Contains(liveTurn, other) &&
			before(kasOrder, other, entryKey(lost)) != before(liveTurn, other, entryKey(lost)):
			// Live and KAS order the pair differently (a turn's close seals a moved job's result after its text), so
			// either side is right.
			continue
		case slices.Contains(kasOrder, other):
			want = kasOrder
		case slices.Contains(head, other):
			want = liveTurn
		default:
			continue
		}
		if before(got, other, entryKey(lost)) != before(want, other, entryKey(lost)) {
			t.Errorf("lost %s %q: came back on the wrong side of %s:\n  %q\nwant the order of\n  %q", lost.Kind, lost.ID, other, got, want)
			ok = false
		}
	}
	return back, ok
}

// projectedKeysHolding is the entry keys of the replayed turn holding key, in KAS order: key names a stable id, which
// one replayed turn holds (a blocked attempt's hook card sits in the next turn, which no record turn pairs with it).
func projectedKeysHolding(projected []translate.ProjectedTurn, key string) []string {
	for _, turn := range projected {
		if keys := entryKeys(turn.Entries); slices.Contains(keys, key) {
			return keys
		}
	}
	return nil
}

// pairedProjectedKeys is the entry keys, in KAS order, of the replayed turn the merge pairs with the live turn.
func pairedProjectedKeys(live []marotte.Entry, projected []translate.ProjectedTurn, turn, sid string) []string {
	record := recordTurnsOf(live, nil)
	recPartner, _ := pairTurns(record, projected, sid)
	for i := range record {
		if record[i].Entries[0].Turn != turn {
			continue
		}
		if j, ok := recPartner[i]; ok {
			return entryKeys(projected[j].Entries)
		}
	}
	return nil
}

func before(keys []string, a, b string) bool {
	return slices.Index(keys, a) < slices.Index(keys, b)
}

// entryKey names an entry within its turn: kind, lane and id, the id left out for a turn's one open, close and wake,
// whose ids each reader mints.
func entryKey(e marotte.Entry) string {
	switch e.Kind {
	case marotte.EntryKindTurnOpen, marotte.EntryKindTurnClose, marotte.EntryKindTurnWake:
		return fmt.Sprintf("%s[%s]", e.Kind, e.Lane)
	default:
	}
	return fmt.Sprintf("%s[%s] %s", e.Kind, e.Lane, e.ID)
}

func entryKeys(entries []marotte.Entry) []string {
	out := make([]string, len(entries))
	for i := range entries {
		out[i] = entryKey(entries[i])
	}
	return out
}

// rendered is what the chat shows of an entry, a hook card's definition file and trigger among it (they decide
// its row and whether a quiet one hides). Left out: a result's title, since the card keeps its
// call's title unless the result settles one, and a settled call's status, since its result's wins (static-src
// settledToolCall); a steer's state, since the replay cannot say whether the model read it.
func rendered(t *testing.T, e marotte.Entry, settled bool) string {
	t.Helper()
	var v any
	switch e.Kind {
	case marotte.EntryKindText:
		var p marotte.EntryText
		decodePayload(t, e, &p)
		v = p.Text
	case marotte.EntryKindToolCall:
		var p marotte.EntryToolCall
		decodePayload(t, e, &p)
		if settled {
			p.Status = ""
		}
		v = []any{p.Title, p.Kind, p.Status, p.Output, p.SourcePath, p.HookTrigger}
	case marotte.EntryKindToolResult:
		var p marotte.EntryToolResult
		decodePayload(t, e, &p)
		if p.Job != nil && p.Job.End == nil {
			// Sealed while its job ran on: what had streamed by then, which KAS replays only as the job's final output.
			p.Output = ""
		}
		v = []any{p.Status, p.Output}
	case marotte.EntryKindCompaction:
		var p marotte.EntryCompaction
		decodePayload(t, e, &p)
		v = p.Summary
	case marotte.EntryKindSteer:
		var p marotte.EntrySteer
		decodePayload(t, e, &p)
		v = []any{p.Text, p.Origin}
	case marotte.EntryKindTurnWake:
		var p marotte.EntryTurnWake
		decodePayload(t, e, &p)
		v = p
	case marotte.EntryKindJobEnded:
		var p marotte.EntryJobEnded
		decodePayload(t, e, &p)
		v = p
	default:
	}
	raw, _ := json.Marshal(map[string]any{"lane": e.Lane, "fields": v})
	return string(raw)
}

func dumpEntries(entries []marotte.Entry) string {
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "  %s %s[%s] %s %s\n", e.Turn, e.Kind, e.Lane, e.ID, e.Payload)
	}
	return b.String()
}

// liveKiro is the _meta.kiro of every captured live session_info_update of kind, in order.
// liveCompletedCompactions is the joined summary text of each live (not replayed) completed compaction_update.
func liveCompletedCompactions(t *testing.T, lines []kasLine) []string {
	t.Helper()
	var out []string
	for _, l := range lines {
		f := l.frame(t)
		if l.Dir != "in" || f.Method != marotte.MethodSessionUpdate {
			continue
		}
		var p struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				Status        string `json:"status"`
				Summary       []struct {
					Text string `json:"text"`
				} `json:"summary"`
				Meta struct {
					Kiro struct {
						Replay bool `json:"replay"`
					} `json:"kiro"`
				} `json:"_meta"`
			} `json:"update"`
		}
		if json.Unmarshal(f.Params, &p) != nil {
			t.Fatalf("decode %s", l.Frame)
		}
		u := p.Update
		if u.SessionUpdate != string(marotte.ACPUpdateCompaction) || u.Status != "completed" || u.Meta.Kiro.Replay {
			continue
		}
		var b strings.Builder
		for _, block := range u.Summary {
			b.WriteString(block.Text)
		}
		out = append(out, b.String())
	}
	return out
}

func liveKiro(t *testing.T, lines []kasLine, kind string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range lines {
		f := l.frame(t)
		if l.Dir != "in" || f.Method != marotte.MethodSessionUpdate {
			continue
		}
		var p struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				Meta          struct {
					Kiro map[string]any `json:"kiro"`
				} `json:"_meta"`
			} `json:"update"`
		}
		if json.Unmarshal(f.Params, &p) != nil {
			t.Fatalf("decode %s", l.Frame)
		}
		if p.Update.SessionUpdate == string(marotte.ACPUpdateSessionInfo) && p.Update.Meta.Kiro["kind"] == kind {
			out = append(out, p.Update.Meta.Kiro)
		}
	}
	return out
}

func entriesOfKind(t *testing.T, log []marotte.Entry, kind marotte.EntryKind) []marotte.Entry {
	t.Helper()
	var out []marotte.Entry
	for _, e := range log {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// TestKASCorpus_DecodesWithoutRefusalOrUnknownKind pins that marotte consumes every frame KAS sent
// it live, refuses none of KAS's requests, and reads each scenario's facts at the level KAS put them.
func TestKASCorpus_DecodesWithoutRefusalOrUnknownKind(t *testing.T) {
	for _, name := range []string{"steer", "steer_blocked", "compact", "compact_inturn", "delegate", "elicit", "job_check_in", "prompt_blocked", "two_wakes", "tool_hook"} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			c := loadKASCorpusFile(t, name)
			d := newKASDrive(t, c.Live)
			d.run()
			for _, bad := range []string{"UNKNOWN kind dropped", "refusing an unexpected peer request"} {
				if strings.Contains(logs.String(), bad) {
					t.Errorf("decoding the live half logged %q:\n%s", bad, logs.String())
				}
			}
			log := logOf(t, d.cs, kasChat)

			completions := liveKiro(t, c.Live, "turn_completion")
			// A blocked prompt opens no KAS turn, so its close has no turn_completion to match.
			closes := slices.DeleteFunc(closesOf(t, log), func(c marotte.EntryTurnClose) bool {
				return c.FailureKind == marotte.FailureKindPromptBlocked
			})
			if len(completions) == 0 || len(closes) != len(completions) {
				t.Fatalf("%d turn_close entries for %d captured turn_completion frames", len(closes), len(completions))
			}
			for i, k := range completions {
				want, _ := k["elapsedTime"].(float64)
				if want <= 0 || closes[i].ElapsedMs != want {
					t.Errorf("turn %d elapsed_ms = %v, want the captured elapsedTime %v", i, closes[i].ElapsedMs, want)
				}
			}
			switch name {
			case "steer":
				checkSteerFacts(t, c.Live, log)
			case "compact":
				skipOwedRecapture(t, name)
				checkCompactionFacts(t, c.Live, log, d)
			case "compact_inturn":
				checkInTurnPressFacts(t, log, d)
				skipOwedRecapture(t, name)
				checkCompactionFacts(t, c.Live, log, d)
				checkInTurnCompactionFacts(t, log)
			case "elicit":
				checkElicitationFacts(t, c.Live, d)
			case "delegate":
				checkHookCard(t, log, "subagent-stop-note", marotte.ToolCompleted)
			case "job_check_in":
				checkCheckInFacts(t, log)
			case "prompt_blocked":
				checkPromptBlockedFacts(t, log)
			}
		})
	}
}

// TestKASCorpus_EditorContextPullsAreAnswered pins the spec_editor_context capture: marotte answers both of KAS's
// editor-context pulls with a result, refusing neither.
func TestKASCorpus_EditorContextPullsAreAnswered(t *testing.T) {
	logs := captureLogs(t)
	c := loadKASCorpusFile(t, "spec_editor_context")
	d := newKASDrive(t, c.Live)
	d.run()
	if strings.Contains(logs.String(), "refusing an unexpected peer request") {
		t.Errorf("decoding the live half refused a request:\n%s", logs.String())
	}
	for _, m := range []string{"_kiro/workspace/active_file", "_kiro/workspace/currently_open_files"} {
		var id *int64
		for _, l := range c.Live {
			if f := l.frame(t); l.Dir == "in" && f.Method == m && f.ID != nil {
				id = f.ID
				break
			}
		}
		if id == nil {
			t.Fatalf("the capture holds no %s pull", m)
		}
		if r, ok := d.br.responseTo(*id); !ok || r.err != nil || r.result == nil {
			t.Errorf("marotte's answer to %s = %+v (answered %t), want a result", m, r, ok)
		}
	}
}

func checkSteerFacts(t *testing.T, live []kasLine, log []marotte.Entry) {
	t.Helper()
	var sent struct {
		Message   string `json:"message"`
		MessageID string `json:"messageId"`
	}
	for _, l := range live {
		if f := l.frame(t); l.Dir == "out" && f.Method == marotte.MethodSessionSteer {
			_ = json.Unmarshal(f.Params, &sent)
		}
	}
	steers := entriesOfKind(t, log, marotte.EntryKindSteer)
	if len(steers) != 1 {
		t.Fatalf("%d steer entries, want the one sent:\n%s", len(steers), dumpEntries(log))
	}
	var p marotte.EntrySteer
	decodePayload(t, steers[0], &p)
	if steers[0].ID != marotte.SteerIDFor(sent.MessageID) || p.Text != sent.Message || p.Origin != marotte.SteerOriginUser || p.State != marotte.SteerStateRead {
		t.Errorf("steer %q = %+v, want id %q, text %q, origin user, state read",
			steers[0].ID, p, marotte.SteerIDFor(sent.MessageID), sent.Message)
	}
}

func checkCompactionFacts(t *testing.T, live []kasLine, log []marotte.Entry, d *kasDrive) {
	t.Helper()
	// KAS summarizes again inside one turn while the context stays over the threshold, so a capture can hold several.
	done := liveCompletedCompactions(t, live)
	if len(done) == 0 {
		t.Fatal("no live completed compaction_update frame")
	}
	compactions := entriesOfKind(t, log, marotte.EntryKindCompaction)
	if len(compactions) != len(done) {
		t.Fatalf("%d compaction entries for %d completed compaction_update frames:\n%s", len(compactions), len(done), dumpEntries(log))
	}
	for i, want := range done {
		// The drive rewrites the work dir in the raw frame, where a quoted path inside the summary is escaped, so the
		// expected summary goes through the same rewrite as JSON.
		raw, err := json.Marshal(want)
		if err != nil || json.Unmarshal(rewriteWorkDir(raw, d.workDir), &want) != nil {
			t.Fatalf("rewrite the work dir in %q", want)
		}
		if want == "" {
			t.Fatalf("captured completed compaction_update %d carries no summary", i)
		}
		var p marotte.EntryCompaction
		decodePayload(t, compactions[i], &p)
		if p.Summary != want {
			t.Errorf("compaction %d summary = %q, want the update's summary %q", i, p.Summary, want)
		}
	}
	if chat := chatRecord(t, d.cs, kasChat); chat.CompactionWatermark == "" {
		t.Errorf("the chat holds no compaction watermark after a compaction")
	}
}

// checkInTurnCompactionFacts reads kiro-cli's own compaction inside a turn: every compaction sits in that turn.
func checkInTurnCompactionFacts(t *testing.T, log []marotte.Entry) {
	t.Helper()
	closes := entriesOfKind(t, log, marotte.EntryKindTurnClose)
	for _, compaction := range entriesOfKind(t, log, marotte.EntryKindCompaction) {
		if len(closes) != 1 || compaction.Turn == "" || compaction.Turn != closes[0].Turn {
			t.Errorf("the compaction is in turn %q, want the one turn's %v", compaction.Turn, closes)
		}
	}
}

// checkInTurnPressFacts reads the turn kiro-cli compacted in, with a steer and a Compact press sent while its summary
// ran: nothing failed, the steer was read, and the press waited for the turn's end, since KAS answers one mid-turn
// with {success: false} before its summary lands.
func checkInTurnPressFacts(t *testing.T, log []marotte.Entry, d *kasDrive) {
	t.Helper()
	if got := entriesOfKind(t, log, marotte.EntryKindCompactionFailed); len(got) != 0 {
		t.Errorf("compaction_failed entries:\n%s\nwant none", dumpEntries(got))
	}
	if steers := entriesOfKind(t, log, marotte.EntryKindSteer); len(steers) != 1 {
		t.Errorf("%d steer entries, want the one sent during the summary:\n%s", len(steers), dumpEntries(log))
	}
	if len(d.midTurnPresses) != 1 {
		t.Fatalf("%d presses during the turn, want the capture's one", len(d.midTurnPresses))
	}
	if rec := d.midTurnPresses[0]; rec.Code != http.StatusOK {
		t.Errorf("the press during the summary = %d %s, want 200: it queues behind the turn", rec.Code, rec.Body.String())
	}
	waitFor(t, func() bool { _, ok := compactionEntryOf(d.h, kasChat); return !ok })
	if n := d.br.callCount(marotte.MethodSessionCompact); n != 1 {
		t.Errorf("compact calls = %d, want the queued press's one, once the turn ended", n)
	}
	if chatRecord(t, d.cs, kasChat).Compacting {
		t.Error("the header still shows a compaction after the summary landed")
	}
}

// checkHookCard pins that a workspace hook's one run is one Hook fired card whose result has status.
func checkHookCard(t *testing.T, log []marotte.Entry, name string, status marotte.ToolStatus) {
	t.Helper()
	var cards []marotte.Entry
	for _, e := range entriesOfKind(t, log, marotte.EntryKindToolCall) {
		var p marotte.EntryToolCall
		decodePayload(t, e, &p)
		if p.Kind == marotte.ToolKindHook && p.Title == "Hook fired: "+name {
			cards = append(cards, e)
		}
	}
	if len(cards) != 1 {
		t.Fatalf("%d Hook fired cards for %s, want the one run:\n%s", len(cards), name, dumpEntries(log))
	}
	var p marotte.EntryToolCall
	decodePayload(t, cards[0], &p)
	if p.Status != status {
		t.Errorf("hook card %q status = %q, want %q", cards[0].ID, p.Status, status)
	}
}

// checkCheckInFacts reads KAS's check-in for a still-running job: the turn it woke is the check-in's, and the
// check-in row is not a steer of the chat.
func checkCheckInFacts(t *testing.T, log []marotte.Entry) {
	t.Helper()
	wakes := entriesOfKind(t, log, marotte.EntryKindTurnWake)
	if len(wakes) != 1 {
		t.Fatalf("%d turn_wake entries, want the check-in's one:\n%s", len(wakes), dumpEntries(log))
	}
	var w marotte.EntryTurnWake
	decodePayload(t, wakes[0], &w)
	if w.Reason != marotte.WakeReasonJobCheckIn {
		t.Errorf("turn_wake reason = %q, want %q", w.Reason, marotte.WakeReasonJobCheckIn)
	}
	if steers := entriesOfKind(t, log, marotte.EntryKindSteer); len(steers) != 0 {
		t.Errorf("steer entries:\n%s\nwant none: the check-in row is KAS's, not the user's", dumpEntries(steers))
	}
}

// checkPromptBlockedFacts reads a prompt a UserPromptSubmit hook blocked: its close says so, its hook card failed,
// and the next prompt, which the hook let through, ran.
func checkPromptBlockedFacts(t *testing.T, log []marotte.Entry) {
	t.Helper()
	closes := closesOf(t, log)
	if len(closes) != 2 || closes[0].FailureKind != marotte.FailureKindPromptBlocked || closes[1].Outcome != marotte.TurnOutcomeCompleted {
		t.Fatalf("turn closes = %+v, want the blocked prompt's then a completed one", closes)
	}
	checkHookCard(t, log[:slices.IndexFunc(log, func(e marotte.Entry) bool { return e.Kind == marotte.EntryKindTurnClose })], "hold-gate", marotte.ToolFailed)
}

func checkElicitationFacts(t *testing.T, live []kasLine, d *kasDrive) {
	t.Helper()
	var req struct {
		Elicitation struct {
			Mode            string                            `json:"mode"`
			Message         string                            `json:"message"`
			RequestedSchema *marotte.ElicitationRequestSchema `json:"requestedSchema"`
		} `json:"elicitation"`
	}
	found := false
	for _, l := range live {
		if f := l.frame(t); l.Dir == "in" && f.Method == marotte.MethodElicitationCreate {
			found = json.Unmarshal(f.Params, &req) == nil
		}
	}
	if !found || req.Elicitation.RequestedSchema == nil {
		t.Fatal("the capture holds no decodable _kiro/mcp/elicitation request with a requestedSchema")
	}
	asks := payloadsOfType[marotte.ElicitationNeededPayload](t, bufferedSince(d.h, 0), marotte.EventElicitationNeeded)
	if len(asks) != 1 {
		t.Fatalf("%d elicitation_needed events, want 1", len(asks))
	}
	got, want := asks[0], req.Elicitation
	gotSchema, _ := json.Marshal(got.RequestedSchema)
	wantSchema, _ := json.Marshal(want.RequestedSchema)
	if got.Mode != cmp.Or(want.Mode, "form") || got.Message != want.Message || string(gotSchema) != string(wantSchema) {
		t.Errorf("elicitation_needed = mode %q message %q schema %s, want mode %q message %q schema %s",
			got.Mode, got.Message, gotSchema, want.Mode, want.Message, wantSchema)
	}
}

// TestKASCorpus_ABlockedPromptsHookStaysWithItsAttempt pins recovery of the prompt_blocked capture, where KAS
// replays the blocked attempt's hook and the accepted prompt's hook ahead of the accepted prompt: the accepted turn
// never pairs with the blocked one, and a lost card returns to the attempt that ran it.
func TestKASCorpus_ABlockedPromptsHookStaysWithItsAttempt(t *testing.T) {
	t.Parallel()
	c := loadKASCorpusFile(t, "prompt_blocked")
	failed, passed := recordedHookCards(t, c.Live)
	d := newKASDrive(t, c.Live)
	d.run()
	log := logOf(t, d.cs, kasChat)
	projected := d.projectReplay(c.Replay)
	turns := recordTurnsOf(log, nil)
	if len(turns) != 2 {
		t.Fatalf("the live record holds %d turns, want the blocked one and the accepted one:\n%s", len(turns), dumpEntries(log))
	}
	for _, tc := range []struct {
		name   string
		record []marotte.Entry
	}{
		{"the accepted turn lost", turns[0].Entries},
		{"the attempt lost its card", slices.Concat(
			slices.DeleteFunc(slices.Clone(turns[0].Entries), func(e marotte.Entry) bool { return e.ID == failed }),
			turns[1].Entries,
		)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged, _ := mergeEntries(recordTurnsOf(tc.record, nil), projected, d.sid)
			if len(merged) != 2 {
				t.Fatalf("merged %d turns, want 2:\n%s", len(merged), dumpMerged(merged))
			}
			blocked, accepted := merged[0].Entries, merged[1].Entries
			if open, _ := turnOpenOf(blocked); open.Prompt == nil || !strings.HasPrefix(open.Prompt.Text, "HOLD:") {
				t.Fatalf("the first merged turn is not the blocked prompt's:\n%s", dumpMerged(merged))
			}
			if c := closesOf(t, blocked); len(c) != 1 || c[0].FailureKind != marotte.FailureKindPromptBlocked {
				t.Errorf("the blocked turn's close = %+v, want its prompt_blocked close alone", c)
			}
			if got := idsOfKind(blocked, marotte.EntryKindToolCall); !slices.Equal(got, []string{failed}) {
				t.Errorf("the blocked turn holds cards %q, want only its own hook %s", got, failed)
			}
			if got := idsOfKind(blocked, marotte.EntryKindText); len(got) != 0 {
				t.Errorf("the blocked turn holds text %q, want none", got)
			}
			if got := idsOfKind(accepted, marotte.EntryKindToolCall); !slices.Equal(got, []string{passed}) {
				t.Errorf("the accepted turn holds cards %q, want only its own hook %s", got, passed)
			}
			if c := closesOf(t, accepted); len(c) != 1 || c[0].Outcome != marotte.TurnOutcomeCompleted {
				t.Errorf("the accepted turn's close = %+v, want one completed close", c)
			}
		})
	}
}

// TestKASCorpus_ALostAttemptsHookGoesToACarrier pins the prompt_blocked capture against a record that lost the
// blocked attempt: its failed hook card never lands under the accepted prompt, and an unprovable card goes into a
// closed carrier ahead of it. A second merge changes nothing.
func TestKASCorpus_ALostAttemptsHookGoesToACarrier(t *testing.T) {
	t.Parallel()
	c := loadKASCorpusFile(t, "prompt_blocked")
	failed, passed := recordedHookCards(t, c.Live)
	d := newKASDrive(t, c.Live)
	d.run()
	log := logOf(t, d.cs, kasChat)
	projected := d.projectReplay(c.Replay)
	turns := recordTurnsOf(log, nil)
	if len(turns) != 2 {
		t.Fatalf("the live record holds %d turns, want the blocked one and the accepted one:\n%s", len(turns), dumpEntries(log))
	}
	for _, tc := range []struct {
		name          string
		record        []marotte.Entry
		carried, kept []string
	}{
		{"only the accepted turn kept", turns[1].Entries, []string{failed}, []string{passed}},
		{"an empty record", nil, []string{failed, passed}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged, _ := mergeEntries(recordTurnsOf(tc.record, nil), projected, d.sid)
			if len(merged) != 2 {
				t.Fatalf("merged %d turns, want a carrier and the accepted turn:\n%s", len(merged), dumpMerged(merged))
			}
			carrier, accepted := merged[0].Entries, merged[1].Entries
			if c := closesOf(t, carrier); len(c) != 1 || !c[0].Carrier {
				t.Errorf("the first turn's close = %+v, want one carrier close", c)
			}
			if got := idsOfKind(carrier, marotte.EntryKindToolCall); !slices.Equal(got, tc.carried) {
				t.Errorf("the carrier holds cards %q, want %q", got, tc.carried)
			}
			if open, _ := turnOpenOf(accepted); open.Prompt == nil || open.Prompt.Text != "Reply with the one word: ready." {
				t.Fatalf("the second merged turn is not the accepted prompt's:\n%s", dumpMerged(merged))
			}
			if got := idsOfKind(accepted, marotte.EntryKindToolCall); !slices.Equal(got, tc.kept) {
				t.Errorf("the accepted turn holds cards %q, want %q", got, tc.kept)
			}
			again, changed := mergeEntries(mergedAsRecord(merged), projected, d.sid)
			if changed {
				t.Errorf("a second merge changed the transcript:\nfirst:\n%s\nsecond:\n%s", dumpMerged(merged), dumpMerged(again))
			}
		})
	}
}

// recordedHookCards is the card ids of the one hook run that failed and the one that completed among lines.
func recordedHookCards(t *testing.T, lines []kasLine) (failed, passed string) {
	t.Helper()
	ends := map[string][]string{}
	for _, l := range lines {
		f := l.frame(t)
		var p struct {
			Update struct {
				Meta struct {
					Kiro struct {
						Kind string `json:"kind"`
						Hook struct {
							OperationID string `json:"operationId"`
							Status      string `json:"status"`
						} `json:"hook"`
					} `json:"kiro"`
				} `json:"_meta"`
			} `json:"update"`
		}
		if l.Dir != "in" || f.Method != marotte.MethodSessionUpdate || json.Unmarshal(f.Params, &p) != nil {
			continue
		}
		if k := p.Update.Meta.Kiro; k.Kind == "hook_update" {
			ends[k.Hook.Status] = append(ends[k.Hook.Status], "hook-"+k.Hook.OperationID)
		}
	}
	if len(ends["failed"]) != 1 || len(ends["completed"]) != 1 {
		t.Fatalf("the capture's hook runs ended %v, want one failed and one completed", ends)
	}
	return ends["failed"][0], ends["completed"][0]
}

func idsOfKind(entries []marotte.Entry, kind marotte.EntryKind) []string {
	var out []string
	for i := range entries {
		if entries[i].Kind == kind {
			out = append(out, entries[i].ID)
		}
	}
	return out
}
