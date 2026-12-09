package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
)

// signinLink is the engine's view of the sign-in vault: the backend the engine runs, its declared spawn arguments and
// host callback, and the account the running engine answers from. A zero link (no vault) declares nothing.
type signinLink struct {
	vault *signin.Vault
	// asks books every answer the vault gave the engine; nil with no vault.
	asks    *signInAsks
	backend signin.BackendID
	// apiKey: the engine authenticates with an allowlisted API key, which KAS prefers over the host callback, so a
	// vault change is never pending against the engine.
	apiKey bool
}

// WithSignIn wires the sign-in vault and the backend the agent engine runs.
func WithSignIn(v *signin.Vault, backend signin.BackendID) Option {
	return func(h *Runtime) { h.signin.vault, h.signin.backend, h.signin.asks = v, backend, &signInAsks{} }
}

// WithAPIKey records that an API key reaches the agent engine: a sign-in or a switch then marks no restart pending
// and reloads no session, and the stored account applies again on an engine started without the key.
func WithAPIKey(active bool) Option {
	return func(h *Runtime) { h.signin.apiKey = active }
}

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
	return !l.apiKey && l.vault != nil && l.vault.AccountPending(l.backend)
}

func (l signinLink) signOutPending() bool {
	return !l.apiKey && l.vault != nil && l.vault.SignOutPending(l.backend)
}

// readingAccount names the account an engine reading taken now describes, ok only when it is the signed-in one. With no
// vault or with the API key the engine's account changes only with a restart, so every reading is the current one.
func (l signinLink) readingAccount() (uint64, bool) {
	if l.vault == nil || l.apiKey {
		return 0, true
	}
	return l.vault.ReadingAccount(l.backend)
}

// resendAccount names the Kiro account an owed resend was owed under; "" is no account.
type resendAccount string

// foreign reports a resend owed under a that may not go under now: a prompt that failed with no account signed in
// binds to none, so it goes under the account the sign-in brings.
func (a resendAccount) foreign(now resendAccount) bool { return a != "" && a != now }

// account is the account a prompt fails under now. With no vault or with the API key the engine's account changes
// only with a restart, so it is one account.
func (l signinLink) account() resendAccount {
	if l.vault == nil || l.apiKey {
		return "engine"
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

// hostCallback reports whether method is a backend's declared host callback, and answers it. Each answer is booked
// before it is returned, so the turn KAS fails on a refusal is closed after the refusal is booked.
func (l signinLink) hostCallback(method string) (answer func(context.Context) (json.RawMessage, *marotte.RPCError), ok bool) {
	if l.vault == nil || method == "" {
		return nil, false
	}
	id, ok := l.vault.ForHostCallback(method)
	if !ok {
		return nil, false
	}
	return func(ctx context.Context) (json.RawMessage, *marotte.RPCError) {
		rep := l.vault.Answer(ctx, id)
		if !rep.Replaced {
			l.asks.answered(rep.Refusal)
		}
		return rep.Result, rep.Err
	}, true
}

// answerability reads whether the engine's credential ask can be answered, nil when the vault answers no ask: none is
// wired, or the API key authenticates the engine.
func (l signinLink) answerability() func() signin.Answerability {
	if l.vault == nil || l.apiKey {
		return nil
	}
	return func() signin.Answerability { return l.vault.Answerability(l.backend) }
}

// turnFailure is the failure row and kind of a turn opened at mark that the engine failed on its credential.
func (l signinLink) turnFailure(mark uint64) (reason string, kind marotte.FailureKind) {
	switch {
	case l.apiKey:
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
	if l.vault == nil || l.apiKey || l.vault.Answerability(l.backend) != signin.ProviderUnreachable {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, turnReprobeWait)
	defer cancel()
	return l.vault.Reprobe(ctx, l.backend) == signin.ProviderUnreachable
}

// onAnswerability registers fn for every move of the engine backend's Answerability; none when answerability is nil.
func (l signinLink) onAnswerability(fn func()) {
	if l.vault == nil || l.apiKey {
		return
	}
	l.vault.OnAnswerability(func(id signin.BackendID, _ signin.Answerability) {
		if id == l.backend {
			fn()
		}
	})
}

// onChange registers fn for every committed sign-in edge of the engine's backend; none reaches an engine the API key
// authenticates.
func (l signinLink) onChange(fn func(signin.Change)) {
	if l.vault == nil || l.apiKey {
		return
	}
	l.vault.OnChange(func(c signin.Change) {
		if c.Backend == l.backend {
			fn(c)
		}
	})
}
