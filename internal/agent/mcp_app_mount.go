package agent

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/translate"
)

const (
	// mcpAppMimeType is the MCP Apps extension's view type, the only content a mount serves.
	mcpAppMimeType = "text/html;profile=mcp-app"
	mcpAppDocBytes = 2 << 20
	// mcpAppResourceBudget bounds getResource, which reaches the MCP server.
	mcpAppResourceBudget = 15 * time.Second
	mcpAppIdle           = 10 * time.Minute
	// mcpAppTokenTTL is how long a mount's document token waits for the frame's one GET.
	mcpAppTokenTTL = 60 * time.Second
	// mcpAppMountsPerChat is the mounts a chat keeps past which an untouched one goes; mcpAppMountsCap is the hard
	// bound, past which the least recently touched goes even while on screen.
	mcpAppMountsPerChat = 8
	mcpAppMountsCap     = 32
	// mcpAppLive is how recently a mount on screen was touched: the host keeps a visible view alive every 2
	// minutes (KEEP_ALIVE_MS in mcp-app-host.ts).
	mcpAppLive     = 3 * time.Minute
	mcpAppGoneCode = "mount-gone"
)

// The reasons a mount answers the card's text output instead of a view, beside resolveMcpApp's.
const (
	mcpAppNoSession       = "no-session"
	mcpAppReplaced        = "session-replaced"
	mcpAppResourceRefused = "resource-refused"
	mcpAppResourceFailed  = "resource-failed"
	mcpAppNoView          = "no-view"
	mcpAppTooLarge        = "too-large"
)

// errMcpAppSessionMoved is a view read or call whose session is no longer the chat's.
var errMcpAppSessionMoved = errors.New("mcp app: the chat moved to another session")

var mcpAppReasons = map[string]string{
	mcpAppAmbiguous:      "This tool call id occurs more than once in the chat, so its app view cannot be bound to one call.",
	mcpAppInputCut:       "The call's input was cut when it was saved, so its app view would get partial arguments.",
	mcpAppResultCut:      "The call's result was not kept whole, so its app view would get no result.",
	mcpAppNoSession:      "The chat has no open session, so its app view cannot be read.",
	mcpAppReplaced:       "The chat moved to a new session after this call, so its app view cannot be bound to it.",
	mcpAppResourceFailed: "The MCP server's app view could not be read.",
	mcpAppNoView:         "The MCP server sent no app view.",
	mcpAppTooLarge:       "The app view is over 2 MiB.",
	mcpAppTooManyHosts:   "The app view asks for too many hosts.",
}

// mcpAppCSP is the resource's declared _meta.ui.csp.
type mcpAppCSP struct {
	ConnectDomains  []string `json:"connectDomains"`
	ResourceDomains []string `json:"resourceDomains"`
	FrameDomains    []string `json:"frameDomains"`
	BaseURIDomains  []string `json:"baseUriDomains"`
}

type mcpAppResource struct {
	Contents []struct {
		Text     *string `json:"text"`
		Blob     *string `json:"blob"`
		MimeType string  `json:"mimeType"`
		Meta     struct {
			UI struct {
				CSP mcpAppCSP `json:"csp"`
			} `json:"ui"`
		} `json:"_meta"`
	} `json:"contents"`
}

// mcpAppMount is one mounted view: the call it is bound to and the document its one-use token serves. ctx ends
// when the mount does (dispose, idle expiry, eviction), and with it the mount's calls and asks.
type mcpAppMount struct {
	ctx    context.Context
	cancel context.CancelFunc
	timer  *time.Timer
	// card is the per-call entry count of the card this mount is bound to, shared by its mounts.
	card *mcpAppCard
	// asks is each call of the view waiting on the reader's answer, by call id.
	asks    map[string]chan bool
	payload marotte.McpAppData
	// policy is the frame document's Content-Security-Policy, built at mount from the view's declared hosts.
	policy string
	last   time.Time
	// tokenUntil is when the unspent document token stops opening the document.
	tokenUntil time.Time
	chat       marotte.ChatID
	// session is the session the view was read on, the only one its calls go to.
	session string
	// revert is the chat's newest turn_revert when the view was bound; a later one re-resolves the card.
	revert string
	id     string
	token  string
	nonce  string
	turn   string
	callID string
	lane   string
	server string
	tool   string
	// resourceURI is the view this mount bound, which a settle compares against the call's settled view.
	resourceURI string
	// marker is the call id of the started counter row filed before m's first call past the card's cap ran, so a
	// restart before the counter is filed still leaves a row; markerMu orders the calls that race to file it.
	marker string
	html   []byte
	seq    uint64
	// inflight is the calls begun and not yet recorded; more is those of them past the card's cap, filed as one
	// counter once the mount has ended and inflight is zero.
	inflight int
	more     int
	markerMu sync.Mutex
	ended    bool
}

