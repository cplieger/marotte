// Package command implements the POST /api/command dispatch table.
// Runtime registers concrete handler functions; the Dispatcher routes
// incoming commands by type and handles envelope-level concerns
// (body parsing, validation).
//
// Idempotency is the Idempotency-Key header middleware
// (internal/server/idempotency.go), not this package.
package command

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/keylock"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// maxCommandBody caps the whole POST /api/command envelope: the largest
// payload is a prompt's text at MaxPromptBytes (512 KiB) plus path-only
// attachment metadata, so 1 MiB is ~2x headroom.
const maxCommandBody = httpserver.MaxJSONBody

// Handler is the signature for a command handler function. It returns its
// outcome rather than writing to an http.ResponseWriter: the dispatcher
// marshals the body. A nil error means 200 with that body; an error carrying
// a status (see StatusError) sets it, and a bare error is a 500.
type Handler func(ctx context.Context, cmd *marotte.ClientCommand) (any, error)

// statusError carries the HTTP status a handler chose for a failure, plus an
// optional machine-readable reason the error envelope emits as its additive
// `reason` field. The status rides the error per call site rather than a
// sentinel-to-status table, because the same sentinel can mean different
// statuses in different places (e.g. ErrChatNotFound is 409 from a prompt
// but 404 from set_mode).
type statusError struct {
	err error
	// impact is what a refused close stops, which its confirmation did not cover; nil elsewhere.
	impact *marotte.CloseImpact
	reason string
	// currentHash is the hash a refused compare-and-swap found instead of the
	// one that was claimed; empty elsewhere.
	currentHash string
	// runs names the live runs a refused rewind's cut would stop; nil elsewhere.
	// It sits after the string fields so the struct's pointer-bearing prefix
	// stays at govet fieldalignment's optimum.
	runs []LiveRunRef
	// fields names each payload field a refused save could not take; nil elsewhere.
	fields []fieldError
	code   int
}

// fieldError is one payload field a refused command names, with why, so a form can mark the field.
type fieldError struct {
	Field string `json:"field"`
	Error string `json:"error"`
}

func (e *statusError) Error() string { return e.err.Error() }
func (e *statusError) Unwrap() error { return e.err }

// StatusError wraps err with the HTTP status the dispatcher should answer with.
// Exported because Handler is: the runtime registers cmdSwitchModel directly.
func StatusError(code int, err error) error {
	return &statusError{code: code, err: err}
}

// ReasonChatUnreadable marks a command refused because its chat's record could not be read, before it ran anything.
const ReasonChatUnreadable = "chat_unreadable"

// StatusErrorReason is StatusError plus a machine-readable reason the error
// envelope carries beside the prose, so a client can branch on a value
// rather than on error text.
func StatusErrorReason(code int, reason string, err error) error {
	return &statusError{code: code, reason: reason, err: err}
}

// statusErrorRuns is StatusErrorReason plus the live runs a refused rewind names,
// so the client's confirmation can say which work the cut stops.
func statusErrorRuns(code int, reason string, runs []LiveRunRef, err error) error {
	return &statusError{code: code, reason: reason, runs: runs, err: err}
}

// statusErrorImpact is StatusErrorReason plus the server's impact a refused close answers, so the page can confirm
// again on what the close would stop.
func statusErrorImpact(code int, reason string, impact *marotte.CloseImpact, err error) error {
	return &statusError{code: code, reason: reason, impact: impact, err: err}
}

// statusErrorFields is StatusErrorReason plus every payload field the command refused.
func statusErrorFields(code int, reason string, fields []fieldError, err error) error {
	return &statusError{code: code, reason: reason, fields: fields, err: err}
}

// statusErrorCurrentHash is StatusErrorReason plus the hash a refused
// compare-and-swap actually found, so the client can tell the document moved
// from a claim it merely got wrong.
//
// It is deliberately NOT a value a client may re-POST unread: the whole point of
// the swap is that an approval names a version somebody looked at, so the client
// re-reads the document and the reader approves again.
func statusErrorCurrentHash(code int, reason, currentHash string, err error) error {
	return &statusError{code: code, reason: reason, currentHash: currentHash, err: err}
}

