package signin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/watched"
)

const (
	retryMax = 60 * time.Second
	// stopFlushBudget bounds the last save at shutdown.
	stopFlushBudget = 5 * time.Second
)

// Part is the table of the sign-ins in marotte.db. A step a released version has gone through is never edited.
//
// credential and api_key are sealed for their backend. They are null after a restore, which is signed out. lapsed is the vault's own mark:
// the backend's grant was rejected.
var Part = sqlitestore.Part{
	Name: "kiro_sign_ins",
	Steps: []sqlitestore.Step{{SQL: `
create table kiro_sign_ins (
  backend    text primary key,
  lapsed     integer not null check (lapsed in (0, 1)),
  credential text
) strict;
create table kiro_api_keys (
  backend text primary key,
  api_key text
) strict;
`}},
	Secret: []string{"kiro_sign_ins.credential", "kiro_api_keys.api_key"},
	Sealed: []string{"kiro_sign_ins.credential", "kiro_api_keys.api_key"},
}

// file is marotte.db as the store has it.
type file interface {
	Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
}

// keys has the key the credentials are sealed with.
type keys interface {
	Sealer(ctx context.Context) (*sealed.Sealer, error)
}

// User text for a sign-in Open could not use. What is saved is kept either way.
const (
	textNoKey      = "The saved sign-in does not open: "
	textNoKeySave  = "marotte could not save the sign-in: "
	textShut       = "The saved sign-in cannot be read now; the server log has the details."
	textUnreadable = "The saved sign-in could not be read. Sign in again to replace it."
)

func purpose(id BackendID) sealed.Purpose {
	return sealed.Purpose(keyenc.Join("kiro_sign_ins", "credential", string(id)))
}

// saved is one row, its credential as it is sealed.
type saved struct {
	backend    BackendID
	credential string
	lapsed     bool
}

// errKey is a key file that cannot be used. Its text is a sentence for the page.
var errKey = errors.New("no key")

func (v *Vault) sealer(ctx context.Context) (*sealed.Sealer, error) {
	seal, err := v.keys.Sealer(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errKey, err)
	}
	return seal, nil
}

// keyText is lead with why the key file cannot be used, or else when err is another fault.
func keyText(err error, lead, other string) string {
	if !errors.Is(err, errKey) {
		return other
	}
	return lead + strings.TrimPrefix(err.Error(), errKey.Error()+": ")
}

// load reads what is saved into each slot that has no sign-in yet.
func (v *Vault) load(ctx context.Context) error {
	var rows []saved
	err := v.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		rows, err = sqlitestore.All(ctx, tx, func(rs *sql.Rows) (r saved, err error) {
			err = rs.Scan(&r.backend, &r.lapsed, &r.credential)
			return r, err
		}, `select backend, lapsed, credential from kiro_sign_ins where credential is not null`)
		return err
	})
	var seal *sealed.Sealer
	if err == nil && len(rows) > 0 {
		seal, err = v.sealer(ctx)
	}
	if err != nil {
		for _, s := range v.slots {
			v.takeSaved(s, nil, keyText(err, textNoKey, textShut))
		}
		return err
	}
	for id, s := range v.slots {
		if !slices.ContainsFunc(rows, func(r saved) bool { return r.backend == id }) {
			v.takeSaved(s, nil, "")
		}
	}
	for _, r := range rows {
		s := v.slots[r.backend]
		if s == nil {
			slog.Warn("sign-in: a saved sign-in is for a backend marotte does not have; it is left alone")
			continue
		}
		data, _, err := seal.OpenAtRest(purpose(r.backend), r.credential)
		c := Credential{Data: data}
		if err == nil {
			err = s.b.Validate(c)
		}
		if err != nil {
			slog.Error("sign-in: a saved sign-in is not usable", "backend", r.backend, "error", err)
			v.takeSaved(s, nil, textUnreadable)
			continue
		}
		v.takeSaved(s, &record{cred: c, gen: v.gens.Add(1), lapsed: r.lapsed}, "")
	}
	return nil
}

// takeSaved gives s the saved record, or the reason why it has none, unless somebody has signed in meanwhile.
func (v *Vault) takeSaved(s *slot, r *record, unavailable string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.desired == nil {
		s.desired, s.effective, s.unavailable = r, r, unavailable
	}
}

