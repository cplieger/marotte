package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"golang.org/x/sync/errgroup"
)

// pushMeta is what one push's headers are made from besides its body: the kind decides the Urgency, the subject the
// Topic, and each attempt's TTL is what is left until expiresAt.
type pushMeta struct {
	expiresAt time.Time
	kind      marotte.PushKind
	topic     string
}

// metaAt is the headers of a push about n that is worth showing until expiresAt.
func metaAt(n *marotte.NotificationPayload, expiresAt time.Time) pushMeta {
	return pushMeta{kind: n.Kind, topic: topicOf(n.PushSubject), expiresAt: expiresAt}
}

// fanOut sends body to each of subs, stamped as sent when its slot frees, so a send queued behind a slow one is not
// judged late by the stamp of the batch.
func (s *Service) fanOut(
	ctx context.Context, subs []marotte.PushSubscription, body *marotte.NotificationPayload, meta pushMeta,
) {
	var (
		mu      sync.Mutex
		outcome fanOut
	)
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(pushFanOutLimit)
	for _, sub := range subs {
		g.Go(func() error {
			d := s.deliver(ctx, sub, pushPayload(body, s.now().UnixMilli()), meta)
			mu.Lock()
			outcome.record(d, sub.Endpoint)
			mu.Unlock()
			return nil // best-effort: never fail the group
		})
	}
	if err := g.Wait(); err != nil {
		slog.Error("push: fan-out wait", "error", err)
	}
	s.pruneStale(outcome.prunable())
}

// Suppressed reports how many notices of kind a present profile was not pushed at raise since start: offered,
// held, or already read.
func (s *Service) Suppressed(kind marotte.PushKind) uint64 {
	if counter, ok := s.suppressed[kind]; ok {
		return counter.Load()
	}
	return 0
}

// PresenceRows is the presence table as the test-only probe reports it; empty
// when no table is wired.
func (s *Service) PresenceRows() []PresenceRow {
	if s.presence == nil {
		return []PresenceRow{}
	}
	return s.presence.snapshotRows()
}

// PresenceTransitions is the table's alive and expired counts; zero when no
// table is wired.
func (s *Service) PresenceTransitions() (alive, expired uint64) {
	if s.presence == nil {
		return 0, 0
	}
	return s.presence.transitions()
}

// fanOut is what one notification's deliveries came to (see prunable).
// record is called under the fan-out's mutex; prunable only after it joins.
type fanOut struct {
	gone         []string // 404/410: over, whatever this server's keys are
	authRejected []string // 401/403: either their key is stale or ours is wrong
	accepted     int
}

func (f *fanOut) record(d disposition, endpoint string) {
	switch d {
	case dispAccepted:
		f.accepted++
	case dispPrune:
		f.gone = append(f.gone, endpoint)
	case dispAuthReject:
		f.authRejected = append(f.authRejected, endpoint)
	case dispPermanent, dispRetry:
		// Keep. A malformed request, an oversize record and a service outage are
		// all reasons to fix something here, never to forget a subscriber.
	}
}

// It logs the verdict because only a re-subscribe undoes a prune. A 404/410 goes on its own answer.
// A 401/403 goes only when another subscriber accepted this notification: that proves this server's
// credentials work, while a server-side mistake refuses everyone and so deletes nothing.
func (f *fanOut) prunable() []string {
	switch {
	case len(f.authRejected) == 0:
		return f.gone
	case f.accepted == 0:
		slog.Error("push: every subscriber refused the VAPID authorization",
			"refused", len(f.authRejected), "hint", pushResubscribeHint)
		return f.gone
	default:
		slog.Warn("push: pruning subscriptions this server has no key for",
			"pruned", len(f.authRejected), "accepted", f.accepted,
			"hint", pushResubscribeHint)
		return append(f.gone, f.authRejected...)
	}
}

// RFC 8292 section 4.2 requires the USER AGENT to create the replacement, so nothing server-side
// repairs one.
const pushResubscribeHint = "re-subscribe from a browser tab; a subscription bound to a replaced VAPID key cannot be repaired server-side"

type disposition int