// StatusOf answers the HTTP status and machine reason a StatusError* error names; ok is false for any
// other error.
func StatusOf(err error) (status int, reason string, ok bool) {
	se, ok := errors.AsType[*statusError](err)
	if !ok {
		return 0, "", false
	}
	return se.code, se.reason, true
}

// statusOf reports the status a handler outcome is answered with: 200 for
// success, the status the error named, and 500 for an error that named none.
func statusOf(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if se, ok := errors.AsType[*statusError](err); ok {
		return se.code
	}
	return http.StatusInternalServerError
}

// Dispatcher holds the command dispatch table and serves the
// POST /api/command HTTP endpoint.
type Dispatcher struct {
	handlers map[marotte.CommandType]Handler
	// status ends a chat's retained waiting_on_user claim after a command that IS the
	// user answering. Assigned once at registration, before the dispatcher serves, so
	// it is read without mu; commandDischarges is the classification.
	status chatStatus
	// prompts is the prompt path's roles, bound at registration like status, for
	// the close pipeline's resolve and drain.
	prompts *promptRoles
	// merges is bound at registration, like prompts.
	merges *tangentMerges
	// botWrites holds one user command that writes a Bot's view per Bot, from its read through its write, so a
	// bot_save's base check stays true through its write: every other writer of the view bumps spec_version. A
	// regular chat has no spec_version and never takes it (botWrite).
	botWrites *keylock.Set[marotte.ChatID]
	// records answers whether a chat is a Bot, bound at registration like prompts.
	records botRecords
	// bots is the Bot commands' roles, bound at registration like prompts, for SetRuleEngine.
	bots *botRoles
	// changes is bound at registration, like prompts.
	changes detachedChange
	mu      sync.RWMutex
}

// New constructs a Dispatcher. A handler's own collaborators arrive at
// registration (see RegisterDefaults).
func New() *Dispatcher {
	return &Dispatcher{handlers: make(map[marotte.CommandType]Handler), botWrites: keylock.New(cmp.Compare[marotte.ChatID])}
}

// SetRuleEngine wires the rule engine into the Bot commands; a setter because the engine delivers through this
// dispatcher. Call it before the dispatcher serves, like the registration it completes.
func (d *Dispatcher) SetRuleEngine(rules RuleEngine) {
	d.bots.rules = rules
}

// register adds a handler for the given command type.
func (d *Dispatcher) register(t marotte.CommandType, h Handler) {
	d.mu.Lock()
	d.handlers[t] = h
	d.mu.Unlock()
}

// registerChange adds a handler whose engine call can outlast its request: its request answers 504
// still_applying once the answer budget RegisterDefaults bound passes, and the change lands when kiro-cli answers.
func (d *Dispatcher) registerChange(t marotte.CommandType, h Handler) {
	d.register(t, d.changes.wrap(t, h))
}

// botRecords reads a chat's record, for botWrite's Bot check.
type botRecords interface {
	Lookup(ctx context.Context, id marotte.ChatID) (c *marotte.Chat, found bool, err error)
}

// RegisterBotWriteChange is registerChange for a command that writes a Bot's view, run through botWrite.
func (d *Dispatcher) RegisterBotWriteChange(t marotte.CommandType, h Handler) {
	d.registerChange(t, d.botWrite(h))
}

// botWrite runs h under the chat's botWrites lock when the chat is a Bot, except in-process, where the command that
// applies it already holds that lock. A chat is a Bot or not from its creation, so the read before the lock holds.
// An id that is no chat id names no Bot and goes to h, whose own check refuses it.
func (d *Dispatcher) botWrite(h Handler) Handler {
	return func(ctx context.Context, cmd *marotte.ClientCommand) (any, error) {
		if ctx.Value(inProcessKey{}) != nil || !validChatID(cmd.ChatID) {
			return h(ctx, cmd)
		}
		c, found, err := d.records.Lookup(ctx, cmd.ChatID)
		if err != nil {
			return nil, StatusErrorReason(http.StatusServiceUnavailable, ReasonChatUnreadable, fmt.Errorf("%w: %w", errChatUnread, err))
		}
		if !found || c.Bot == nil {
			return h(ctx, cmd)
		}
		unlock, err := lockSessionChange(ctx, d.botWrites, cmd.ChatID)
		if err != nil {
			return nil, err
		}
		defer unlock()
		return h(ctx, cmd)
	}
}