// Reload reads the saved sign-ins and API keys again that could not be used, once the key file is another one, and tells who listens.
// The error is why they cannot be read now either.
func (v *Vault) Reload(ctx context.Context) error {
	if err := v.reloadKeys(ctx); err != nil {
		return err
	}
	from := map[BackendID]StatusKind{}
	for id, s := range v.slots {
		s.mu.Lock()
		if kind := s.kindLocked(); kind == statusUnavailable {
			from[id] = kind
		}
		s.mu.Unlock()
	}
	if len(from) == 0 {
		return nil
	}
	if err := v.load(ctx); err != nil {
		return err
	}
	for id := range from {
		s := v.slots[id]
		s.mu.Lock()
		c := Change{Backend: id, From: from[id], To: s.kindLocked(), AccountPending: s.accountPendingLocked()}
		t := v.ticket()
		at, a := v.noteAnswerLocked(s)
		s.mu.Unlock()
		v.deliver(t, c)
		v.deliverAnswer(at, id, a)
	}
	return nil
}

// save makes the file hold r for backend id, nothing for a nil r. An error means it holds what it held.
func (v *Vault) save(ctx context.Context, id BackendID, r *record) error {
	if r == nil {
		return v.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
			_, err := tx.ExecContext(ctx, `delete from kiro_sign_ins where backend = ?`, id)
			return err
		})
	}
	seal, err := v.sealer(ctx)
	if err != nil {
		return err
	}
	text, err := seal.SealAtRest(purpose(id), r.cred.Data)
	if err != nil {
		return err
	}
	return v.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into kiro_sign_ins(backend, lapsed, credential) values(?, ?, ?)
