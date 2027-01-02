package signin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// clock is a settable time source shared by a vault and its fakes.
type clock struct {
	t  time.Time
	mu sync.Mutex
}

func newClock() *clock { return &clock{t: time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeCred is a fake backend's record. Bad makes Validate refuse it.
type fakeCred struct {
	Expiry  time.Time `json:"expiry"`
	Account string    `json:"account"`
	Token   string    `json:"token"`
	Arn     string    `json:"arn,omitempty"`
	Class   string    `json:"class"`
	Bad     bool      `json:"bad,omitempty"`
}

func credOf(t *testing.T, c fakeCred) Credential {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return Credential{Data: data}
}

func readCred(c Credential) (fakeCred, error) {
	var f fakeCred
	err := json.Unmarshal(c.Data, &f)
	return f, err
}

// fakeAnswer is what a fake backend's Result encodes.
type fakeAnswer struct {
	Backend string `json:"backend"`
	Account string `json:"account"`
	Token   string `json:"token"`
	Arn     string `json:"arn"`
	Class   string `json:"class"`
}

type approval struct {
	err  error
	cred Credential
}

// fakeBackend is a callback (or self-auth) backend whose policy is its fields: renewWithin and
// staleFloor are its thresholds, code and prefix its refusal payload.
type fakeBackend struct {
	clk       *clock
	refresh   func(ctx context.Context, c fakeCred) (fakeCred, error)
	beginHook func()
	// resultHook runs inside Result, before the answer is built.
	resultHook  func()
	live        func(from, to fakeCred) bool
	approvals   chan approval
	pollEnded   chan error
	picked      chan string
	options     []Option
	beginErr    error
	prefix      string
	decl        Declaration
	refreshes   int
	renewWithin time.Duration
	staleFloor  time.Duration
	expiresIn   time.Duration
	askAfter    time.Duration
	code        int
	mu          sync.Mutex
	// staleBandOnly makes Servable false for a Fresh record, as Backend.Servable's contract allows.
	staleBandOnly bool
}

var _ Backend = (*fakeBackend)(nil)

func newFake(clk *clock, id BackendID, callback string) *fakeBackend {
	return &fakeBackend{
		clk:         clk,
		decl:        Declaration{Backend: id, HostCallback: callback, SpawnArgs: []string{"--" + string(id)}, Flows: []FlowKind{FlowDevice}},
		approvals:   make(chan approval, 4),
		pollEnded:   make(chan error, 4),
		picked:      make(chan string, 4),
		expiresIn:   10 * time.Minute,
		renewWithin: 5 * time.Minute,
		staleFloor:  210 * time.Second,
		code:        -32000,
		prefix:      string(id) + ": ",
	}
}

func (f *fakeBackend) Declaration() Declaration { return f.decl }

func (f *fakeBackend) Begin(context.Context, FlowParams) (DeviceStart, error) {
	if f.beginHook != nil {
		f.beginHook()
	}
	if f.beginErr != nil {
		return DeviceStart{}, f.beginErr
	}
	return DeviceStart{VerificationURL: "https://device.example/" + string(f.decl.Backend), UserCode: "CODE-1", ExpiresIn: f.expiresIn}, nil
}

// Poll, when options is set, waits askAfter as a profile listing does, asks them and sends the pick on picked; then
// it waits for an approval.
func (f *fakeBackend) Poll(ctx context.Context, _ DeviceStart, choose Choose) (Credential, error) {
	if f.options != nil {
		time.Sleep(f.askAfter)
		id, err := choose(ctx, f.options)
		if err != nil {
			f.pollEnded <- err
			return Credential{}, err
		}
		f.picked <- id
	}
	select {
	case <-ctx.Done():
		f.pollEnded <- ctx.Err()
		return Credential{}, ctx.Err()
	case a := <-f.approvals:
		f.pollEnded <- a.err
		return a.cred, a.err
	}
}

func (f *fakeBackend) Refresh(ctx context.Context, c Credential) (Credential, error) {
	f.mu.Lock()
	f.refreshes++
	hook := f.refresh
	f.mu.Unlock()
	fc, err := readCred(c)
	if err != nil {
		return Credential{}, err
	}
	if hook != nil {
		fc, err = hook(ctx, fc)
		if err != nil {
			return Credential{}, err
		}
	} else {
		fc.Token += "+r"
		fc.Expiry = f.clk.now().Add(time.Hour)
	}
	data, err := json.Marshal(fc)
	return Credential{Data: data}, err
}

func (f *fakeBackend) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

func (f *fakeBackend) setRefresh(hook func(ctx context.Context, c fakeCred) (fakeCred, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh = hook
}

func (*fakeBackend) Validate(c Credential) error {
	fc, err := readCred(c)
	if err != nil {
		return err
	}
	if fc.Bad || fc.Account == "" {
		return errors.New("fake: unusable record")
	}
	return nil
}

func (*fakeBackend) Label(c Credential) Identity {
	fc, _ := readCred(c)
	return Identity{Method: "fake", AccountType: fc.Class, Email: fc.Account + "@example.com"}
}

func (f *fakeBackend) LiveSwitchable(from, to Credential) bool {
	if f.live == nil {
		return true
	}
	a, _ := readCred(from)
	b, _ := readCred(to)
	return f.live(a, b)
}

func (f *fakeBackend) Fresh(c Credential, now time.Time) bool {
	fc, err := readCred(c)
	return err == nil && fc.Expiry.After(now.Add(f.renewWithin))
}

func (f *fakeBackend) Servable(c Credential, now time.Time) bool {
	if f.staleBandOnly && f.Fresh(c, now) {
		return false
	}
	fc, err := readCred(c)
	return err == nil && fc.Expiry.After(now.Add(f.staleFloor))
}

func (f *fakeBackend) Result(c Credential, _ time.Time) (json.RawMessage, error) {
	f.mu.Lock()
	hook := f.resultHook
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	fc, err := readCred(c)
	if err != nil {
		return nil, err
	}
	return json.Marshal(fakeAnswer{Backend: string(f.decl.Backend), Account: fc.Account, Token: fc.Token, Arn: fc.Arn, Class: fc.Class})
}

func (f *fakeBackend) Refusal(r Refusal) *marotte.RPCError {
	return &marotte.RPCError{Code: f.code, Message: f.prefix + r.String()}
}

// faultFile is a real marotte.db with faults: while shut nothing is read or saved, the next failSaves saves fail, and
// the next save with a gate set reports on entered and waits for the gate to close. saves counts them all, failed ones
// too, and overlap is the most at once.
type faultFile struct {
	file
	shut      error
	gate      chan struct{}
	entered   chan struct{}
	failSaves int
	saves     int
	inFlight  int
	overlap   int
	mu        sync.Mutex
}

var errFault = errors.New("fault: refused")

func (f *faultFile) set(fn func(f *faultFile)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *faultFile) get(field func(f *faultFile) int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return field(f)
}

func (f *faultFile) saveCount() int { return f.get(func(f *faultFile) int { return f.saves }) }

func (f *faultFile) maxOverlap() int { return f.get(func(f *faultFile) int { return f.overlap }) }

// hold makes the next save report on entered and wait until release is called.
func (f *faultFile) hold(t *testing.T) (entered <-chan struct{}, release func()) {
	t.Helper()
	gate, in := make(chan struct{}), make(chan struct{}, 1)
	f.set(func(f *faultFile) { f.gate, f.entered = gate, in })
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return in, release
}

func (f *faultFile) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	f.mu.Lock()
	shut := f.shut
	f.mu.Unlock()
	if shut != nil {
		return shut
	}
	return f.file.Read(ctx, fn)
}

func (f *faultFile) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	f.mu.Lock()
	gate, entered, err := f.gate, f.entered, f.shut
	f.gate = nil
	f.saves++
	if f.failSaves > 0 {
		f.failSaves--
		err = errFault
	}
	f.inFlight++
	f.overlap = max(f.overlap, f.inFlight)
	f.mu.Unlock()
	defer f.set(func(f *faultFile) { f.inFlight-- })
	if gate != nil {
		entered <- struct{}{}
		<-gate
	}
	if err != nil {
		return err
	}
	return f.file.Save(ctx, fn)
}

// brokenKeys is a key file that cannot be used.
type brokenKeys struct{}

func (brokenKeys) Sealer(context.Context) (*sealed.Sealer, error) { return nil, errFault }

// harness is one vault over a marotte.db of its own, reopenable on the same one.
type harness struct {
	t           *testing.T
	clk         *clock
	file        *faultFile
	keys        keys
	v           *Vault
	cancel      context.CancelFunc
	backends    []Backend
	retryBase   time.Duration
	verdictWait time.Duration
	// answerWindow, renewGap and probeEvery are the vault's; newTimedHarness shortens the first two and parks
	// the reprobe, which a test opts into.
	answerWindow time.Duration
	renewGap     time.Duration
	probeEvery   time.Duration
	// choiceWait is the vault's; newChoosingHarness sets it, every other harness keeps it at 1 ms.
	choiceWait time.Duration
}

func newHarness(t *testing.T, backends ...Backend) *harness {
	t.Helper()
	return newTimedHarness(t, time.Millisecond, 5*time.Second, backends...)
}

// newRetryingHarness is newHarness on the shipped retry cadence and sign-out wait.
func newRetryingHarness(t *testing.T, backends ...Backend) *harness {
	t.Helper()
	return newTimedHarness(t, time.Second, verdictWait, backends...)
}

func newTimedHarness(t *testing.T, retryBase, wait time.Duration, backends ...Backend) *harness {
	t.Helper()
	db := testsupport.SetupDB(t, Part)
	h := &harness{
		t: t, clk: newClock(), file: &faultFile{file: db.Setup()}, keys: db.Keys(), backends: backends, retryBase: retryBase, verdictWait: wait,
		answerWindow: 200 * time.Millisecond, renewGap: 10 * time.Millisecond, probeEvery: time.Hour,
		choiceWait: time.Millisecond,
	}
	for _, b := range backends {
		if fb, ok := b.(*fakeBackend); ok {
			fb.clk = h.clk
		}
	}
	h.open()
	t.Cleanup(h.close)
	return h
}

func (h *harness) open() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.v = open(ctx, h.file, h.keys, h.config(), h.backends...)
}