const (
	dispAccepted   disposition = iota // 2xx: the service took it, delivered or stored for an offline device
	dispPrune                         // the subscription is gone; forget it
	dispAuthReject                    // VAPID refused; whose key is wrong is not stated
	dispPermanent                     // retrying cannot help; this one is ours to fix
	dispRetry                         // transient; try again
)

// classify maps a push service's HTTP status onto a disposition.
//
//	2xx          accepted
//	400 413      malformed request, or a payload over the vendor's record limit
//	401 403      VAPID authorization refused (RFC 8292 section 4.2)
//	404 410      subscription expired or unsubscribed (RFC 8030 section 7.3)
//	429 5xx      rate limited (honour Retry-After) or a service outage
func classify(code int) disposition {
	switch {
	case code >= 200 && code < 300:
		return dispAccepted
	case code == http.StatusNotFound, code == http.StatusGone:
		return dispPrune
	case code == http.StatusUnauthorized, code == http.StatusForbidden:
		return dispAuthReject
	case code == http.StatusTooManyRequests:
		return dispRetry
	case code >= 500:
		return dispRetry
	default:
		return dispPermanent
	}
}

// deliver sends one payload to one subscriber, retrying the retryable, and reports the
// disposition it ended on (a give-up reports dispRetry: keep). Log lines carry the
// subscription's tag, never its endpoint, which is a capability URL.
func (s *Service) deliver(
	ctx context.Context,
	sub marotte.PushSubscription,
	payload []byte,
	meta pushMeta,
) disposition {
	tag := tagOf(sub.Endpoint)
	deadline := time.Now().Add(pushRetryBudget)
	backoff := pushRetryBase

	for attempt := 1; ; attempt++ {
		left := meta.expiresAt.Sub(s.now())
		if left <= 0 {
			slog.Warn("push: giving up, its TTL ran out", "tag", tag, "attempts", attempt-1)
			return dispRetry
		}
		code, retryAfter, err := s.push(ctx, sub, payload, meta, left)
		if err != nil {
			// A transport failure has no status: treat it as transient and let the budget decide.
			slog.Warn("push: send failed", "tag", tag, "code", code,
				"attempt", attempt, "error", withoutEndpoint(err))
			if !s.waitRetry(ctx, attempt, deadline, 0, &backoff, tag) {
				return dispRetry
			}
			continue
		}

		switch classify(code) {
		case dispAccepted:
			slog.Info("push: accepted", "kind", string(meta.kind), "tag", tag,
				"code", code, "attempts", attempt)
			return dispAccepted
		case dispPrune:
			slog.Info("push: subscription invalidated", "tag", tag, "code", code)
			return dispPrune
		case dispAuthReject:
			slog.Warn("push: subscription refused as unauthorized", "tag", tag,
				"code", code)
			return dispAuthReject
		case dispPermanent:
			slog.Error("push: permanent delivery failure", "tag", tag,
				"code", code, "hint", permanentHint(code))
			return dispPermanent
		case dispRetry:
			slog.Warn("push: retryable status", "tag", tag, "code", code,
				"attempt", attempt, "retry_after", retryAfter)
			if !s.waitRetry(ctx, attempt, deadline, retryAfter, &backoff, tag) {
				return dispRetry
			}
		}
	}
}

// withoutEndpoint strips the request URL a *url.Error carries, so a transport
// failure's log line names the failure and not the capability URL it was
// addressed to. Any other error is returned as is.
func withoutEndpoint(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}