// mcpAppCardKey names one card: its chat, turn and tool call id.
type mcpAppCardKey struct {
	chat   marotte.ChatID
	turn   string
	callID string
}

// mcpAppCard is one card's state its mounts share, kept while any mount of the card or any of their calls lives: so
// two tabs share one cap on the per-call app_call entries its log holds, counted from the log at its first mount.
type mcpAppCard struct {
	key mcpAppCardKey
	// calls is the tool of each view call in flight, by call id: the owner of the asks those calls raise.
	calls map[string]string
	// server and session are the first mount's, which every mount of the card shares; the card outlives its mounts
	// while a call is in flight.
	server  string
	session string
	filed   int
	refs    int
}

// mcpAppMounts is the in-memory mount table; a restart drops every mount, which the host meets as mount-gone.
type mcpAppMounts struct {
	byID map[string]*mcpAppMount
	// byToken holds each mount's document token until the frame's GET spends it or the mount ends.
	byToken map[string]*mcpAppMount
	cards   map[mcpAppCardKey]*mcpAppCard
	// counter files a mount's count of calls past its card's cap; set by the runtime.
	counter func(m *mcpAppMount, more int)
	// after arms the idle timer through the runtime's drain gate, since an expiry may file a counter.
	after func(d time.Duration, fn func()) *time.Timer
	// open reports whether a card's call is still open (Runtime.openAppCall); set by the runtime.
	open        func(mcpAppCardKey) bool
	mu          sync.Mutex
	idle        time.Duration
	tokenTTL    time.Duration
	cancelGrace time.Duration
	seq         uint64
}

func newMcpAppMounts(after func(d time.Duration, fn func()) *time.Timer) *mcpAppMounts {
	return &mcpAppMounts{
		byID: map[string]*mcpAppMount{}, byToken: map[string]*mcpAppMount{}, cards: map[mcpAppCardKey]*mcpAppCard{},
		idle: mcpAppIdle, tokenTTL: mcpAppTokenTTL, cancelGrace: mcpAppCancelGrace, after: after,
	}
}

func mcpAppSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// add holds m. Past mcpAppMountsPerChat it evicts the chat's least recently touched mount once that one has gone
// mcpAppLive untouched, so a view on screen is never traded for another; past mcpAppMountsCap it evicts it anyway.
// filed is the per-call app_call entries the card's log held when m was read, which counts only for the card's first
// live mount.
func (t *mcpAppMounts) add(m *mcpAppMount, filed int) {
	m.ctx, m.cancel = context.WithCancel(context.Background())
	t.mu.Lock()
	key := mcpAppCardKey{chat: m.chat, turn: m.turn, callID: m.callID}
	if m.card = t.cards[key]; m.card == nil {
		m.card = &mcpAppCard{key: key, server: m.server, session: m.session, filed: filed}
		t.cards[key] = m.card
	}
	m.card.refs++
	t.seq++
	m.seq, m.last = t.seq, time.Now()
	m.tokenUntil = m.last.Add(t.tokenTTL)
	t.byID[m.id] = m
	t.byToken[m.token] = m
	var oldest *mcpAppMount
	n := 0
	for _, o := range t.byID {
		if o.chat != m.chat {
			continue
		}
		n++
		if oldest == nil || o.last.Before(oldest.last) || (o.last.Equal(oldest.last) && o.seq < oldest.seq) {
			oldest = o
		}
	}
	if n > mcpAppMountsCap || (n > mcpAppMountsPerChat && m.last.Sub(oldest.last) >= mcpAppLive) {
		t.dropLocked(oldest)
	} else {
		oldest = nil
	}
	m.timer = t.after(t.idle, func() { t.expire(m) })
	t.mu.Unlock()
	if oldest != nil {
		t.end(oldest)
	}
}