func (h *harness) config() *config {
	return &config{
		now: h.clk.now, retryBase: h.retryBase, renewBudget: 5 * time.Second, verdictWait: h.verdictWait,
		answerWindow: h.answerWindow, renewGap: h.renewGap, probeEvery: h.probeEvery, choiceWait: h.choiceWait,
	}
}

// newChoosingHarness is newHarness whose vault waits choiceWait for a pick.
func newChoosingHarness(t *testing.T, choiceWait time.Duration, backends ...Backend) *harness {
	t.Helper()
	h := newHarness(t, backends...)
	h.choiceWait = choiceWait
	h.reopen()
	return h
}

// sameAttempt compares two attempts field by field, Choices included.
func sameAttempt(a, b Attempt) bool {
	return a.ID == b.ID && a.State == b.State && a.Error == b.Error && slices.Equal(a.Choices, b.Choices)
}

func (h *harness) close() {
	h.cancel()
	h.v.Wait()
}

// reopen closes the vault and opens a fresh one on the same file, as a marotte restart does.
func (h *harness) reopen() {
	h.close()
	h.open()
}

// crashed opens a second vault on what is saved now, with no shutdown save by the first, as a restart after a power
// loss does.
func (h *harness) crashed() *Vault {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	v := open(ctx, h.file.file, h.keys, h.config(), h.backends...)
	h.t.Cleanup(func() {
		cancel()
		v.Wait()
	})
	return v
}