func (d *Dispatcher) handler(t marotte.CommandType) (Handler, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	fn, ok := d.handlers[t]
	return fn, ok
}

// Run applies cmd through its registered handler in process, for a command that applies another's
// effect as part of its own: no envelope, no idempotency replay, no answer discharge, and the
// handler's response is dropped. A change runs inline: its outcome is the caller's.
func (d *Dispatcher) Run(ctx context.Context, cmd *marotte.ClientCommand) error {
	fn, ok := d.handler(cmd.Type)
	if !ok {
		return StatusError(http.StatusInternalServerError, errors.New("unknown command: "+string(cmd.Type)))
	}
	_, err := fn(inProcess(ctx), cmd)
	return err
}

// ResolveAfterClose resolves the pending turn ends of the closed turn and older
// under the chat's steer lock; nothing when no steer queue is registered.
func (d *Dispatcher) ResolveAfterClose(ctx context.Context, chatID marotte.ChatID, fence TurnFence) {
	if d.prompts == nil || d.prompts.queue == nil {
		return
	}
	resolveAfterClose(ctx, d.prompts, chatID, fence)
}

type errorResponse struct {
	// Impact is what a close refused with close_impact_changed would stop. See statusErrorImpact.
	Impact *marotte.CloseImpact `json:"impact,omitempty"`
	Error  string               `json:"error"`
	// Reason is the machine-readable refusal class, additive; existing
	// clients ignore it. See StatusErrorReason.
	Reason string `json:"reason,omitempty"`
	// CurrentHash is what a refused compare-and-swap found. See
	// statusErrorCurrentHash.
	CurrentHash string `json:"current_hash,omitempty"`
	// Runs are the live runs a refused rewind's cut would stop. See
	// statusErrorRuns. It sits after the string fields so the struct's
	// pointer-bearing prefix stays at govet fieldalignment's optimum.
	Runs []LiveRunRef `json:"runs,omitempty"`
	// Fields are the payload fields a refused save names. See statusErrorFields.
	Fields []fieldError `json:"fields,omitempty"`
}

// writeError writes a JSON error response at the status the handler chose (a StatusError*
// error's code and reason, else 500).
// rpcerr.Text (rather than err.Error()) unwraps a bridge Call's -32603
// "Internal error" to the real cause in error.data; it is a no-op for an
// ordinary Go error.
func writeError(w http.ResponseWriter, err error) {
	resp := errorResponse{Error: rpcerr.Text(err)}
	if se, ok := errors.AsType[*statusError](err); ok {
		resp.Reason = se.reason
		resp.Runs = se.runs
		resp.Impact = se.impact
		resp.CurrentHash = se.currentHash
		resp.Fields = se.fields
	}
	httpserver.WriteJSONStatus(w, statusOf(err), resp)
}

// maxCallerLabelRunes caps an API caller's label, which the turn header draws on one line beside "Sent by".
const maxCallerLabelRunes = 64

// commandCaller is who sent a command: nil for marotte's own page, whose label, if any, is ignored, else the API
// caller with label as one line of at most maxCallerLabelRunes: unsafe runes blanked (textsafe.SanitizeSingleLine),
// runs of spaces collapsed to one and the ends trimmed before the cut, so leading blanks never spend the cap.
func commandCaller(r *http.Request, label string) *marotte.Caller {
	if !apicaller.Is(r) {
		return nil
	}
	return programCaller(label)
}

func programCaller(label string) *marotte.Caller {
	one := strings.Join(strings.Fields(textsafe.SanitizeSingleLine(label)), " ")
	return &marotte.Caller{Label: strings.TrimSpace(truncateRunes(one, maxCallerLabelRunes))}
}

