package command

// `_session/steer` appends to KAS's per-session steering buffer, read at the next node boundary as
// an ordinary human turn; nothing is cancelled.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/kascap"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// maxSteerBytes caps a steer's text — deliberately the same cap as a
// prompt's, since a steer is a prompt as far as the user is concerned.
const maxSteerBytes = MaxPromptBytes

// notificationPrefix mirrors KAS's NOTIFICATION_PREFIX_RE. KAS classifies a steer as a system
// notification by sniffing its text, and a notification is skipped by the session/load
// re-injection, so a match changes whether the message survives a reload.
var notificationPrefix = regexp.MustCompile(`^\s*\[notification/(info|success|warning|error)\]`)

// errSteerLooksLikeNotification refuses that collision: escaping would alter the user's text,
// passing through would drop it on resume.
var errSteerLooksLikeNotification = errors.New(
	`a message starting with "[notification/...]" is read as a system notice, not as your words. Start it with anything else`,
)

// reasonNoTurn is the 409 refusal class for a steer with no turn to join.
// The client branches on the value and retries the text as an ordinary
// prompt.
const reasonNoTurn = "no_turn"

// reasonFull is the 409 refusal class for a steer or a follow-up the chat has no
// room for. Not `no_turn`, deliberately: the client converts that one into a
// prompt, and a prompt would meet the same running turn.
const reasonFull = "full"

// ErrSteerFull refuses a steer past the chat's unread steer budget, answered 409 full.
var ErrSteerFull = errors.New("too many unread messages are waiting in this chat. Wait for the agent to read them, then send again")

// SteerOutcome is what KAS's answer to one _session/steer says of the words it carried.
type SteerOutcome uint8

const (
	// SteerUnknown means no answer was read, so KAS may hold the words.
	SteerUnknown SteerOutcome = iota
	// SteerHeld means KAS queued them ({queued: true}).
	SteerHeld
	// SteerDropped means KAS refused them ({queued: false}), or no session took the send.
	SteerDropped
	// SteerBlocked means a UserPromptSubmit hook refused them; KAS stored nothing.
	SteerBlocked
)

// steerReply is KAS's answer to one _session/steer.
type steerReply struct {
	Dropped string `json:"dropped"`
	Queued  bool   `json:"queued"`
}

// KAS prefixes the messageId it is sent into the steer's own id, so the wire carries the id with
// marotte.SteerIDPrefix removed.
func sendSteer(ctx context.Context, sb SessionCaller, steerID, text, label string) (SteerOutcome, steerReply, error) {
	resp, err := sb.Call(ctx, marotte.MethodSessionSteer, steerParams(sb, steerID, text, label))
	reply := decodeSteerReply(resp)
	switch {
	case rpcerr.PromptBlocked(err):
		return SteerBlocked, reply, err
	case err != nil:
		return SteerUnknown, reply, err
	case reply.Queued:
		return SteerHeld, reply, nil
	}
	return SteerDropped, reply, nil
}

// SteerTarget is one steering buffer and what reaches it: a chat's own session, or one of a
// run's step sessions. Key names the buffer's record in Queue and Ledger. Caller is nil when the
// session is not resident. Gate, when set, is held across each send and the record of its answer, so
// a turn end taking it too lands before the send or after that record; its error fails the send.
type SteerTarget struct {
	Caller SessionCaller
	Queue  SteerQueue
	Ledger SteerRecorder
	Gate   func(context.Context) (unlock func(), err error)
	Key    marotte.ChatID
}

// SendNotice steers text, a marotte-authored notice, into caller's session under messageID. It is not a send on
// the chat's run list: a notice only reaches a turn that is live or that the session's own next prompt opens.
func SendNotice(ctx context.Context, caller SessionCaller, messageID, text string) (outcome SteerOutcome, dropped string, err error) {
	outcome, reply, err := sendSteer(ctx, caller, messageID, text, "")
	return outcome, reply.Dropped, err
}

func (r *promptRoles) steerTarget(chatID marotte.ChatID) SteerTarget {
	t := SteerTarget{Queue: r.queue, Ledger: r.steers, Key: chatID}
	if sb := r.bridges.Bridge(chatID); sb != nil {
		t.Caller = sb
	}
	return t
}

func steerParams(sb sessionScoped, steerID, text, label string) map[string]any {
	params := sessionParams(sb, map[string]any{
		"message":   text,
		"messageId": strings.TrimPrefix(steerID, marotte.SteerIDPrefix),
	})
	if meta := kascap.SteerMeta(&kascap.Steer{Message: text, Label: label}); len(meta) > 0 {
		params["_meta"] = map[string]any{"kiro": meta}
	}
	return params
}

func decodeSteerReply(resp *marotte.RPCResponse) steerReply {
	var reply steerReply
	if resp != nil && resp.Result != nil {
		_ = json.Unmarshal(resp.Result, &reply)
	}
	return reply
}