// end stops m's calls and asks, and files its counter when no call of it is still in flight. Called once per mount,
// after dropLocked.
func (t *mcpAppMounts) end(m *mcpAppMount) {
	m.timer.Stop()
	m.cancel()
	t.mu.Lock()
	m.ended = true
	t.releaseLocked(m.card)
	more := m.takeCounterLocked()
	t.mu.Unlock()
	if more > 0 {
		t.counter(m, more)
	}
}

func (t *mcpAppMounts) releaseLocked(c *mcpAppCard) {
	c.refs--
	if c.refs == 0 {
		delete(t.cards, c.key)
	}
}

// takeCounterLocked answers the count m's counter files and clears it, zero until m ended with no call in flight.
func (m *mcpAppMount) takeCounterLocked() int {
	if !m.ended || m.inflight > 0 {
		return 0
	}
	more := m.more
	m.more = 0
	return more
}

// beginCall admits m's view call callID of tool into m, false once m has ended. Every admitted call is recorded once.
func (t *mcpAppMounts) beginCall(m *mcpAppMount, callID, tool string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m.ended || t.byID[m.id] != m {
		return false
	}
	m.inflight++
	m.card.refs++
	if m.card.calls == nil {
		m.card.calls = map[string]string{}
	}
	m.card.calls[callID] = tool
	return true
}

// claimRow takes one of the card's per-call entries for a call, false once the card holds mcpAppCallsPerCard.
func (t *mcpAppMounts) claimRow(m *mcpAppMount) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return m.claimRowLocked()
}

func (m *mcpAppMount) claimRowLocked() bool {
	if m.card.filed >= mcpAppCallsPerCard {
		return false
	}
	m.card.filed++
	return true
}

// unclaimRow gives back a claim whose row was never written.
func (t *mcpAppMounts) unclaimRow(m *mcpAppMount) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m.card.filed--
}

// endCall settles admitted call callID. A call whose start was filed already holds its entry; any other gets one when
// the card has room (file), else it is counted. more is the counter m files now; idle is true when callID was the
// card's last call in flight, so the asks its calls raised have no owner left.
func (t *mcpAppMounts) endCall(m *mcpAppMount, callID string, started bool) (file bool, more int, idle bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m.inflight--
	delete(m.card.calls, callID)
	idle = len(m.card.calls) == 0
	if !started {
		if file = m.claimRowLocked(); !file {
			m.more++
		}
	}
	t.releaseLocked(m.card)
	return file, m.takeCounterLocked(), idle
}

// viewCall answers chatID's card for tool call toolCallID read on session: its server, the tool of its in-flight
// view calls ("" when they are of several), and whether one is in flight. A card whose call is still open is none:
// its view can make no call yet (handleMcpAppCall), so an elicitation then is the model's own call's.
func (t *mcpAppMounts) viewCall(chatID marotte.ChatID, session, toolCallID string) (server, tool string, state translate.ViewCallState) {
	t.mu.Lock()
	idle, found := mcpAppCardKey{}, false
	for key, c := range t.cards {
		if key.chat != chatID || key.callID != toolCallID || c.session != session {
			continue
		}
		if len(c.calls) == 0 {
			idle, found, server = key, true, c.server
			break
		}
		for _, name := range c.calls {
			if tool != "" && name != tool {
				t.mu.Unlock()
				return c.server, "", translate.ViewCallLive
			}
			tool = name
		}
		t.mu.Unlock()
		return c.server, tool, translate.ViewCallLive
	}
	t.mu.Unlock()
	// After the unlock: open takes the turn's lock.
	if !found || t.open(idle) {
		return "", "", translate.ViewCallNone
	}
	return server, "", translate.ViewCallIdle
}

func (t *mcpAppMounts) noteRevert(m *mcpAppMount, revert string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m.revert = revert
}

// holdAsk holds an ask for m's call callID until answerAsk delivers the reader's answer; false once m has ended.
func (t *mcpAppMounts) holdAsk(m *mcpAppMount, callID string) (<-chan bool, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m.ended {
		return nil, false
	}
	if m.asks == nil {
		m.asks = map[string]chan bool{}
	}
	ch := make(chan bool, 1)
	m.asks[callID] = ch
	return ch, true
}

func (t *mcpAppMounts) dropAsk(m *mcpAppMount, callID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(m.asks, callID)
}

