package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
)

// signinLink is the engine's view of the sign-in vault: the backend the engine runs, its declared spawn arguments and
// host callback, and the account the running engine answers from. A zero link (no vault) declares nothing.
type signinLink struct {
	vault *signin.Vault
	// asks books every answer the vault gave the engine; nil with no vault.
	asks *signInAsks
	// claim is the newest engine generation's claim on the vault; nil with no vault.
	claim   *laneClaim
	backend signin.BackendID
}

// WithSignIn wires the sign-in vault and the backend the agent engine runs.
func WithSignIn(v *signin.Vault, backend signin.BackendID) Option {
	return func(h *Runtime) {
		h.signin.vault, h.signin.backend, h.signin.asks, h.signin.claim = v, backend, &signInAsks{}, &laneClaim{}
	}
}

// keyed reports that the running engine authenticates with the saved API key, which KAS prefers over the host callback,
// so a change of the account is never pending against it.
func (l signinLink) keyed() bool { key, _ := l.key(); return key != "" }

func (l signinLink) key() (key string, number uint64) {
	if l.vault == nil {
		return "", 0
	}
	return l.vault.EngineKey(l.backend)
}

// env is what signs the next engine in beside its arguments. The vault has promoted the key by then (engineSpawned).
func (l signinLink) env() []string {
	key, _ := l.key()
	if key == "" {
		return nil
	}
	return []string{kirorelease.KiroAPIKeyVar + "=" + key}
}

func (l signinLink) apiKeyPending() bool { return l.vault != nil && l.vault.APIKeyPending(l.backend) }

// spawnArgs are the backend declaration's SpawnArgs, the only source of the engine's authentication argv.
func (l signinLink) spawnArgs() []string {
	if l.vault == nil {
		return nil
	}
	d, ok := l.vault.Declaration(l.backend)
	if !ok {
		return nil
	}
	return slices.Clone(d.SpawnArgs)
}

func (l signinLink) accountPending() bool {
	return l.vault != nil && !l.keyed() && l.vault.AccountPending(l.backend)
}

func (l signinLink) signOutPending() bool {
	return l.vault != nil && !l.keyed() && l.vault.SignOutPending(l.backend)
}

// readingAccount names the account an engine reading taken now describes, ok only when it is the signed-in one. With no
// vault or with the API key the engine's account changes only with a restart, so every reading is the current one.
func (l signinLink) readingAccount() (uint64, bool) {
	if l.vault == nil || l.keyed() {
		return 0, true
	}
	return l.vault.ReadingAccount(l.backend)
}

// resendAccount names the Kiro account an owed resend was owed under; "" is no account.
type resendAccount string

// foreign reports a resend owed under a that may not go under now: a prompt that failed with no account signed in
// binds to none, so it goes under the account the sign-in brings.
func (a resendAccount) foreign(now resendAccount) bool { return a != "" && a != now }

// account is the account a prompt fails under now: each API key is one of its own.
func (l signinLink) account() resendAccount {
	if l.vault == nil {
		return "engine"
	}
	if key, number := l.key(); key != "" {
		return resendAccount(fmt.Sprintf("API key %d", number))
	}
	id, ok := l.vault.Account(l.backend)
	if !ok {
		return ""
	}
	return resendAccount(strings.Join([]string{id.AccountType, id.StartURL, id.Region, id.Email}, "\x00"))
}

// engineSpawned promotes the desired account before a spawn records its fingerprint.
func (l signinLink) engineSpawned() {
	if l.vault != nil {
		l.vault.EngineSpawned(l.backend)
	}
}

// hostAnswer answers one admitted host callback; every call answers the engine that sent it or none.
type hostAnswer func(context.Context) signin.Reply

// laneClaim is the vault claim of the newest engine generation, taken when its lane attaches, after the spawn hook
// counted it: a frame the previous engine queued before it exited, and read after that spawn, is never admitted as the
// successor's.
type laneClaim struct {
	ask   signin.Ask
	gen   uint64
	mu    sync.Mutex
	taken bool
}