// anyDirty reports whether a record is not saved yet.
func (h *harness) anyDirty() bool {
	for _, s := range h.v.slots {
		s.mu.Lock()
		dirty := s.dirty
		s.mu.Unlock()
		if dirty {
			return true
		}
	}
	return false
}

// savedToken is the token of the record saved for id, "" for none.
func (h *harness) savedToken(id BackendID) string {
	h.t.Helper()
	r := h.crashed().slots[id].desired
	if r == nil {
		return ""
	}
	c, err := readCred(r.cred)
	if err != nil {
		h.t.Fatal(err)
	}
	return c.Token
}

// sql runs a statement on the saved sign-ins past the vault.
func (h *harness) sql(statement string, args ...any) {
	h.t.Helper()
	if err := h.file.file.Save(h.t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, statement, args...)
		return err
	}); err != nil {
		h.t.Fatalf("%s: %v", statement, err)
	}
}

// makeKey makes the key file, as the first save does: a sealed row without one is a lost key.
func (h *harness) makeKey() {
	h.t.Helper()
	if _, err := h.keys.Sealer(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
}

// sealedFor is the credential saved for id as it is sealed, "" for none.
func (h *harness) sealedFor(id BackendID) (out string) {
	h.t.Helper()
	if err := h.file.file.Read(h.t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		out, _, err = sqlitestore.One(ctx, tx, func(r *sql.Rows) (s string, err error) {
			err = r.Scan(&s)
			return s, err
		}, `select credential from kiro_sign_ins where backend = ?`, id)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// signIn runs one sign-in to approval (or failure) and waits for the attempt to finish.
func (h *harness) signIn(fb *fakeBackend, a approval) Status {
	h.t.Helper()
	if _, err := h.v.StartSignIn(h.t.Context(), fb.decl.Backend, FlowParams{Flow: FlowDevice}); err != nil {
		h.t.Fatalf("StartSignIn: %v", err)
	}
	fb.approvals <- a
	return h.settled(fb.decl.Backend)
}

// settled waits until the backend's attempt is no longer pending.
func (h *harness) settled(id BackendID) Status {
	h.t.Helper()
	var st Status
	if !testsupport.Await(func() bool {
		st = h.v.Status(id)
		return st.SignIn.State != AttemptPending
	}) {
		h.t.Fatalf("the sign-in of %s never settled", id)
	}
	h.delivered()
	return st
}

// delivered waits until every edge committed so far reached its listeners. A settle's OnChange and
// OnAnswerability calls run on the persistence worker after Status shows it, so a watcher registered
// next would otherwise receive them as if they were its own test's edges.
func (h *harness) delivered() {
	h.t.Helper()
	want := h.v.tickets.Load()
	if !testsupport.Await(func() bool {
		h.v.notifyMu.Lock()
		defer h.v.notifyMu.Unlock()
		return h.v.delivered >= want
	}) {
		h.t.Fatalf("the vault's edges up to ticket %d were never delivered", want)
	}
}

func (h *harness) account(name string) fakeCred {
	return fakeCred{Account: name, Token: name + "-token", Arn: "arn:" + name, Class: "personal", Expiry: h.clk.now().Add(time.Hour)}
}

// answer decodes one Answer; it fails the test on a refusal unless the caller asks for refusals.
func (h *harness) answer(id BackendID) (fakeAnswer, *marotte.RPCError) {
	h.t.Helper()
	rep := h.v.Answer(h.t.Context(), h.v.Admit(id))
	if rep.Err != nil {
		return fakeAnswer{}, rep.Err
	}
	var a fakeAnswer
	if err := json.Unmarshal(rep.Result, &a); err != nil {
		h.t.Fatalf("answer is not the fake's shape: %v", err)
	}
	return a, nil
}

func (h *harness) mustAnswer(id BackendID) fakeAnswer {
	h.t.Helper()
	a, rerr := h.answer(id)
	if rerr != nil {
		h.t.Fatalf("Answer(%s) refused: %v", id, rerr.Message)
	}
	return a
}

// changes records every OnChange in order.
type changes struct {
	got []Change
	mu  sync.Mutex
}

func (c *changes) record(ch Change) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, ch)
}

func (c *changes) list() []Change {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.got)
}

// wait returns the changes once n have been delivered; delivery follows the commit Status shows.
func (c *changes) wait(t *testing.T, n int) []Change {
	t.Helper()
	testsupport.Eventually(t, "the change deliveries", func() bool { return len(c.list()) >= n })
	return c.list()
}

func (h *harness) watch() *changes {
	c := &changes{}
	h.v.OnChange(c.record)
	return c
}
