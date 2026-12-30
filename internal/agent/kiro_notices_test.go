package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/marotte"
)

func kiroNoticesFrame(params string) *marotte.RPCResponse {
	return &marotte.RPCResponse{Method: methodKiroInAppNotificationsChanged, Params: json.RawMessage(params)}
}

// kasNoticeJSON is one item of the list in the shape KAS sends it.
func kasNoticeJSON(id, severity, content, learnMore string) string {
	item := map[string]string{"notificationId": id, "severity": severity, "content": content}
	if learnMore != "" {
		item["learnMoreUrl"] = learnMore
	}
	b, err := json.Marshal(item)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func kasNoticesJSON(items ...string) string {
	return `{"notifications":[` + strings.Join(items, ",") + `]}`
}

// pushKiroNotices delivers params through a lane's real dispatch path and returns the kiro_notices payloads it
// broadcast.
func pushKiroNotices(t *testing.T, h *Runtime, br *fakeBridge, params string) []marotte.KiroNoticesPayload {
	t.Helper()
	since := lastOffset(h)
	h.translateACPEvent("c1", br, kiroNoticesFrame(params))
	return payloadsOfType[marotte.KiroNoticesPayload](t, bufferedSince(h, since), marotte.EventKiroNotices)
}

func lastOffset(h *Runtime) uint64 {
	var last uint64
	for _, e := range h.bus.fanout.Snapshot(sse.All()) {
		last = max(last, e.Offset)
	}
	return last
}

func kiroNoticesView(t *testing.T, h *Runtime) (marotte.KiroNoticesPayload, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleKiroNotices(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/kiro-notices", http.NoBody))
	var p marotte.KiroNoticesPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("GET /api/kiro-notices = %d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return p, rec.Body.String()
}

func TestKiroNotices_HoldsAPushedListAndBroadcastsIt(t *testing.T) {
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })

	got := pushKiroNotices(t, h, br, kasNoticesJSON(
		kasNoticeJSON("n1", "INFO", "Scheduled maintenance tonight", "https://kiro.dev/status"),
		kasNoticeJSON("n2", "WARNING", "Your trial ends in 3 days", ""),
		kasNoticeJSON("n3", "CRITICAL", "Service disruption", ""),
	))
	want := []marotte.KiroNotice{
		{ID: "n1", Severity: marotte.KiroNoticeInfo, Text: "Scheduled maintenance tonight", LearnMoreURL: "https://kiro.dev/status"},
		{ID: "n2", Severity: marotte.KiroNoticeWarning, Text: "Your trial ends in 3 days"},
		{ID: "n3", Severity: marotte.KiroNoticeCritical, Text: "Service disruption"},
	}
	if len(got) != 1 {
		t.Fatalf("kiro_notices events = %d, want 1", len(got))
	}
	if !slices.Equal(got[0].Notices, want) {
		t.Errorf("broadcast notices = %+v, want %+v", got[0].Notices, want)
	}
	if got[0].Version.BootMS != h.engine.boot || got[0].Version.Seq != 1 {
		t.Errorf("version = %+v, want boot %d seq 1", got[0].Version, h.engine.boot)
	}
	view, _ := kiroNoticesView(t, h)
	if !slices.Equal(view.Notices, want) || view.Version != got[0].Version {
		t.Errorf("GET /api/kiro-notices = %+v, want the broadcast list", view)
	}
}

func noticeIDs(ns []marotte.KiroNotice) []string {
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, n.ID)
	}
	return out
}