// ownerCommands are the commands only marotte's page may send: each records a person's approval the agent cannot
// proceed past, or changes a chat's or a Bot's guardrails (bot_save carries the Bot's supervised switch).
// user_input_response stays open because it gates nothing: kiro-cli advances on any answer, dismiss included.
var ownerCommands = map[marotte.CommandType]struct{}{
	marotte.CmdPermissionResponse:  {},
	marotte.CmdElicitationResponse: {},
	marotte.CmdApproveSpecPhase:    {},
	marotte.CmdSetSecurityProfile:  {},
	marotte.CmdSetSupervisedMode:   {},
	marotte.CmdBotSave:             {},
}

func isOwnerCommand(t marotte.CommandType) bool {
	_, ok := ownerCommands[t]
	return ok
}

func requireChatID(cmd *marotte.ClientCommand) error {
	if cmd.ChatID == "" {
		return StatusError(http.StatusBadRequest, ErrMissingChatID)
	}
	return nil
}

// ServeHTTP is the POST /api/command HTTP handler.
func (d *Dispatcher) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	var cmd marotte.ClientCommand
	if err := httpserver.DecodeJSONInto(w, r, &cmd, maxCommandBody); err != nil {
		if maxErr, ok := errors.AsType[*http.MaxBytesError](err); ok {
			slog.Warn("command body too large",
				"limit", maxCommandBody, keyError, maxErr)
			httpserver.WriteJSONStatus(w, http.StatusRequestEntityTooLarge,
				errorResponse{Error: "request body too large"})
			return
		}
		httpreply.BadRequest(w, "invalid json")
		return
	}

	body, err := d.answer(r.Context(), &cmd, commandCaller(r, cmd.Caller))
	if err != nil {
		writeError(w, err)
		return
	}
	httpserver.WriteJSON(w, body)
	// After the write, so a fan-out cannot sit between the handler and the ack.
	d.noteAnswer(r.Context(), &cmd)
}

// FromProgram runs cmd for a program that did not come over POST /api/command, under the same rules: cmd.Caller is the
// name it gives itself, and an owner's command is refused. A prompt's id goes out once for good (OnceEver).
func (d *Dispatcher) FromProgram(ctx context.Context, cmd *marotte.ClientCommand) (any, error) {
	cmd.OnceEver = true
	body, err := d.answer(ctx, cmd, programCaller(cmd.Caller))
	if err == nil {
		d.noteAnswer(ctx, cmd)
	}
	return body, err
}

// answer checks cmd and runs its handler for from, nil for marotte's own page.
func (d *Dispatcher) answer(ctx context.Context, cmd *marotte.ClientCommand, from *marotte.Caller) (any, error) {
	if cmd.ChatID != "" && !validChatID(cmd.ChatID) {
		return nil, StatusError(http.StatusBadRequest, errors.New(ids.ErrMsgInvalidChatID))
	}
	cmd.From = from
	fn, ok := d.handler(cmd.Type)
	if !ok {
		return nil, StatusError(http.StatusBadRequest, errors.New("unknown command: "+string(cmd.Type)))
	}
	if from != nil && isOwnerCommand(cmd.Type) {
		slog.Warn("command refused: owner-only command from a program", "type", cmd.Type)
		return nil, StatusErrorReason(http.StatusForbidden, apicaller.ReasonOwnerOnly,
			errors.New(string(cmd.Type)+" is answered from marotte's page; a program cannot send it"))
	}
	body, err := fn(ctx, cmd)
	if err == nil && body == nil {
		body = responseOK
	}
	return body, err
}

// sessionParams builds the base ACP parameter map with the "sessionId" key
// set from the bridge. Extra key-value pairs are merged in (last-wins).
// Takes the 1-method sessionScoped rather than a whole Bridge: reading an id
// is not a licence to call, notify or write a prompt.
func sessionParams(b sessionScoped, extra ...map[string]any) map[string]any {
	m := map[string]any{keySessionID: b.SessionID()}
	for _, e := range extra {
		maps.Copy(m, e)
	}
	return m
}
