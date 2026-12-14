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
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/sanitize"
	"github.com/cplieger/marotte/internal/wirenum"
)

const (
	// maxKiroNotices is KAS's own cap on the list.
	maxKiroNotices = 4
	// maxKiroNoticeRunes is KAS's own cut of a notice's content.
	maxKiroNoticeRunes = 200
	// maxKiroNoticeIDRunes bounds an id, which becomes a banner code and a stored dismissal; KAS caps none.
	maxKiroNoticeIDRunes = 128
	// maxKiroNoticeURLBytes bounds a Learn more link, raw and as served, so four of them fit an SSE frame; KAS caps
	// none.
	maxKiroNoticeURLBytes = 8 << 10
)

var errNoKiroNotices = errors.New("no notifications list")

// kiroNotices is the latest list KAS pushed. A list lives as long as the engine generation that sent it and the
// account that engine answers for: from is the first generation whose lists are still taken, and while signedOut is
// set no generation up to stale answers for the signed-in account.
type kiroNotices struct {
	cur  []marotte.KiroNotice
	boot int64
	seq  uint64
	// gen is the generation that sent cur.
	gen       uint64
	from      uint64
	stale     uint64
	signedOut bool
	mu        sync.Mutex
}

// set replaces the list with one generation gen sent and reports the payload and whether it changed. A list from a
// retired generation, or from one answering for an account no longer signed in, is refused.
func (k *kiroNotices) set(gen uint64, list []marotte.KiroNotice) (marotte.KiroNoticesPayload, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if gen < k.from || (k.signedOut && gen <= k.stale) {
		return marotte.KiroNoticesPayload{}, false
	}
	k.gen = gen
	if slices.Equal(k.cur, list) {
		return marotte.KiroNoticesPayload{}, false
	}
	k.cur = list
	k.seq++
	return k.payloadLocked(), true
}

// retire refuses every list a generation before next sends from now on: that engine has exited.
func (k *kiroNotices) retire(next uint64) (marotte.KiroNoticesPayload, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.from = max(k.from, next)
	return k.dropLocked(next - 1)
}

// accountChanged records whether generation gen, the running engine, answers for an account no longer signed in. While
// it does its lists are refused; a sign-in that lifts it takes them again.
func (k *kiroNotices) accountChanged(gen uint64, signedOut bool) (marotte.KiroNoticesPayload, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.signedOut, k.stale = signedOut, gen
	if !signedOut {
		return marotte.KiroNoticesPayload{}, false
	}
	return k.dropLocked(gen)
}

// dropLocked empties the held list when a generation up to last sent it, reporting the payload and whether it held
// any.
func (k *kiroNotices) dropLocked(last uint64) (marotte.KiroNoticesPayload, bool) {
	if k.gen > last || len(k.cur) == 0 {
		return marotte.KiroNoticesPayload{}, false
	}
	k.cur = nil
	k.seq++
	return k.payloadLocked(), true
}

func (k *kiroNotices) view() marotte.KiroNoticesPayload {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.payloadLocked()
}

func (k *kiroNotices) payloadLocked() marotte.KiroNoticesPayload {
	return marotte.KiroNoticesPayload{
		Notices: append([]marotte.KiroNotice{}, k.cur...),
		Version: marotte.KiroNoticesVersion{BootMS: wirenum.Int64(k.boot), Seq: wirenum.CounterOf(k.seq)},
	}
}

// kasNotice is one item of the changed notification's list. Only the id and the content are required; the optional
// fields stay raw so a mistyped one is dropped alone.
type kasNotice struct {
	NotificationID json.RawMessage `json:"notificationId"`
	Severity       json.RawMessage `json:"severity"`
	Content        string          `json:"content"`
	LearnMoreURL   json.RawMessage `json:"learnMoreUrl"`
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
	id, ok := kiroNoticeID(item.NotificationID)
	if !ok {
		return marotte.KiroNotice{}, false
	}
	text := strings.TrimSpace(textsafe.SanitizeSingleLine(sanitize.Unicode(item.Content)))
	if r := []rune(text); len(r) > maxKiroNoticeRunes {
		text = string(r[:maxKiroNoticeRunes])
	}
	if !strings.ContainsFunc(text, visibleRune) {
		return marotte.KiroNotice{}, false
	}
	sev := marotte.KiroNoticeInfo
	if raw, ok := decodeJSONString(item.Severity); ok {
		if known, ok := kiroNoticeSeverities[raw]; ok {
			sev = known
		}
	}
	link, _ := decodeJSONString(item.LearnMoreURL)
	return marotte.KiroNotice{ID: id, Severity: sev, Text: text, LearnMoreURL: kiroNoticeLink(link)}, true
}

// kiroNoticeID is raw's id, which must arrive exactly as KAS sent it. Cleaning or cutting an id could merge two
// notices into one banner code, so one's dismissal would hide the other; so could the U+FFFD encoding/json puts in
// place of malformed UTF-8 or an unpaired surrogate escape.
func kiroNoticeID(raw json.RawMessage) (string, bool) {
	id, ok := decodeJSONString(raw)
	if !ok || id == "" || !wellFormedJSONString(raw) || utf8.RuneCountInString(id) > maxKiroNoticeIDRunes ||
		sanitize.Unicode(id) != id || textsafe.SanitizeSingleLine(id) != id {
		return "", false
	}
	return id, true
}