// cmdSteer places a message on the chat's run list as a steer into the running turn, refusing it no_turn when the
// running turn would not take it as one (an idle chat, a rewind, queue mode). Once placed it is any other send: it
// waits behind what the list delivers first, and words kiro-cli refuses or leaves unread open a later turn.
func cmdSteer(ctx context.Context, roles *promptRoles, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.SteerCommand
	if json.Unmarshal(cmd.Payload, &p) != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	text, steerID, err := ValidSteerText(p.Text, p.MessageID)
	if err != nil {
		return nil, err
	}
	if refusal := refuseBotDraft(ctx, roles.chats, cmd.ChatID); refusal != nil {
		return nil, refusal
	}
	stamp, err := roles.door.BeginMessage(ctx, cmd.ChatID, cmd.From, roles.admission.LifeStamp)
	if err != nil {
		return nil, err
	}
	s := Submission{
		Row:    marotte.QueuedPrompt{ID: p.MessageID, Text: text, Caller: cmd.From, Typed: typedAt(cmd, p.Composer, "")},
		Origin: marotte.RunFromPrompt, Kind: marotte.SendPlain, SteerOnly: true, Wait: true, Claim: true,
		Retry: !kasClaimsPromptText(text),
	}
	if _, err := roles.runq.Submit(ctx, cmd.ChatID, stamp, &s); err != nil {
		return nil, submitRefusal(err)
	}
	slog.Info("steer accepted", "chat", cmd.ChatID, "steer_id", steerID)
	return steerAccepted(steerID), nil
}

func steerHolder(roles *promptRoles, chatID marotte.ChatID) SteerHolder {
	source, held := roles.admission.AdmissionHolderSource(chatID)
	return SteerHolder{
		Held:        held && source != marotte.TurnSourceRevert,
		PromptClass: source.PromptClass(),
		Live:        roles.bridges.BridgeLive(chatID),
	}
}

// SteerInto routes one steer row into t's buffer under the holder h and sends what the record
// answers; from is who sent it (SteerQueue.RouteSteer). The caller holds t's steer lock. refuse is
// the record's refusal class; outcome is KAS's answer to the send carrying key, SteerUnknown when
// no send carried it; err is that send's failed call, never a hook's block.
func SteerInto(ctx context.Context, t SteerTarget, h SteerHolder, key, text string, from *marotte.Caller) (refuse string, outcome SteerOutcome, err error) {
	sends, refuse := t.Queue.RouteSteer(t.Key, key, text, from, h)
	if refuse != "" {
		return refuse, SteerUnknown, nil
	}
	err = issueSteers(ctx, t, sends, key, func(s SteerSend, o SteerOutcome) {
		t.Queue.SteerSent(t.Key, s, o)
		if carries(s, key) {
			outcome = o
		}
	})
	return "", outcome, err
}

// carries reports whether s sends the row keyed key, alone or joined.
func carries(s SteerSend, key string) bool {
	return s.ID == key || slices.Contains(s.Keys, key)
}

// SendPlanned sends rows the record already routed (a flush job's plan) into t. The caller holds t's
// steer lock.
func SendPlanned(ctx context.Context, t SteerTarget, sends []SteerSend) {
	_ = issueSteers(ctx, t, sends, "", func(s SteerSend, o SteerOutcome) {
		t.Queue.SteerSent(t.Key, s, o)
	})
}

// issueSteers writes the ledger BEFORE each call: KAS emits steering_queued before
// it answers, on the Forward goroutine, so a record written after the reply races
// the fold.
func issueSteers(ctx context.Context, t SteerTarget, sends []SteerSend, key string, done func(SteerSend, SteerOutcome)) error {
	var keyErr error
	for _, s := range sends {
		t.Ledger.RecordUserSteer(t.Key, s.ID)
		if t.Caller == nil {
			t.Ledger.SteerAnswered(ctx, t.Key, s.ID, SteerDropped)
			done(s, SteerDropped)
			continue
		}
		outcome, reply, err := sendGated(ctx, t, s, done)
		t.Ledger.SteerAnswered(ctx, t.Key, s.ID, outcome)
		switch outcome {
		case SteerUnknown:
			slog.Warn("steer: bridge call failed", "chat", t.Key, "steer_id", s.ID, "message_ids", steerMessageIDs(s), keyError, err)
			if carries(s, key) {
				keyErr = err
			}
		case SteerBlocked:
			// The user's own configuration working, as logPromptFailure grades a blocked prompt.
			slog.Info("steer blocked by a UserPromptSubmit hook", "chat", t.Key, "steer_id", s.ID, "message_ids", steerMessageIDs(s))
		case SteerDropped:
			slog.Info("steer dropped", "chat", t.Key, "steer_id", s.ID, "message_ids", steerMessageIDs(s), "reason", reply.Dropped)
		case SteerHeld:
		}
	}
	return keyErr
}