// answerAsk delivers allow to the ask callID the live mount id holds: live is false for a mount that is not live,
// held false when it holds no such ask.
func (t *mcpAppMounts) answerAsk(id, callID string, allow bool) (live, held bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.byID[id]
	if !ok {
		return false, false
	}
	m.last = time.Now()
	ch, ok := m.asks[callID]
	if !ok {
		return true, false
	}
	delete(m.asks, callID)
	ch <- allow
	return true, true
}

// expire ends m once it has been idle for the table's idle time; a touch since the timer was armed re-arms it.
func (t *mcpAppMounts) expire(m *mcpAppMount) {
	t.mu.Lock()
	if t.byID[m.id] != m {
		t.mu.Unlock()
		return
	}
	if left := t.idle - time.Since(m.last); left > 0 {
		m.timer.Reset(left)
		t.mu.Unlock()
		return
	}
	t.dropLocked(m)
	t.mu.Unlock()
	t.end(m)
}

func (t *mcpAppMounts) dropLocked(m *mcpAppMount) {
	delete(t.byID, m.id)
	delete(t.byToken, m.token)
}

// document answers the mount whose unexpired document token tok is and its view, spending the token and dropping
// the view when spend is set: nothing serves it again.
func (t *mcpAppMounts) document(tok string, spend bool) (*mcpAppMount, []byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.byToken[tok]
	if !ok {
		return nil, nil, false
	}
	now := time.Now()
	if now.After(m.tokenUntil) {
		delete(t.byToken, tok)
		return nil, nil, false
	}
	html := m.html
	if spend {
		delete(t.byToken, tok)
		m.html = nil
	}
	m.last = now
	return m, html, true
}

// touch answers the live mount id and counts the request against its idle time. The id alone names the mount: it
// is a 32-byte secret only the tab that mounted it holds.
func (t *mcpAppMounts) touch(id string) (*mcpAppMount, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.byID[id]
	if !ok {
		return nil, false
	}
	m.last = time.Now()
	return m, true
}

// endChat ends every mount of chatID; each host meets mount-gone and remounts through the session check.
func (t *mcpAppMounts) endChat(chatID marotte.ChatID) {
	t.mu.Lock()
	var ended []*mcpAppMount
	for _, m := range t.byID {
		if m.chat == chatID {
			t.dropLocked(m)
			ended = append(ended, m)
		}
	}
	t.mu.Unlock()
	for _, m := range ended {
		t.end(m)
	}
}

func (t *mcpAppMounts) dispose(id string) bool {
	t.mu.Lock()
	m, ok := t.byID[id]
	if ok {
		t.dropLocked(m)
	}
	t.mu.Unlock()
	if !ok {
		return false
	}
	t.end(m)
	return true
}

func (rt *Runtime) registerMcpAppRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/chats/{id}/mcp-apps", rt.handleMcpAppMount)
	mux.HandleFunc("PUT "+marotte.McpAppMountPathPrefix+"{mount}", rt.handleMcpAppKeepAlive)
	mux.HandleFunc("DELETE "+marotte.McpAppMountPathPrefix+"{mount}", rt.handleMcpAppDispose)
	mux.HandleFunc("POST "+marotte.McpAppMountPathPrefix+"{mount}/calls", rt.handleMcpAppCall)
	mux.HandleFunc("POST "+marotte.McpAppMountPathPrefix+"{mount}/asks/{call}", rt.handleMcpAppAsk)
	mux.HandleFunc("GET "+marotte.McpAppMountPathPrefix+"{mount}/settle", rt.handleMcpAppSettle)
	mux.HandleFunc(marotte.McpAppPathPrefix+"{token}", rt.handleMcpAppDocument)
}