// engineAttached takes generation gen's claim; the engine owner runs it after engineSpawned and before gen can ask.
func (l signinLink) engineAttached(gen uint64) {
	if l.vault == nil {
		return
	}
	ask := l.vault.Admit(l.backend)
	l.claim.mu.Lock()
	defer l.claim.mu.Unlock()
	l.claim.gen, l.claim.ask, l.claim.taken = gen, ask, true
}

// askOf is generation gen's claim, or ok false for any other generation.
func (l signinLink) askOf(gen uint64) (signin.Ask, bool) {
	l.claim.mu.Lock()
	defer l.claim.mu.Unlock()
	if l.claim.taken && gen == l.claim.gen {
		return l.claim.ask, true
	}
	return signin.Ask{}, false
}

// hostCallback reports whether method is the engine backend's declared host callback, the only one spawnArgs
// declares, and admits it under the claim of gen, the generation whose lane carried the frame. Each answer is booked
// before it is returned, so the turn KAS fails on a refusal is closed after the refusal is booked.
func (l signinLink) hostCallback(gen uint64, method string) (answer hostAnswer, ok bool) {
	if l.vault == nil || method == "" {
		return nil, false
	}
	if id, ok := l.vault.ForHostCallback(method); !ok || id != l.backend {
		return nil, false
	}
	ask, current := l.askOf(gen)
	if !current {
		return func(context.Context) signin.Reply { return signin.ReplacedReply() }, true
	}
	return func(ctx context.Context) signin.Reply {
		rep := l.vault.Answer(ctx, ask)
		if !rep.Replaced {
			l.asks.answered(rep.Refusal)
		}
		return rep
	}, true
}

// answerability reads whether the engine's credential ask can be answered, nil with no vault.
func (l signinLink) answerability() func() signin.Answerability {
	if l.vault == nil {
		return nil
	}
	return func() signin.Answerability { return l.vault.Answerability(l.backend) }
}

// signedOut reports that only a sign-in lets the vault answer the engine's credential ask again.
func (l signinLink) signedOut() bool {
	read := l.answerability()
	return read != nil && read() == signin.NeedsSignIn
}

// turnFailure is the failure row and kind of a turn opened at mark that the engine failed on its credential.
func (l signinLink) turnFailure(mark uint64) (reason string, kind marotte.FailureKind) {
	switch {
	case l.keyed():
		return marotte.SignInFailedAPIKeyReason, marotte.FailureKindAPIKeyRefused
	case l.asks.refusalFor(mark) == signin.RefusedUnreachable:
		return marotte.SignInFailedUnreachableReason, marotte.FailureKindSignInUnreachable
	default:
		return marotte.SignInFailedRefusedReason, marotte.FailureKindSignIn
	}
}

// turnReprobeWait bounds the reprobe a prompt that meets a known outage waits for.
const turnReprobeWait = 3 * time.Second

// turnBlocked reports whether the vault holds the identity provider unreachable and one reprobe, bounded by
// turnReprobeWait, found it still down; false when the vault answers no ask.
func (l signinLink) turnBlocked(ctx context.Context) bool {
	if l.vault == nil || l.keyed() || l.vault.Answerability(l.backend) != signin.ProviderUnreachable {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, turnReprobeWait)
	defer cancel()
	return l.vault.Reprobe(ctx, l.backend) == signin.ProviderUnreachable
}

// onAnswerability registers fn for every move of the engine backend's Answerability; none when answerability is nil.
func (l signinLink) onAnswerability(fn func()) {
	if l.vault == nil {
		return
	}
	l.vault.OnAnswerability(func(id signin.BackendID, _ signin.Answerability) {
		if id == l.backend {
			fn()
		}
	})
}

// onChange registers fn for every committed sign-in edge of the engine's backend that reaches the running engine: with
// an API key only a change of that.
func (l signinLink) onChange(fn func(signin.Change)) {
	if l.vault == nil {
		return
	}
	l.vault.OnChange(func(c signin.Change) {
		if c.Backend == l.backend && (c.APIKey || !l.keyed()) {
			fn(c)
		}
	})
}
