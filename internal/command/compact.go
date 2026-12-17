// Package command intercepts `/compact` before it reaches KAS, since typed
// slash commands are not parsed there and would otherwise reach the model
// as prose. It calls the real `_kiro/session/compact` verb instead.
package command

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/marotte/internal/marotte"
)

// CompactBridge is what Compact needs of a bridge: one call on its own session.
type CompactBridge interface {
	CallAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, uint64, error)
	SessionID() marotte.SessionID
}

// Compact sends KAS's native `_kiro/session/compact`, the verb's one caller, and reports whether
// KAS accepted it. A non-empty instructions goes as KAS's value, which it joins after the session's
// compaction instructions; an empty one omits the key, as kiro-cli's TUI does. Accepted is not
// compacted: three of the five `{success: true}` outcomes compact nothing, so a caller must never
// synthesize the transcript boundary from the result. ctx bounds the wait for KAS's reply, which
// comes once the summary commits or the call is refused or skipped; KAS caps the summary's model
// call at 300 s. seq is the read loop position the reply arrived at.
func Compact(ctx context.Context, bridge CompactBridge, instructions string) (accepted bool, seq uint64, err error) {
	params := sessionParams(bridge)
	if instructions != "" {
		params["value"] = instructions
	}
	resp, seq, err := bridge.CallAt(ctx, marotte.MethodSessionCompact, params)
	if err != nil {
		return false, 0, err
	}
	var result struct {
		Success bool `json:"success"`
	}
	if resp != nil && resp.Result != nil {
		_ = json.Unmarshal(resp.Result, &result)
	}
	return result.Success, seq, nil
}

// reasonCompactNotStarted marks a compaction refused before its call was sent (compactRequester's contract).
const reasonCompactNotStarted = "compact_not_started"

// CompactOutcome is how a reader's compaction request was taken.
type CompactOutcome uint8

const (
	// CompactStarted is a compaction on the chat's run list, sent at once or at the turn's end; its outcome reaches
	// the chat later, as kiro-cli's compaction entry or one toast.
	CompactStarted CompactOutcome = iota
	// CompactRunning is a press while the chat's compaction or kiro-cli's own summary runs: the press is refused.
	CompactRunning
	// CompactQueued is a press while the chat's compaction waits for the turn's end: the press is refused.
	CompactQueued
	// CompactNoSession is a chat with no live agent session to compact.
	CompactNoSession
)

// cmdCompact puts the chat's one compaction on its run list and answers once it is placed, since KAS answers after
// the summary commits, minutes later. A synthesized compaction boundary is not expressible here: the transcript's comes
// from KAS. Over-long instructions are refused here, since KAS's invalid-params answer would read as a failed call.
func cmdCompact(ctx context.Context, compacts compactRequester, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.CompactCommand
	if len(cmd.Payload) > 0 {
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
		}
	}
	if !marotte.CompactInstructionsValid(p.Instructions) {
		return nil, StatusError(http.StatusBadRequest, errCompactInstructionsTooLong)
	}
	out, err := compacts.RequestCompact(ctx, cmd.ChatID, p.Instructions)
	switch {
	case errors.Is(err, marotte.ErrChatClosedDuringCall):
		return nil, StatusErrorReason(http.StatusConflict, reasonChatClosed, err)
	case err != nil:
		slog.Warn("compact: call failed", "chat", cmd.ChatID, keyError, err)
		return nil, StatusErrorReason(http.StatusBadGateway, reasonCompactNotStarted, err)
	case out == CompactNoSession:
		return nil, StatusError(http.StatusConflict, errCompactNoBridge)
	case out == CompactRunning:
		slog.Info("compact already running", "chat", cmd.ChatID)
		return nil, StatusError(http.StatusConflict, errCompactRunning)
	case out == CompactQueued:
		slog.Info("compact already queued", "chat", cmd.ChatID)
		return nil, StatusError(http.StatusConflict, errCompactQueued)
	default:
		slog.Info("compact started", "chat", cmd.ChatID, "instructions_units", marotte.CompactInstructionUnits(p.Instructions))
	}
	return responseWith(nil), nil
}