// handleMcpAppMount mounts the view of the one call the body names, read from that exact entry of the chat's log.
func (rt *Runtime) handleMcpAppMount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ids.ValidChatID(id) {
		httpreply.BadRequest(w, ids.ErrMsgInvalidChatID)
		return
	}
	var req marotte.McpAppMountRequest
	if !httpreply.DecodeJSON(w, r, &req) {
		return
	}
	if !ids.ValidMessageID(req.Turn) || !validJobRef(req.ToolCallID) {
		httpreply.BadRequest(w, "The turn or tool call id is not valid.")
		return
	}
	chatID := marotte.ChatID(id)
	// A rewind between this read and the view's would leave the view bound to a call the engine dropped.
	revert, _ := rt.chatStore.NewestRevert(r.Context(), chatID)
	entries, err := rt.coord.chatStore.All(r.Context(), chatID)
	if errors.Is(err, chat.ErrChatNotFound) || errors.Is(err, chat.ErrTombstoned) {
		httpreply.NotFound(w, "The chat does not exist.")
		return
	}
	if err != nil {
		httpreply.ServerError(w, "The chat could not be read.", err)
		return
	}
	target, err := resolveMcpApp(entries, req.Turn, req.ToolCallID, rt.openCallsOf(chatID))
	if errors.Is(err, errNoMcpApp) {
		httpreply.NotFound(w, "This tool call has no app view.")
		return
	}
	if err != nil {
		httpreply.ServerError(w, "The chat could not be read.", err)
		return
	}
	if target.Fallback != "" {
		answerMcpAppFallback(w, target.Fallback, "")
		return
	}
	html, csp, session, fallback, reason := rt.readMcpAppView(r, chatID, &target, req.ToolCallID)
	if fallback != "" {
		answerMcpAppFallback(w, fallback, reason)
		return
	}
	if now, _ := rt.chatStore.NewestRevert(r.Context(), chatID); now != revert {
		answerMcpAppFallback(w, mcpAppReplaced, "")
		return
	}
	policy, ok := mcpAppPolicy(&csp)
	if !ok {
		answerMcpAppFallback(w, mcpAppTooManyHosts, "")
		return
	}
	m := &mcpAppMount{
		payload: marotte.McpAppData{Arguments: target.Arguments, Result: target.App.Result},
		policy:  policy, html: html, chat: chatID, session: session, revert: revert,
		id: mcpAppSecret(), token: mcpAppSecret(), nonce: mcpAppSecret(),
		turn: req.Turn, callID: req.ToolCallID, lane: target.Lane,
		server: target.App.ServerName, tool: target.App.ToolName, resourceURI: target.App.ResourceURI,
	}
	rt.mcpApps.add(m, appCallsFiled(entries, req.Turn, req.ToolCallID))
	httpserver.WriteJSON(w, marotte.McpAppMount{
		Mount: m.id, Token: m.token, Nonce: m.nonce, Payload: &m.payload, Tool: m.tool, Server: m.server,
		Unattended: rt.mcpAppUnattended(r.Context(), chatID), Running: target.Running,
	})
}

// handleMcpAppSettle answers how the mount's call ended, read from the chat's record, so a view mounted while the
// call ran gets the call's result from the server, never from the client. 409 while the call is open.
func (rt *Runtime) handleMcpAppSettle(w http.ResponseWriter, r *http.Request) {
	m, ok := rt.mcpApps.touch(r.PathValue("mount"))
	if !ok {
		answerMcpAppGone(w)
		return
	}
	if _, open := rt.openAppCall(m.chat, m.turn, m.callID); open {
		answerMcpAppOpen(w)
		return
	}
	if err := rt.mcpAppStillBound(r.Context(), m); errors.Is(err, errMcpAppRewound) {
		answerMcpAppGone(w)
		return
	} else if err != nil {
		httpreply.ServerError(w, "The chat could not be read.", err)
		return
	}
	entries, err := rt.chatStore.All(r.Context(), m.chat)
	if err != nil {
		httpreply.ServerError(w, "The chat could not be read.", err)
		return
	}
	at, err := findAppCall(entries, m.turn, m.callID)
	switch {
	case errors.Is(err, errNoMcpApp):
		answerMcpAppGone(w)
	case err != nil:
		httpreply.ServerError(w, "The chat could not be read.", err)
	case at.res == nil:
		answerMcpAppOpen(w)
	default:
		httpserver.WriteJSON(w, mcpAppSettleOf(at.res, m))
	}
}

// mcpAppSettleOf is the outcome res gives m's view. A call that completed with no view named one marotte refuses
// (mcpAppFrom), so it remounts into what a reload shows; one that failed or stopped with none never answered.
func mcpAppSettleOf(res *marotte.EntryToolResult, m *mcpAppMount) marotte.McpAppSettle {
	app := res.McpApp
	switch {
	case app == nil && res.Status == marotte.ToolCompleted:
		return marotte.McpAppSettle{Remount: true}
	case app == nil && res.Status == marotte.ToolFailed:
		return marotte.McpAppSettle{Cancelled: "The tool call failed."}
	case app == nil:
		return marotte.McpAppSettle{Cancelled: "The tool call was stopped."}
	case app.ServerName != m.server || app.ResourceURI != m.resourceURI:
		return marotte.McpAppSettle{Remount: true}
	case app.ResultCut || app.ResultOmitted || len(app.Result) == 0:
		return marotte.McpAppSettle{Fallback: mcpAppResultCut, Reason: mcpAppReasons[mcpAppResultCut]}
	default:
		return marotte.McpAppSettle{Result: app.Result}
	}
}