on conflict(backend) do update set lapsed = excluded.lapsed, credential = excluded.credential`, id, r.lapsed, text)
		return err
	})
}

// job is a sign-in or sign-out handed to the persistence worker, which alone saves it and
// publishes its outcome.
type job struct {
	s *slot
	// rec is the sign-in's record, nil for a sign-out.
	rec *record
	// verdict receives a sign-out's outcome. It is buffered, so the worker never waits on a caller
	// that stopped waiting.
	verdict chan error
	attempt uint64
}

func (j *job) answer(err error) {
	if j.verdict != nil {
		j.verdict <- err
	}
}

// submit queues j for the worker; it never waits for the worker or the disk.
func (v *Vault) submit(j *job) {
	v.queueMu.Lock()
	v.queue = append(v.queue, j)
	v.queueMu.Unlock()
	v.nudge()
}

func (v *Vault) take() *job {
	v.queueMu.Lock()
	defer v.queueMu.Unlock()
	if len(v.queue) == 0 {
		return nil
	}
	j := v.queue[0]
	v.queue[0] = nil
	v.queue = v.queue[1:]
	return j
}

func (v *Vault) nudge() {
	select {
	case v.wake <- struct{}{}:
	default:
	}
}

// persist is the vault's only writer of the file, so no two saves overlap. It saves each submitted sign-in and sign-out in
// order and publishes the outcome the file then holds, and saves what each dirty backend desires, retrying from retryBase,
// doubling to retryMax. Each save takes the record as it is then, so an older retry can never overwrite a newer sign-in.
func (v *Vault) persist() {
	defer close(v.stopped)
	retry := time.NewTimer(0)
	retry.Stop()
	defer retry.Stop()
	var delay time.Duration
	failing := false
	for {
		select {
		case <-v.lifetime.Done():
			v.flushOnStop()
			return
		case <-watched.Tick(v.lifetime):
			watched.Turned(v.lifetime)
			continue
		case <-v.wake:
		case <-retry.C:
		}
		// The wake coalesces, so whatever woke the worker, the state decides: clean, or a retry armed.
		v.applyAll()
		err := v.saveDirty(v.lifetime)
		watched.Turned(v.lifetime)
		if err == nil {
			if failing {
				slog.Info("sign-in: the saved sign-in is current again")
			}
			failing, delay = false, 0
			continue
		}
		if !failing && v.lifetime.Err() == nil {
			slog.Error("sign-in: the updated sign-in could not be saved; retrying", "error", err)
			failing = true
		}
		delay = min(max(2*delay, v.retryBase), retryMax)
		retry.Reset(delay)
	}
}

func (v *Vault) applyAll() {
	for v.lifetime.Err() == nil {
		j := v.take()
		if j == nil {
			return
		}
		v.apply(j)
	}
}

// apply saves j and publishes the outcome: the change when the file holds it, the last published state when it does not. A
// sign-in cancelled before its turn and a sign-out with no record save nothing.
func (v *Vault) apply(j *job) {
	s := j.s
	s.mu.Lock()
	idle := s.desired == nil
	if j.rec != nil {
		idle = !s.currentLocked(j.attempt)
	}
	s.mu.Unlock()
	if idle {
		j.answer(nil)
		return
	}
	if err := v.save(v.lifetime, s.decl.Backend, j.rec); err != nil {
		publishFailure(j, err)
		return
	}
	v.publishChange(j)
}

// publishChange makes j visible once the file holds it.
func (v *Vault) publishChange(j *job) {
	s, id := j.s, j.s.decl.Backend
	s.mu.Lock()
	from := s.kindLocked()
	if j.rec == nil {
		s.desired, s.effective, s.unreachable, s.failingSince = nil, nil, false, time.Time{}
	} else {
		s.endAttemptLocked(j.attempt, AttemptSignedIn, "")
		if s.basis == nil || s.b.LiveSwitchable(s.basis.cred, j.rec.cred) {
			s.desired, s.effective, s.unreachable, s.failingSince = j.rec, j.rec, false, time.Time{}
		} else {
			s.desired = j.rec
		}
	}
	s.settleLocked(j.rec)
	c := Change{Backend: id, From: from, To: s.kindLocked(), AccountPending: s.accountPendingLocked()}
	t := v.ticket()
	at, a := v.noteAnswerLocked(s)
	s.mu.Unlock()
	if j.rec == nil {
		slog.Info("sign-in: signed out", "backend", id)
	} else {
		slog.Info("sign-in: signed in", "backend", id, "account_pending", c.AccountPending)
	}
	v.deliver(t, c)
	v.deliverAnswer(at, id, a)
	j.answer(nil)
}

// publishFailure logs, counts and answers j's failed save: a sign-out's caller gets the error, a sign-in's attempt fails.
func publishFailure(j *job, err error) {
	s, id := j.s, j.s.decl.Backend
	obs.SignInSaveFailed(string(id))
	if j.rec == nil {
		slog.Error("sign-in: the saved sign-in could not be removed", "backend", id, "error", err)
		j.answer(fmt.Errorf("%w: %w", errNotSaved, err))
		return
	}
	slog.Error("sign-in: the sign-in could not be saved", "backend", id, "error", err)
	s.mu.Lock()
	s.endAttemptLocked(j.attempt, AttemptFailed, keyText(err, textNoKeySave, textSaveFailed))
	s.mu.Unlock()
}

// settleLocked clears dirty when desired is still r, the record the file now holds, so a newer one installed meanwhile is
// saved again. It clears the load failure, whose row is replaced. The caller holds s.mu.
func (s *slot) settleLocked(r *record) {
	if s.desired == r {
		s.dirty = false
	}
	s.unavailable = ""
}

// saveDirty saves what each dirty backend desires.
func (v *Vault) saveDirty(ctx context.Context) error {
	var errs []error
	for id, s := range v.slots {
		s.mu.Lock()
		dirty, r := s.dirty, s.desired
		s.mu.Unlock()
		if !dirty {
			continue
		}
		if err := v.save(ctx, id, r); err != nil {
			obs.SignInSaveFailed(string(id))
			errs = append(errs, err)
			continue
		}
		s.mu.Lock()
		s.settleLocked(r)
		s.mu.Unlock()
	}
	return errors.Join(errs...)
}

// flushOnStop makes one last attempt at what is dirty when the lifetime ends, so a renewal that rotated the refresh token
// just before shutdown is not lost to the next start.
func (v *Vault) flushOnStop() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(v.lifetime), stopFlushBudget)
	defer cancel()
	if err := v.saveDirty(ctx); err != nil {
		slog.Error("sign-in: the updated sign-in could not be saved before shutdown", "error", err)
	}
}