// waitRetry sleeps before the next attempt and reports whether to make one: no once the
// attempt cap or budget is spent, or a Retry-After lands past the notification's usefulness.
// Full jitter keeps a recovering vendor from receiving every subscriber's retry at once.
func (*Service) waitRetry(
	ctx context.Context,
	attempt int,
	deadline time.Time,
	retryAfter time.Duration,
	backoff *time.Duration,
	tag string,
) bool {
	if attempt >= pushMaxAttempts {
		slog.Warn("push: giving up, attempts exhausted",
			"tag", tag, "attempts", attempt)
		return false
	}
	//nolint:gosec // G404: retry jitter, not a secret — an attacker who could
	// predict it would learn when a push retry fires and nothing else.
	wait := time.Duration(mrand.Int64N(int64(*backoff)))
	if retryAfter > 0 {
		wait = retryAfter
	}
	*backoff *= 2
	if time.Now().Add(wait).After(deadline) {
		slog.Warn("push: giving up, retry would land past the notification's usefulness",
			"tag", tag, "wait", wait, "budget", pushRetryBudget)
		return false
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Each is marotte's bug. Authorization refusals have their own disposition, because whose key is
// wrong decides pruning.
func permanentHint(code int) string {
	switch code {
	case http.StatusBadRequest:
		return "malformed push request or headers"
	case http.StatusRequestEntityTooLarge:
		return "payload over the vendor record limit; pushBodyCap is too high"
	default:
		return "unexpected status, not retryable"
	}
}

// parseRetryAfter reads a Retry-After header in either legal form: a
// delay in seconds, or an HTTP-date. An absent, malformed or past value
// yields 0, which leaves the caller on its own backoff schedule.
func parseRetryAfter(h string) time.Duration {
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(h); err == nil {
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

// pushVerdict is the push channel's answer for one notice. subs is keyed by profile tag and is empty unless
// pushable; debounced reports the kind and subject's quiet window still open, which bounds pushes only;
// stampedAt is the debounce stamp this verdict wrote, zero when it wrote none.
type pushVerdict struct {
	stampedAt time.Time
	subs      map[string]marotte.PushSubscription
	pushable  bool
	debounced bool
}

// preflightSend evaluates every pre-send gate and stamps the debounce under one mu hold (closing the
// decide/record TOCTOU). pushable is healthy and the kind registered and enabled.
func (s *Service) preflightSend(notifyType marotte.PushKind, subject marotte.PushSubject) pushVerdict {
	return s.pushGates(notifyType, subject, true)
}

// peekSend is preflightSend's verdict without the stamp, for a notice that is never delivered.
func (s *Service) peekSend(notifyType marotte.PushKind, subject marotte.PushSubject) pushVerdict {
	return s.pushGates(notifyType, subject, false)
}

func (s *Service) pushGates(notifyType marotte.PushKind, subject marotte.PushSubject, stamp bool) pushVerdict {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.healthy {
		return pushVerdict{}
	}
	if !notifyType.Valid() {
		slog.Warn("push: unknown notification kind", "kind", string(notifyType))
		return pushVerdict{}
	}
	if !s.prefs[notifyType] {
		return pushVerdict{}
	}
	v := pushVerdict{pushable: true, subs: make(map[string]marotte.PushSubscription, len(s.subs))}
	for _, sub := range s.subs {
		v.subs[tagOf(sub.Endpoint)] = sub
	}
	key := debounceKey(notifyType, subject)
	if last, ok := s.lastPush[key]; ok && time.Since(last) < pushDebounce {
		slog.Debug("push: debounced", "kind", string(notifyType), "subject", key.subject)
		v.debounced = true
		return v
	}
	if !stamp {
		return v
	}
	s.pruneDebounceLocked()
	v.stampedAt = time.Now()
	s.lastPush[key] = v.stampedAt
	return v
}

// unstampDebounce removes key's debounce stamp while it is still the one taken at at.
func (s *Service) unstampDebounce(key pushDebounceKey, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.lastPush[key]; ok && last.Equal(at) {
		delete(s.lastPush, key)
	}
}

// pruneDebounceLocked drops entries whose window has expired. Caller holds mu.
// An expired entry cannot suppress anything, so this only bounds map growth.
func (s *Service) pruneDebounceLocked() {
	if len(s.lastPush) < debounceHighWater {
		return
	}
	for k, at := range s.lastPush {
		if time.Since(at) >= pushDebounce {
			delete(s.lastPush, k)
		}
	}
}

// No-op on empty.
func (s *Service) pruneStale(stale []string) {
	if len(stale) == 0 {
		return
	}
	s.mu.Lock()
	for _, ep := range stale {
		delete(s.subs, ep)
	}
	s.mu.Unlock()
	s.saveSubs(s.lifetime)
}

// RFC 8030 section 5.3 urgencies. Only these two are used: nothing marotte
// sends is an advertisement or a topic update, which are what the other two
// rungs describe.
const (
	urgencyNormal = "normal"
	urgencyHigh   = "high"
)

// urgencyFor maps a kind onto its RFC 8030 section 5.3 urgency. A permission ask blocks
// the turn ("time-sensitive alert"); everything else is "chat or calendar message".
func urgencyFor(kind marotte.PushKind) string {
	if kind == marotte.PushKindPermission {
		return urgencyHigh
	}
	return urgencyNormal
}

// RFC 8030 section 5.2 TTLs: how long a push service may hold a notification for an OFFLINE device. Not
// pushRetryBudget (this server's retrying); do not derive one from the other. Each value is how long an OS alert is
// still worth popping, not how long its fact stays true.
const (
	// The dock replays an unanswered permission ask on reconnect, so this buys only promptness.
	ttlPermission = 10 * time.Minute
	// An hour later the reader has come back or stopped waiting.
	ttlAgentFinished = time.Hour
	ttlPRStatus      = time.Hour
	ttlRunOutcome    = time.Hour
	ttlSignIn        = time.Hour
	ttlBotRule       = time.Hour
)

// ttlDuration is how long a notification of kind is worth showing. A kind outside the switch is refused by
// pushGates, so its zero is never sent.
func ttlDuration(kind marotte.PushKind) time.Duration {
	switch kind {
	case marotte.PushKindPermission:
		return ttlPermission
	case marotte.PushKindAgentFinished:
		return ttlAgentFinished
	case marotte.PushKindPRStatus:
		return ttlPRStatus
	case marotte.PushKindRunOutcome:
		return ttlRunOutcome
	case marotte.PushKindSignIn:
		return ttlSignIn
	case marotte.PushKindBotRule:
		return ttlBotRule
	}
	return 0
}

// ttlSeconds renders d as RFC 8030's whole seconds, rounded up so a push is never cut short of its window.
func ttlSeconds(d time.Duration) string {
	return strconv.FormatInt(int64((d+time.Second-1)/time.Second), 10)
}

// push performs RFC 8291 encryption and delivers the payload, which the push service may hold
// for ttl, to a single subscriber endpoint via HTTP POST with VAPID authentication.
// It returns the status code and, for a rate-limited or unavailable
// service, the Retry-After delay it asked for (0 when absent).
func (s *Service) push(
	ctx context.Context,
	sub marotte.PushSubscription,
	payload []byte,
	meta pushMeta,
	ttl time.Duration,
) (int, time.Duration, error) {
	// Bound the payload before any allocation; this is what bounds encryptPayload's
	// len(payload)+1. pushBodyCap is the pre-pad ceiling under the spec's 4096-byte record.
	if len(payload) > pushBodyCap {
		return 0, 0, fmt.Errorf("payload too large: %d bytes (max %d)", len(payload), pushBodyCap)
	}
	body, err := encryptPayload(sub, payload)
	if err != nil {
		return 0, 0, err
	}
	vapidAuth, err := s.vapidHeader(sub.Endpoint)
	if err != nil {
		return 0, 0, err
	}

	// Merge with s.lifetime UNCONDITIONALLY: merging only when it is already cancelled leaves
	// a send that started healthy blind to a later Close.
	reqCtx, mergeCleanup := mergeCtx(ctx, s.lifetime)
	defer mergeCleanup()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Authorization", vapidAuth)
	req.Header.Set("TTL", ttlSeconds(ttl))
	req.Header.Set("Urgency", urgencyFor(meta.kind))
	req.Header.Set("Topic", meta.topic)
	req.ContentLength = int64(len(body))

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	// Drain (capped: the body is untrusted) and close so keep-alive can reuse the connection.
	if _, copyErr := io.Copy(io.Discard, io.LimitReader(resp.Body, pushResponseCap)); copyErr != nil {
		slog.Debug("push: drain response body", "error", copyErr)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, parseRetryAfter(resp.Header.Get("Retry-After")), nil
}

// encryptPayload performs RFC 8291 (aes128gcm) content encryption and returns the wire
// body: salt(16) || rs(4) || idlen(1) || ephemeralPublicKey || ciphertext.
// The caller bounds len(payload) to pushBodyCap.
func encryptPayload(sub marotte.PushSubscription, payload []byte) ([]byte, error) {
	clientPubBytes, err := base64.RawURLEncoding.DecodeString(sub.Keys.P256dh)
	if err != nil {
		return nil, fmt.Errorf("decode p256dh: %w", err)
	}
	authSecret, err := base64.RawURLEncoding.DecodeString(sub.Keys.Auth)
	if err != nil {
		return nil, fmt.Errorf("decode auth: %w", err)
	}
	clientPub, err := ecdh.P256().NewPublicKey(clientPubBytes)
	if err != nil {
		return nil, fmt.Errorf("import client key: %w", err)
	}
	ephPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := ephPriv.ECDH(clientPub)
	if err != nil {
		return nil, err
	}

	salt := make([]byte, 16)
	if _, saltErr := rand.Read(salt); saltErr != nil {
		return nil, saltErr
	}
	cek, nonce, err := deriveKeyNonce(keyMaterial{
		Shared:     shared,
		AuthSecret: authSecret,
		ClientPub:  clientPubBytes,
		ServerPub:  ephPriv.PublicKey().Bytes(),
		Salt:       salt,
	})
	if err != nil {
		return nil, err
	}

	// RFC 8188 §2.1 single-record plaintext: the payload followed by the 0x02 padding
	// delimiter, NOT the obsolete "aesgcm" draft's 2-byte zero prefix. A conformant
	// browser silently DISCARDS an aes128gcm record whose delimiter octet is not 0x02.
	padded := make([]byte, len(payload)+1)
	copy(padded, payload)
	padded[len(payload)] = 0x02

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, padded, nil)

	ephPubBytes := ephPriv.PublicKey().Bytes()
	body := make([]byte, 0, 16+4+1+len(ephPubBytes)+len(ciphertext))
	body = append(body, salt...)
	body = binary.BigEndian.AppendUint32(body, 4096)
	body = append(body, byte(len(ephPubBytes))) //nolint:gosec // G115: value bounded by protocol
	body = append(body, ephPubBytes...)
	body = append(body, ciphertext...)
	return body, nil
}

// pushTruncMarker marks a trimmed title or body. textsafe's Capped pair charges
// it INSIDE the byte cap, so a trimmed field's total — marker included — never
// exceeds the budget fitToCap hands it.
const pushTruncMarker = "..."

// fitToCap trims the body, then (only if an empty body still overflows) the title, until
// the marshaled payload fits pushBodyCap, and reports whether it trimmed. textsafe's
// Capped pair never splits a rune and charges the marker inside the cap.
func fitToCap(in *marotte.NotificationPayload) (fit marotte.NotificationPayload, truncated bool) {
	n := *in
	if marshaledLen(&n) <= pushBodyCap {
		return n, false
	}
	for marshaledLen(&n) > pushBodyCap {
		over := marshaledLen(&n) - pushBodyCap
		switch {
		case len(n.Body) > over:
			n.Body, _ = textsafe.SanitizeCapped(n.Body, len(n.Body)-over, pushTruncMarker)
		case n.Body != "":
			n.Body = "" // too small to absorb the overflow; drop it
		case len(n.Title) > over:
			n.Title, _ = textsafe.SanitizeSingleLineCapped(n.Title, len(n.Title)-over, pushTruncMarker)
		default:
			n.Title = "" // pathological: cap below the JSON envelope size
		}
	}
	return n, true
}

// Marshaling cannot fail here.
func marshaledLen(n *marotte.NotificationPayload) int {
	p, _ := json.Marshal(n)
	return len(p)
}

func mergeCtx(primary, secondary context.Context) (ctx context.Context, cleanup func()) {
	ctx, cancel := context.WithCancel(primary)
	stop := context.AfterFunc(secondary, func() { cancel() })
	cleanup = func() {
		stop()
		cancel()
	}
	return ctx, cleanup
}