// The list comes from AWS's control plane through KAS, so marotte applies KAS's bounds itself.
func TestKiroNotices_AppliesTheBounds(t *testing.T) {
	long := strings.Repeat("é", 150) + strings.Repeat("x", 150)
	for _, tc := range []struct {
		name  string
		items []string
		ids   []string
	}{{
		name: "at most four",
		items: []string{
			kasNoticeJSON("a", "INFO", "1", ""), kasNoticeJSON("b", "INFO", "2", ""), kasNoticeJSON("c", "INFO", "3", ""),
			kasNoticeJSON("d", "INFO", "4", ""), kasNoticeJSON("e", "INFO", "5", ""), kasNoticeJSON("f", "INFO", "6", ""),
		},
		ids: []string{"a", "b", "c", "d"},
	}, {
		name: "invalid items do not count toward four",
		items: []string{
			kasNoticeJSON("", "INFO", "no id", ""), kasNoticeJSON("a", "INFO", "1", ""), `{"notificationId":7}`, `"text"`,
			kasNoticeJSON("b", "INFO", "   ", ""), kasNoticeJSON("c", "INFO", "\u200b\u202e", ""),
			kasNoticeJSON("d", "INFO", "2", ""), kasNoticeJSON("e", "INFO", "3", ""), kasNoticeJSON("f", "INFO", "4", ""),
			kasNoticeJSON("g", "INFO", "5", ""),
		},
		ids: []string{"a", "d", "e", "f"},
	}, {
		name:  "missing content",
		items: []string{`{"notificationId":"a","severity":"INFO"}`, kasNoticeJSON("b", "INFO", "kept", "")},
		ids:   []string{"b"},
	}, {
		name: "an id past 128 runes is dropped, never cut into another's",
		items: []string{
			kasNoticeJSON(strings.Repeat("é", 128), "INFO", "at the bound", ""),
			kasNoticeJSON(strings.Repeat("é", 129), "INFO", "past the bound", ""),
			kasNoticeJSON(strings.Repeat("A", 200)+"1", "INFO", "long one", ""),
			kasNoticeJSON(strings.Repeat("A", 200)+"2", "INFO", "long two", ""),
		},
		ids: []string{strings.Repeat("é", 128)},
	}, {
		name: "an id sanitizing would change is dropped",
		items: []string{
			kasNoticeJSON("a\u200b", "INFO", "zero width", ""), kasNoticeJSON("b\u202e", "INFO", "bidi", ""),
			kasNoticeJSON("c\n", "INFO", "newline", ""), kasNoticeJSON("d\x1b", "INFO", "escape", ""),
			kasNoticeJSON("e", "INFO", "clean", ""),
		},
		ids: []string{"e"},
	}, {
		name: "content that shows nothing is dropped",
		items: []string{
			kasNoticeJSON("a", "INFO", "\u034f\ufe0f\u115f \U000E0100", ""), kasNoticeJSON("b", "INFO", "cafe\u0301 \u2764\ufe0f", ""),
		},
		ids: []string{"b"},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			list, err := decodeKiroNotices(json.RawMessage(kasNoticesJSON(tc.items...)))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got := noticeIDs(list); strings.Join(got, ",") != strings.Join(tc.ids, ",") {
				t.Errorf("ids = %q, want %q", got, tc.ids)
			}
		})
	}

	list, err := decodeKiroNotices(json.RawMessage(kasNoticesJSON(kasNoticeJSON("a", "INFO", long, ""))))
	if err != nil || len(list) != 1 {
		t.Fatalf("decode long = %+v, %v", list, err)
	}
	if hidden := strings.Repeat("\u034f", 200) + "x"; func() bool {
		l, _ := decodeKiroNotices(json.RawMessage(kasNoticesJSON(kasNoticeJSON("h", "INFO", hidden, ""))))
		return len(l) != 0
	}() {
		t.Error("content whose first 200 runes show nothing was kept, want it dropped after the cut")
	}
	if text := list[0].Text; utf8.RuneCountInString(text) != 200 || !utf8.ValidString(text) || text != string([]rune(long)[:200]) {
		t.Errorf("text = %d runes %q, want the first 200 runes of the content", utf8.RuneCountInString(text), text)
	}
}

func TestKiroNotices_ARepeatedIDKeepsTheFirstWhole(t *testing.T) {
	list, err := decodeKiroNotices(json.RawMessage(kasNoticesJSON(
		kasNoticeJSON("a", "INFO", "first", ""), kasNoticeJSON("a", "WARNING", "second", "https://kiro.dev/2"),
	)))
	want := []marotte.KiroNotice{{ID: "a", Severity: marotte.KiroNoticeInfo, Text: "first"}}
	if err != nil || !slices.Equal(list, want) {
		t.Errorf("decode = %+v, %v; want %+v", list, err, want)
	}
}

