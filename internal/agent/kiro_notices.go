// Kiro service notices. KAS pushes _kiro/inAppNotifications/changed with the whole list each time, from AWS's
// control plane, so marotte re-applies KAS's bounds itself and holds only the latest list, in memory.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/sanitize"
)

const (
	// maxKiroNotices is KAS's own cap on the list.
	maxKiroNotices = 4
	// maxKiroNoticeRunes is KAS's own cut of a notice's content.
	maxKiroNoticeRunes = 200
	// maxKiroNoticeIDRunes bounds an id, which becomes a banner code and a stored dismissal; KAS caps none.
	maxKiroNoticeIDRunes = 128
)

var errNoKiroNotices = errors.New("no notifications list")

// kiroNotices is the latest list KAS pushed.
type kiroNotices struct {
	cur  []marotte.KiroNotice
	boot int64
	seq  uint64
	mu   sync.Mutex
}

// set replaces the list and reports the payload and whether it changed.
func (k *kiroNotices) set(list []marotte.KiroNotice) (marotte.KiroNoticesPayload, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if slices.Equal(k.cur, list) {
		return marotte.KiroNoticesPayload{}, false
	}
	k.cur = list
	k.seq++
	return k.payloadLocked(), true
}

// reset empties the list, reporting the payload and whether it held any.
func (k *kiroNotices) reset() (marotte.KiroNoticesPayload, bool) {
	return k.set(nil)
}

func (k *kiroNotices) view() marotte.KiroNoticesPayload {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.payloadLocked()
}

func (k *kiroNotices) payloadLocked() marotte.KiroNoticesPayload {
	return marotte.KiroNoticesPayload{
		Notices: append([]marotte.KiroNotice{}, k.cur...),
		Version: marotte.KiroNoticesVersion{BootMS: k.boot, Seq: k.seq},
	}
}

// kasNotice is one item of the changed notification's list.
type kasNotice struct {
	NotificationID string `json:"notificationId"`
	Severity       string `json:"severity"`
	Content        string `json:"content"`
	LearnMoreURL   string `json:"learnMoreUrl"`
}

var kiroNoticeSeverities = map[string]marotte.KiroNoticeSeverity{
	"INFO": marotte.KiroNoticeInfo, "WARNING": marotte.KiroNoticeWarning, "CRITICAL": marotte.KiroNoticeCritical,
}

// decodeKiroNotices reads the changed notification's params into at most maxKiroNotices valid notices, an error
// when the frame carries no list. An unreadable or invalid item is dropped and does not count toward the cap.
func decodeKiroNotices(params json.RawMessage) ([]marotte.KiroNotice, error) {
	var p struct {
		Notifications *[]json.RawMessage `json:"notifications"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if p.Notifications == nil {
		return nil, errNoKiroNotices
	}
	var out []marotte.KiroNotice
	for _, raw := range *p.Notifications {
		if len(out) == maxKiroNotices {
			break
		}
		var item kasNotice
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		n, ok := kiroNotice(&item)
		if ok && !slices.ContainsFunc(out, func(o marotte.KiroNotice) bool { return o.ID == n.ID }) {
			out = append(out, n)
		}
	}
	return out, nil
}

func kiroNotice(item *kasNotice) (marotte.KiroNotice, bool) {
	id := item.NotificationID
	// Cleaning or cutting an id could merge two notices into one banner code, so one's dismissal would hide the other.
	if id == "" || utf8.RuneCountInString(id) > maxKiroNoticeIDRunes ||
		sanitize.Unicode(id) != id || textsafe.SanitizeSingleLine(id) != id {
		return marotte.KiroNotice{}, false
	}
	text := strings.TrimSpace(textsafe.SanitizeSingleLine(sanitize.Unicode(item.Content)))
	if text == "" {
		return marotte.KiroNotice{}, false
	}
	if r := []rune(text); len(r) > maxKiroNoticeRunes {
		text = string(r[:maxKiroNoticeRunes])
	}
	sev, ok := kiroNoticeSeverities[item.Severity]
	if !ok {
		sev = marotte.KiroNoticeInfo
	}
	return marotte.KiroNotice{ID: id, Severity: sev, Text: text, LearnMoreURL: kiroNoticeLink(item.LearnMoreURL)}, true
}

// kiroNoticeLink is raw as an https URL, or "". url.Parse refuses ASCII controls and String percent-encodes the
// rest, so the result carries no raw control or bidi rune.
func kiroNoticeLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// onKiroNotices replaces the held list and announces it when it changed. A frame with no list keeps the held one.
func (rt *Runtime) onKiroNotices(ctx context.Context, _ marotte.ChatID, msg *marotte.RPCResponse) {
	list, err := decodeKiroNotices(msg.Params)
	if err != nil {
		slog.Warn("kiro notices: kiro-cli sent a list marotte cannot read, so the banners keep the last", "error", err)
		return
	}
	if p, changed := rt.kiroNotices.set(list); changed {
		rt.Broadcast(ctx, marotte.NewEvent(marotte.EventKiroNotices, "", p))
	}
}

// withdrawKiroNotices empties the held list at an engine's end and announces it when it held any.
func (rt *Runtime) withdrawKiroNotices() {
	if p, changed := rt.kiroNotices.reset(); changed {
		rt.Broadcast(rt.lifecycle.shutdownCtx, marotte.NewEvent(marotte.EventKiroNotices, "", p))
	}
}

func (rt *Runtime) handleKiroNotices(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, rt.kiroNotices.view())
}
