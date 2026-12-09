package command

// The tab commands validate their payload and hand the operation to the membership coordinator. The
// client-minted op_id is echoed on the event for correlation; it is not an idempotency key.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
)

// keyVersion is the response field carrying the collection version a
// mutation committed — one spelling across every tab response, since a
// client keys its gap detection on this field.
const keyVersion = "version"

// errTooManyOrderIDs is reorder_tabs' 413: a list longer than the decode
// bound is refused before it reaches the store.
var errTooManyOrderIDs = errors.New("order names more ids than the store can hold")

// cmdOpenTab opens a tab for something that already exists; it never mints a chat. `created` is
// load-bearing: an already-open (kind, ref) emits no event, so the client resolves on this
// response.
func cmdOpenTab(ctx context.Context, mem *Membership, cmd *marotte.ClientCommand) (any, error) {
	var p marotte.OpenTabCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if !p.Kind.Valid() || !validIdent(p.OpID) || !validTabID(p.Parent) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	// A chat ref is validated as a chat id here rather than in the store,
	// which treats a ref as opaque text on purpose.
	if p.Kind == marotte.TabKindChat && !ids.ValidChatID(p.Ref) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	opened, err := mem.OpenTab(ctx, marotte.OpenTab{
		Kind:   p.Kind,
		Ref:    p.Ref,
		Parent: p.Parent,
		Owns:   p.Owns,
	}, p.OpID)
	if err != nil {
		return nil, err
	}
	return responseWith(map[string]any{
		"subject":  opened.Subject,
		"created":  opened.Created,
		keyVersion: opened.Version,
	}), nil
}

// cmdCloseTab closes a tab and its children (one mutation, hence a list). For a chat tab it runs
// the teardown; the record survives. An id that is not open closes nothing and is not an error. A payload impact
// the close does not cover closes nothing (409 close_impact_changed).
func cmdCloseTab(ctx context.Context, mem *Membership, cmd *marotte.ClientCommand) (any, error) {
	var p marotte.CloseTabCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if !validTabID(p.ID) || p.ID == "" || !validIdent(p.OpID) || !validCloseImpact(p.Impact) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	// Only the page's own request is a person's close, which stops the chat's runs.
	closed, version, err := mem.closeTab(ctx, p.ID, p.OpID, cmd.From == nil, p.Impact)
	if err != nil {
		return nil, err
	}
	return responseWith(map[string]any{
		"closed":   subjectIDs(closed),
		keyVersion: version,
	}), nil
}

// cmdReorderTabs replaces the order with the arrangement a drag committed. The exact-set check is
// the whole precondition (no base version, which would discard a valid drag after an unrelated
// pin). A mismatch is a 409: re-list, never re-send.
func cmdReorderTabs(ctx context.Context, mem *Membership, cmd *marotte.ClientCommand) (any, error) {
	var p marotte.ReorderTabsCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if !validIdent(p.OpID) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if err := checkOrder(p.Order); err != nil {
		return nil, err
	}
	version, err := mem.reorderTabs(ctx, p.Order, p.OpID)
	if err != nil {
		return nil, err
	}
	return responseWith(map[string]any{keyVersion: version}), nil
}

// checkOrder is the door every client-sent tab order passes: the decode bound (413) and every id
// the identifier rule (400). The exact-set check is the store's.
func checkOrder(order []string) error {
	if len(order) > tabs.MaxTabs {
		return StatusError(http.StatusRequestEntityTooLarge, errTooManyOrderIDs)
	}
	for _, id := range order {
		if id == "" || !validTabID(id) {
			return StatusError(http.StatusBadRequest, ErrInvalidPayload)
		}
	}
	return nil
}

// cmdPinTab pins or unpins one tab, idempotent in both directions. An order, sent by a drop
// between sections, places the tab in the same write and meets reorder_tabs' checks.
func cmdPinTab(ctx context.Context, mem *Membership, cmd *marotte.ClientCommand) (any, error) {
	var p marotte.PinTabCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if !validTabID(p.ID) || p.ID == "" || !validIdent(p.OpID) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if err := checkOrder(p.Order); err != nil {
		return nil, err
	}
	version, err := mem.setPinned(ctx, p.ID, p.Pinned, p.Order, p.OpID)
	if err != nil {
		return nil, err
	}
	return responseWith(map[string]any{keyVersion: version}), nil
}

// cmdAckTab advances a chat or run tab's seen marker. The response's `seen` is the marker as
// stored now, or 0 when the tab is not open.
func cmdAckTab(ctx context.Context, mem *Membership, cmd *marotte.ClientCommand) (any, error) {
	var p marotte.AckTabCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if !validTabID(p.ID) || p.ID == "" || p.Seen == 0 || !validIdent(p.OpID) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	version, seen, err := mem.ackTab(ctx, p.ID, p.Seen, p.OpID)
	if err != nil {
		return nil, err
	}
	return responseWith(map[string]any{keyVersion: version, "seen": seen}), nil
}

// cmdReparentTab hangs an open tab under an open chat tab. Idempotent when
// the parent is unchanged. The response carries the subject as it now reads,
// because an unchanged parent emits no event for the client to adopt from.
func cmdReparentTab(ctx context.Context, mem *Membership, cmd *marotte.ClientCommand) (any, error) {
	var p marotte.ReparentTabCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if !validTabID(p.ID) || p.ID == "" || !validTabID(p.Parent) || p.Parent == "" || !validIdent(p.OpID) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	subject, version, err := mem.reparent(ctx, p.ID, p.Parent, p.OpID)
	if err != nil {
		return nil, err
	}
	return responseWith(map[string]any{
		"subject":  subject,
		keyVersion: version,
	}), nil
}

// validTabID reports whether s is safe to use as a tab id: hex from the
// store's own minting, or empty where the field is optional.
func validTabID(s string) bool {
	return s == "" || ids.ValidIdent(s)
}