func answerMcpAppOpen(w http.ResponseWriter) {
	httpreply.Conflict(w, "The tool call has not ended.")
}

// readMcpAppView reads the call's view through its appToolCallId on the session the call's turn went out on, so
// KAS reads it from the server that answered that call; a fallback code with its reason when there is none to mount.
func (rt *Runtime) readMcpAppView(r *http.Request, chatID marotte.ChatID, t *mcpAppTarget, callID string) (html []byte, csp mcpAppCSP, session, fallback, reason string) {
	sb := rt.coord.bridgeFor(chatID)
	if sb == nil || !sb.hasSession() {
		return nil, csp, "", mcpAppNoSession, ""
	}
	var res mcpAppResource
	ctx, cancel := context.WithTimeout(r.Context(), mcpAppResourceBudget)
	defer cancel()
	err := sb.use(ctx, func(ctx context.Context, s engineSession) error {
		if session = string(s.SessionID()); !t.onSession(session) {
			return errMcpAppSessionMoved
		}
		raw, callErr := observerCall(ctx, s, marotte.MethodMCPGetResource, marotte.MethodMCPGetResource, map[string]any{
			"serverName": t.App.ServerName, "uri": t.App.ResourceURI, "appToolCallId": callID,
		})
		if callErr != nil {
			return callErr
		}
		return json.Unmarshal(raw, &res)
	})
	if errors.Is(err, errMcpAppSessionMoved) {
		return nil, csp, "", mcpAppReplaced, ""
	}
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok {
		return nil, csp, "", mcpAppResourceRefused, rpcerr.Text(rpc)
	}
	if err != nil {
		if r.Context().Err() == nil {
			slog.Warn("mcp app: getResource", "chat_id", chatID, "server", t.App.ServerName, "error", err)
		}
		return nil, csp, "", mcpAppResourceFailed, ""
	}
	html, csp, fallback = mcpAppView(&res)
	return html, csp, session, fallback, ""
}

// mcpAppView is the first app-view content's HTML and its declared CSP, or the fallback code when there is none
// within mcpAppDocBytes.
func mcpAppView(res *mcpAppResource) (html []byte, csp mcpAppCSP, fallback string) {
	for i := range res.Contents {
		c := &res.Contents[i]
		if c.MimeType != mcpAppMimeType {
			continue
		}
		switch {
		case c.Text != nil:
			html = []byte(*c.Text)
		case c.Blob != nil:
			b, err := base64.StdEncoding.DecodeString(*c.Blob)
			if err != nil {
				return nil, mcpAppCSP{}, mcpAppNoView
			}
			html = b
		default:
			continue
		}
		if len(html) > mcpAppDocBytes {
			return nil, mcpAppCSP{}, mcpAppTooLarge
		}
		return html, c.Meta.UI.CSP, ""
	}
	return nil, mcpAppCSP{}, mcpAppNoView
}

func answerMcpAppFallback(w http.ResponseWriter, fallback, reason string) {
	if reason == "" {
		reason = mcpAppReasons[fallback]
	}
	httpserver.WriteJSON(w, marotte.McpAppMount{Fallback: fallback, Reason: reason})
}

func answerMcpAppGone(w http.ResponseWriter) {
	httpserver.WriteJSONStatus(w, http.StatusGone, httpreply.ErrorJSONWithCode("The app view expired.", mcpAppGoneCode))
}

func (rt *Runtime) handleMcpAppKeepAlive(w http.ResponseWriter, r *http.Request) {
	if _, ok := rt.mcpApps.touch(r.PathValue("mount")); !ok {
		answerMcpAppGone(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (rt *Runtime) handleMcpAppDispose(w http.ResponseWriter, r *http.Request) {
	if !rt.mcpApps.dispose(r.PathValue("mount")) {
		answerMcpAppGone(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