// encoding/json decodes malformed UTF-8 and an unpaired surrogate escape to U+FFFD, so such an id would share a
// banner code and a dismissal with another; only the malformed item is dropped.
func TestKiroNotices_DropsAMalformedID(t *testing.T) {
	list, err := decodeKiroNotices(json.RawMessage(`{"notifications":[` +
		`{"notificationId":"a\ud800","content":"lone high"},` +
		`{"notificationId":"a\udc00","content":"lone low"},` +
		`{"notificationId":"a\ude00\ud83d","content":"reversed pair"},` +
		"{\"notificationId\":\"a\xff\",\"content\":\"bad utf-8\"}," +
		`{"notificationId":"a�","content":"literal replacement"},` +
		`{"notificationId":"b\ud83d\ude00","content":"escaped pair"},` +
		`{"notificationId":"c😀","content":"supplementary"}]}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var got []string
	for _, n := range list {
		got = append(got, n.ID+"="+n.Text)
	}
	want := []string{"a\uFFFD=literal replacement", "b\U0001F600=escaped pair", "c\U0001F600=supplementary"}
	if !slices.Equal(got, want) {
		t.Errorf("notices = %q, want %q", got, want)
	}
}

func TestKiroNotices_MakesHostileContentPlainText(t *testing.T) {
	for _, tc := range []struct{ content, want string }{
		{"<img src=x onerror=alert(1)>", "<img src=x onerror=alert(1)>"},
		{"pay\u202eyap \u2066now\u2069", "payyap now"},
		{"in\u200bvis\u00adible\U000E0041\U000E0042", "invisible"},
		{"line\none\x1b[31mred\x00end", "line one [31mred end"},
		{"  padded\t", "padded"},
		{"cafe\u0301 \u2764\ufe0f", "cafe\u0301 \u2764\ufe0f"},
	} {
		list, err := decodeKiroNotices(json.RawMessage(kasNoticesJSON(kasNoticeJSON("a", "INFO", tc.content, ""))))
		if err != nil || len(list) != 1 {
			t.Fatalf("decode %q = %+v, %v", tc.content, list, err)
		}
		if list[0].Text != tc.want {
			t.Errorf("text of %q = %q, want %q", tc.content, list[0].Text, tc.want)
		}
	}
}

// A Learn more link is only an https page of at most 8 KiB with no hidden rune; any other value drops the link and
// keeps the notice.
func TestKiroNotices_KeepsOnlyAnHTTPSLearnMoreURL(t *testing.T) {
	atBound := "https://kiro.dev/" + strings.Repeat("a", maxKiroNoticeURLBytes-len("https://kiro.dev/"))
	for _, tc := range []struct{ raw, want string }{
		{atBound, atBound},
		{atBound + "a", ""},
		{"https://kiro.dev/?a=\u202eb", ""},
		{"https://kiro.dev/?a=\u200bb", ""},
		{"https://kiro.dev/?a=\u0085b", ""},
		{"https://kiro.dev/#\u2066x", "https://kiro.dev/#%E2%81%A6x"},
		{"https://kiro.dev/x", "https://kiro.dev/x"},
		{"HTTPS://kiro.dev/a?b=c#d", "https://kiro.dev/a?b=c#d"},
		{"https://kiro.dev/\u202ex", "https://kiro.dev/%E2%80%AEx"},
		{"javascript:alert(1)", ""},
		{"http://kiro.dev", ""},
		{"data:text/html,<script>alert(1)</script>", ""},
		{"//evil.example", ""},
		{"/relative", ""},
		{"https://user:pw@kiro.dev", ""},
		{"https://", ""},
		{"https:kiro.dev", ""},
		{"https://kiro.dev/\nx", ""},
	} {
		list, err := decodeKiroNotices(json.RawMessage(kasNoticesJSON(kasNoticeJSON("a", "INFO", "text", tc.raw))))
		if err != nil || len(list) != 1 {
			t.Fatalf("decode url %q = %+v, %v; want the notice kept", tc.raw, list, err)
		}
		if got := list[0].LearnMoreURL; got != tc.want {
			t.Errorf("learn more of %q = %q, want %q", tc.raw, got, tc.want)
		}
	}

	// Four notices at the bound still fit one SSE frame, so the list is announced.
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	huge := "https://kiro.dev/" + strings.Repeat("a", 1<<20)
	got := pushKiroNotices(t, h, br, kasNoticesJSON(kasNoticeJSON("a", "INFO", "one", atBound),
		kasNoticeJSON("b", "INFO", "two", atBound), kasNoticeJSON("c", "INFO", "three", atBound),
		kasNoticeJSON("d", "INFO", "four", huge)))
	if len(got) != 1 || len(got[0].Notices) != 4 || got[0].Notices[3].LearnMoreURL != "" {
		t.Errorf("events = %+v, want one list of four whose last lost its oversized link", got)
	}
}

// An optional field of the wrong type is dropped alone: the notice keeps its id and content.
func TestKiroNotices_KeepsANoticeWhoseOptionalFieldIsMistyped(t *testing.T) {
	list, err := decodeKiroNotices(json.RawMessage(`{"notifications":[` +
		`{"notificationId":"a","severity":3,"content":"numeric severity","learnMoreUrl":"https://kiro.dev/a"},` +
		`{"notificationId":"b","severity":"WARNING","content":"object link","learnMoreUrl":{"href":"https://kiro.dev"}},` +
		`{"notificationId":"c","severity":null,"content":"null fields","learnMoreUrl":null}]}`))
	want := []marotte.KiroNotice{
		{ID: "a", Severity: marotte.KiroNoticeInfo, Text: "numeric severity", LearnMoreURL: "https://kiro.dev/a"},
		{ID: "b", Severity: marotte.KiroNoticeWarning, Text: "object link"},
		{ID: "c", Severity: marotte.KiroNoticeInfo, Text: "null fields"},
	}
	if err != nil || !slices.Equal(list, want) {
		t.Errorf("decode = %+v, %v; want %+v", list, err, want)
	}
}

func TestKiroNotices_MapsSeverityAsKASDoes(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want marotte.KiroNoticeSeverity
	}{
		{"INFO", marotte.KiroNoticeInfo},
		{"WARNING", marotte.KiroNoticeWarning},
		{"CRITICAL", marotte.KiroNoticeCritical},
		{"notice", marotte.KiroNoticeInfo},
		{"warning", marotte.KiroNoticeInfo},
		{"", marotte.KiroNoticeInfo},
	} {
		list, err := decodeKiroNotices(json.RawMessage(kasNoticesJSON(kasNoticeJSON("a", tc.raw, "text", ""))))
		if err != nil || len(list) != 1 || list[0].Severity != tc.want {
			t.Errorf("severity %q = %+v, %v; want %q", tc.raw, list, err, tc.want)
		}
	}
}

// An unreadable frame keeps the banners shown, an unchanged list announces nothing, and an empty one withdraws them.
func TestKiroNotices_ReplacesTheListOnlyWhenItChanges(t *testing.T) {
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	one := kasNoticesJSON(kasNoticeJSON("n1", "INFO", "hello", ""))
	if got := pushKiroNotices(t, h, br, one); len(got) != 1 {
		t.Fatalf("first push events = %d, want 1", len(got))
	}
	for _, params := range []string{`not json`, `{}`, `{"notifications":null}`, `{"notifications":"x"}`, one} {
		if got := pushKiroNotices(t, h, br, params); len(got) != 0 {
			t.Errorf("push %s broadcast %+v, want nothing", params, got)
		}
		if view, _ := kiroNoticesView(t, h); noticeIDs(view.Notices)[0] != "n1" || view.Version.Seq != 1 {
			t.Errorf("after %s view = %+v, want n1 at seq 1", params, view)
		}
	}
	got := pushKiroNotices(t, h, br, `{"notifications":[]}`)
	if len(got) != 1 || len(got[0].Notices) != 0 || got[0].Version.Seq != 2 {
		t.Errorf("empty push events = %+v, want one empty list at seq 2", got)
	}
	if got := pushKiroNotices(t, h, br, `{"notifications":[]}`); len(got) != 0 {
		t.Errorf("second empty push broadcast %+v, want nothing", got)
	}
}

// KAS holds the list in its process memory, and a next engine whose flag reads off sends nothing, so an engine's exit
// withdraws the list it pushed, and a list of that engine a lane still held is refused.
func TestKiroNotices_EngineExitWithdrawsTheList(t *testing.T) {
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	gen := br.Generation()
	pushKiroNotices(t, h, br, kasNoticesJSON(kasNoticeJSON("n1", "INFO", "hello", "")))

	since := lastOffset(h)
	h.onEngineExit(gen)
	got := payloadsOfType[marotte.KiroNoticesPayload](t, bufferedSince(h, since), marotte.EventKiroNotices)
	if len(got) != 1 || len(got[0].Notices) != 0 || got[0].Version.Seq != 2 {
		t.Errorf("engine exit events = %+v, want one empty list at seq 2", got)
	}

	if got := pushKiroNotices(t, h, br, kasNoticesJSON(kasNoticeJSON("n2", "INFO", "late", ""))); len(got) != 0 {
		t.Errorf("the exited engine's late list broadcast %+v, want it refused", got)
	}
	if view, _ := kiroNoticesView(t, h); len(view.Notices) != 0 {
		t.Errorf("view after the exited engine's late list = %+v, want empty", view)
	}

	since = lastOffset(h)
	h.onEngineExit(gen)
	if got := payloadsOfType[marotte.KiroNoticesPayload](t, bufferedSince(h, since), marotte.EventKiroNotices); len(got) != 0 {
		t.Errorf("engine exit with no list broadcast %+v, want nothing", got)
	}

	br.openedBy(gen + 1)
	if got := pushKiroNotices(t, h, br, kasNoticesJSON(kasNoticeJSON("n3", "INFO", "next engine", ""))); len(got) != 1 {
		t.Errorf("the next engine's list events = %+v, want it announced", got)
	}
}

// The engine answers for the signed-out account until it restarts, which waits for a running turn or run, so the
// sign-out withdraws its list at once and refuses the lists it sends meanwhile.
func TestKiroNotices_SignOutWithdrawsTheRunningEnginesList(t *testing.T) {
	t.Parallel()
	h, src, _, signOut := signOutFixture(t, true)
	executingLease(t, h, "wf_1")
	old := src.current()
	h.engineFrame(old, kiroNoticesFrame(kasNoticesJSON(kasNoticeJSON("n1", "INFO", "old account", ""))))
	if view, _ := kiroNoticesView(t, h); len(view.Notices) != 1 {
		t.Fatalf("Setup: view = %+v, want the old account's notice", view)
	}

	since := lastOffset(h)
	signOut()
	got := payloadsOfType[marotte.KiroNoticesPayload](t, bufferedSince(h, since), marotte.EventKiroNotices)
	if len(got) != 1 || len(got[0].Notices) != 0 {
		t.Errorf("sign-out events = %+v, want one empty list", got)
	}
	assertNoRestart(t, src, "a run executes")
	h.engineFrame(old, kiroNoticesFrame(kasNoticesJSON(kasNoticeJSON("n2", "INFO", "old account again", ""))))
	if view, _ := kiroNoticesView(t, h); len(view.Notices) != 0 {
		t.Errorf("view after the old engine's next list = %+v, want it refused", view)
	}

	h.runs.disarmDeadline(t.Context(), "wf_1")
	assertOneRestart(t, h, src)
	h.engineFrame(src.current(), kiroNoticesFrame(kasNoticesJSON(kasNoticeJSON("n3", "INFO", "new engine", ""))))
	if view, _ := kiroNoticesView(t, h); len(view.Notices) != 1 || view.Notices[0].ID != "n3" {
		t.Errorf("view after the restarted engine's list = %+v, want n3", view)
	}
}

func TestKiroNotices_ReadAnswersAnEmptyListBeforeAnyPush(t *testing.T) {
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	view, body := kiroNoticesView(t, h)
	if !strings.Contains(body, `"notices":[]`) {
		t.Errorf("GET /api/kiro-notices = %s, want an empty notices array, never null", body)
	}
	if view.Version.BootMS != h.engine.boot || view.Version.Seq != 0 {
		t.Errorf("version = %+v, want boot %d seq 0", view.Version, h.engine.boot)
	}
}