// sendGated sends s and records its answer with done, both under t.Gate.
func sendGated(ctx context.Context, t SteerTarget, s SteerSend, done func(SteerSend, SteerOutcome)) (SteerOutcome, steerReply, error) {
	if t.Gate != nil {
		unlock, err := t.Gate(ctx)
		if err != nil {
			done(s, SteerUnknown)
			return SteerUnknown, steerReply{}, err
		}
		defer unlock()
	}
	outcome, reply, err := sendSteer(ctx, t.Caller, s.ID, s.Text, s.Label)
	done(s, outcome)
	return outcome, reply, err
}

// steerMessageIDs is the message ids of the rows s carries (marotte.SteerIDFor's input), the key a run entry's other
// log lines and the notify route's accept line name it by; a fresh or combined send's own id is none of them.
func steerMessageIDs(s SteerSend) []string {
	keys := s.Keys
	if len(keys) == 0 {
		keys = []string{s.ID}
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, strings.TrimPrefix(k, marotte.SteerIDPrefix))
	}
	return out
}

// ValidSteerText answers a steer's trimmed text and the id KAS will stamp on it (marotte.SteerIDFor),
// or a StatusError. It refuses the two shapes that break that derivation: an empty id, and text KAS
// would file under `notify-`.
func ValidSteerText(raw, messageID string) (text, steerID string, err error) {
	text = strings.TrimSpace(raw)
	switch {
	case text == "":
		return "", "", StatusError(http.StatusBadRequest, errEmptyPrompt)
	case len(text) > maxSteerBytes:
		return "", "", StatusError(http.StatusRequestEntityTooLarge, errPromptTooLong)
	case !validMessageID(messageID):
		return "", "", StatusError(http.StatusBadRequest, errMissingMessageID)
	case notificationPrefix.MatchString(text):
		return "", "", StatusError(http.StatusBadRequest, errSteerLooksLikeNotification)
	}
	return text, marotte.SteerIDFor(messageID), nil
}

func steerAccepted(steerID string) map[string]any {
	return responseWith(map[string]any{"steer_id": steerID})
}

// cmdSteerClear is Discard all. It does not cancel the turn, and a row the agent
// read before the clear landed keeps its read entry.
func cmdSteerClear(ctx context.Context, roles *promptRoles, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	unlock, err := roles.queue.LockSteerOps(ctx, cmd.ChatID)
	if err != nil {
		return nil, StatusError(http.StatusServiceUnavailable, err)
	}
	defer unlock()
	cleared, err := ClearSteersIn(ctx, roles.steerTarget(cmd.ChatID), func(opID string) {
		roles.queue.EndOp(cmd.ChatID, opID)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("steers discarded", "chat", cmd.ChatID, "cleared", len(cleared))
	return responseWith(map[string]any{"cleared": cleared}), nil
}

// ClearSteersIn discards every row of t's buffer. endOp ends the op under the steer lock the caller
// holds; it runs only when a clear was issued.
func ClearSteersIn(ctx context.Context, t SteerTarget, endOp func(opID string)) ([]string, error) {
	opID := ids.NewMessageID()
	needsClear, refuse := t.Queue.BeginDiscard(t.Key, opID)
	if refuse != "" {
		return nil, steerRefusal(refuse)
	}
	cleared := []string{}
	if needsClear {
		rpcCtx, cancel := context.WithTimeout(durable.Context(ctx), steerRemoveBudget)
		defer cancel()
		defer endOp(opID)
		names, landed := clearSteerBuffer(rpcCtx, t)
		if res := t.Queue.DiscardCleared(t.Key, opID, landed); res.Reason != "" {
			return nil, steerRefusal(res.Reason)
		}
		cleared = names
	}
	return cleared, nil
}

// clearSteerBuffer issues one _session/steer/clear and waits until every frame KAS wrote before its
// reply has folded, so the reply's ids and the frames agree. landed false means the outcome is
// unknown: no reply, or a read loop that never reached it.
func clearSteerBuffer(ctx context.Context, t SteerTarget) (cleared []string, landed bool) {
	if t.Caller == nil {
		return nil, true
	}
	resp, seq, err := t.Caller.CallAt(ctx, marotte.MethodSessionSteerClear, sessionParams(t.Caller))
	if err != nil {
		slog.Warn("steer clear: bridge call failed", "chat", t.Key, keyError, err)
		return nil, false
	}
	if !t.Queue.AwaitReadLoop(ctx, t.Key, seq) {
		slog.Warn("steer clear: the frames before its reply never folded", "chat", t.Key)
		return nil, false
	}
	var result struct {
		MessageIDs []string `json:"messageIds"`
	}
	if resp != nil && resp.Result != nil {
		_ = json.Unmarshal(resp.Result, &result)
	}
	return result.MessageIDs, true
}