// decodeJSONString is raw decoded as a JSON string, false when it is absent or another type.
func decodeJSONString(raw json.RawMessage) (string, bool) {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// wellFormedJSONString reports whether raw, a JSON string literal decodeJSONString accepted, decodes with no
// replacement: valid UTF-8 and every \u surrogate escape paired, high then low.
func wellFormedJSONString(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	high := false
	for i := 0; i < len(raw); {
		r, n := escapedRune(raw[i:])
		var ok bool
		if high, ok = surrogateStep(high, r); !ok {
			return false
		}
		i += n
	}
	return !high
}

// escapedRune is the rune a \u escape at the start of b names and the escape's length, or -1 and the length of what
// else starts b: another escape's two bytes, or one byte.
func escapedRune(b []byte) (r rune, n int) {
	switch {
	case b[0] != '\\':
		return -1, 1
	case len(b) < 6 || b[1] != 'u':
		return -1, 2
	}
	v, err := strconv.ParseUint(string(b[2:6]), 16, 16)
	if err != nil {
		// Not four hex digits, which encoding/json refused already: no surrogate.
		return -1, 6
	}
	return rune(v), 6
}

// surrogateStep takes r after a pending high surrogate escape or none, reporting whether one is pending after it and
// false when r breaks a pair: a high one must be followed at once by a low one, and a low one needs it.
func surrogateStep(high bool, r rune) (next, ok bool) {
	switch {
	case utf16.IsSurrogate(r) && r < 0xDC00:
		return true, !high
	case utf16.IsSurrogate(r):
		return false, high
	default:
		return false, !high
	}
}

// visibleRune is a rune that shows: neither white space nor Unicode's Default_Ignorable_Code_Point (derived from
// Other_Default_Ignorable_Code_Point, Cf and Variation_Selector, less White_Space, U+FFF9..U+FFFB, U+13430..U+1343F
// and Prepended_Concatenation_Mark, per DerivedCoreProperties.txt).
func visibleRune(r rune) bool {
	if unicode.IsSpace(r) {
		return false
	}
	if (r >= 0xFFF9 && r <= 0xFFFB) || (r >= 0x13430 && r <= 0x1343F) ||
		unicode.Is(unicode.Prepended_Concatenation_Mark, r) {
		return true
	}
	return !unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Cf, unicode.Variation_Selector)
}

// kiroNoticeLink is raw as a plain https URL (plainHTTPSURL), or "".
func kiroNoticeLink(raw string) string {
	return plainHTTPSURL(raw, maxKiroNoticeURLBytes)
}

// plainHTTPSURL is raw as an https URL with a host and no userinfo, or "" for any other value, one past maxBytes, or one
// whose serialized form carries a control, bidi or other hidden rune: url.URL.String percent-encodes those in the path
// and the fragment but keeps RawQuery as sent.
func plainHTTPSURL(raw string, maxBytes int) string {
	if len(raw) > maxBytes {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	s := u.String()
	if len(s) > maxBytes || sanitize.Unicode(s) != s || textsafe.SanitizeSingleLine(s) != s {
		return ""
	}
	return s
}

// onKiroNotices replaces the held list with the one generation gen sent and announces it when it changed. A frame
// with no list keeps the held one.
func (rt *Runtime) onKiroNotices(ctx context.Context, _ marotte.ChatID, gen uint64, msg *marotte.RPCResponse) {
	list, err := decodeKiroNotices(msg.Params)
	if err != nil {
		slog.Warn("kiro notices: kiro-cli sent a list marotte cannot read, so the banners keep the last", "error", err)
		return
	}
	if p, changed := rt.kiroNotices.set(gen, list); changed {
		rt.Broadcast(ctx, marotte.NewEvent(marotte.EventKiroNotices, "", p))
	}
}

// retireKiroNotices withdraws generation gen's list as its engine exits: KAS holds the list in its process memory, and
// a next engine whose flag reads off never replaces it.
func (rt *Runtime) retireKiroNotices(gen uint64) {
	rt.announceKiroNotices(rt.kiroNotices.retire(gen + 1))
}

// kiroNoticesAccountChanged withdraws the running engine's list at a sign-out or account switch its restart has not
// applied yet: that engine answers for the old account until the restart, which waits for idle.
func (rt *Runtime) kiroNoticesAccountChanged() {
	// Read before the pending flags: a spawn numbers its generation before it promotes the signed-in account.
	_, gen := rt.engine.current()
	stale := rt.signin.signOutPending() || rt.signin.accountPending()
	rt.announceKiroNotices(rt.kiroNotices.accountChanged(gen, stale))
}

func (rt *Runtime) announceKiroNotices(p marotte.KiroNoticesPayload, changed bool) {
	if changed {
		rt.Broadcast(rt.lifecycle.shutdownCtx, marotte.NewEvent(marotte.EventKiroNotices, "", p))
	}
}

func (rt *Runtime) handleKiroNotices(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, rt.kiroNotices.view())
}
