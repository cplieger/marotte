// Package server — the Idempotency-Key dedup middleware.
//
// A retried mutation carrying a stable `Idempotency-Key` header replays the first response
// instead of re-executing. This is the app's ONLY idempotency layer, POST /api/command
// included; do not add a body-keyed dedup beside it.
package server

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/httpreply"
)

// idempotencyHeader is the request header carrying the client's
// idempotency key, set by @cplieger/reactive/actions apiAction.
const idempotencyHeader = "Idempotency-Key"

// idempotencyTTL: 5 minutes is long enough to cover a client's network-retry
// window after a transient failure, short enough that a stale replay
// can't outlive the user's intent.
const idempotencyTTL = 5 * time.Minute

// idempotencyMaxEntries bounds the number of cached entries as a hard
// memory ceiling between janitor sweeps.
const idempotencyMaxEntries = 10_000

// idempotencyMaxBody caps the response body buffered for replay; a larger response is
// written through but not cached.
const idempotencyMaxBody = 1 << 20

// idempotencyMaxFingerprint caps the request body read to fingerprint it; a larger request skips dedup, as a
// missing key does.
const idempotencyMaxFingerprint = 32 << 20

// fingerprintedPath is the one route whose key is checked against the request it was first used with: a command's
// body names what it does. Every other route replays by key alone, an upload of any size included.
const fingerprintedPath = "/api/command"

// codeKeyReused is the 422 code for a key retried with another request (IETF Idempotency-Key draft 07 §2.7).
const codeKeyReused = "idempotency_key_reused"

// Keys are opaque and may contain '/', ':', '->' and spaces.
const maxIdempotencyKeyBytes = 256

// GET/HEAD/OPTIONS (and anything else) pass straight through: they are either safe/idempotent
// already or carry no mutation to replay.
func idempotentMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// validIdempotencyKey reports whether key is safe as a dedup key: non-empty, within the byte
// cap, and free of control characters (header injection, log forging). Permissive about
// charset, because rejecting a valid key would silently disable dedup.
func validIdempotencyKey(key string) bool {
	if key == "" || len(key) > maxIdempotencyKeyBytes {
		return false
	}
	for i := range len(key) {
		if key[i] < 0x20 || key[i] == 0x7f {
			return false
		}
	}
	return true
}

// idempotencyCompositeKey scopes the key to method+path+key; NUL separators keep the parts
// unambiguous.
func idempotencyCompositeKey(method, path, key string) string {
	return method + "\x00" + path + "\x00" + key
}

// An in-flight slot (inflight = true) marks a request currently executing under the key; a
// completed slot carries the captured response for replay until ts+ttl.
// fingerprint is the request the key was first used with.
type idempotencyEntry struct {
	ts    time.Time
	ct    string
	allow string
	// requestID is the first request's id, which a refusal body names; a replay names its own.
	requestID   string
	body        []byte
	status      int
	fingerprint [sha256.Size]byte
	inflight    bool
}

// idempotencyCache deduplicates REST mutations by composite key, never holding its lock
// across the wrapped handler.
type idempotencyCache struct {
	entries    map[string]*idempotencyEntry
	done       chan struct{}
	ttl        time.Duration
	maxEntries int
	maxBody    int
	mu         sync.Mutex
	stopOnce   sync.Once
}

// newIdempotencyCache constructs a cache with the given TTL and starts its janitor; call stop().
func newIdempotencyCache(ttl time.Duration) *idempotencyCache {
	c := &idempotencyCache{
		entries:    make(map[string]*idempotencyEntry),
		done:       make(chan struct{}),
		ttl:        ttl,
		maxEntries: idempotencyMaxEntries,
		maxBody:    idempotencyMaxBody,
	}
	go c.janitor()
	return c
}

// begin also evicts lazily.
func (c *idempotencyCache) janitor() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			c.sweep(time.Now())
		}
	}
}

// stop halts the janitor goroutine. Idempotent.
func (c *idempotencyCache) stop() {
	c.stopOnce.Do(func() { close(c.done) })
}

// In-flight markers are never swept by age: that would open a double-execution window for a
// long-running handler.
func (c *idempotencyCache) sweep(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if !e.inflight && now.Sub(e.ts) >= c.ttl {
			delete(c.entries, k)
		}
	}
}

// begin atomically transitions the slot for key. Exactly one of three outcomes:
//   - (entry, false): a fresh completed entry exists → replay it, or refuse one first used with another request.
//   - (nil, true):    another request holds the key → 409.
//   - (nil, false):   key claimed in-flight; caller owns it and must
//     resolve via complete() or abort().
func (c *idempotencyCache) begin(key string, fp [sha256.Size]byte) (*idempotencyEntry, bool) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok {
		if e.inflight {
			return nil, true
		}
		if now.Sub(e.ts) < c.ttl {
			return e, false
		}
		delete(c.entries, key)
	}
	if len(c.entries) >= c.maxEntries {
		c.evictOldestCompletedLocked()
	}
	c.entries[key] = &idempotencyEntry{ts: now, inflight: true, fingerprint: fp}
	return nil, false
}

// complete replaces the in-flight marker with a cached response. The body is copied so the
// handler's buffer cannot alias it.
func (c *idempotencyCache) complete(key string, fp [sha256.Size]byte, e *idempotencyEntry) {
	stored := *e
	stored.body, stored.ts, stored.fingerprint, stored.inflight = slices.Clone(e.body), time.Now(), fp, false
	c.mu.Lock()
	c.entries[key] = &stored
	c.mu.Unlock()
}

// abort clears an in-flight marker without storing a completed entry,
// so a retry can re-execute. It is also the defer-driven safety net if
// the handler panics. Never clobbers a completed entry (in case complete
// already ran).
func (c *idempotencyCache) abort(key string) {
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && e.inflight {
		delete(c.entries, key)
	}
	c.mu.Unlock()
}

// Callers hold c.mu. In-flight markers are never evicted (a concurrent retry would re-execute), so
// the map may briefly exceed the cap.
func (c *idempotencyCache) evictOldestCompletedLocked() {
	var oldestKey string
	var oldestTS time.Time
	for k, e := range c.entries {
		if e.inflight {
			continue
		}
		if oldestKey == "" || e.ts.Before(oldestTS) {
			oldestKey, oldestTS = k, e.ts
		}
	}
	if oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}

// Non-deduped requests get the real ResponseWriter (streaming stays correct); deduped ones write
// through and buffer.
func (c *idempotencyCache) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !idempotentMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		key := r.Header.Get(idempotencyHeader)
		if !validIdempotencyKey(key) {
			// Empty or malformed key: skip dedup rather than 400.
			next.ServeHTTP(w, r)
			return
		}

		fp, ok := requestFingerprint(r)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		ck := idempotencyCompositeKey(r.Method, r.URL.Path, key)
		replay, inflight := c.begin(ck, fp)
		if answered(w, r, fp, replay, inflight) {
			return
		}

		// The deferred resolve clears the in-flight marker even if the handler panics.
		cw := &idempotencyWriter{rec: httpserver.NewStatusRecorder(w), limit: c.maxBody}
		settled := false
		defer func() {
			if !settled {
				c.abort(ck)
			}
		}()
		next.ServeHTTP(cw, r)
		settled = true

		// Cache only deterministic outcomes (<500) within the cap; a 5xx stays retryable, and so does a 429, which asks for the retry.
		if st := cw.rec.Status(); st < 500 && st != http.StatusTooManyRequests && !cw.overflow {
			c.complete(ck, fp, &idempotencyEntry{
				status: st, ct: cw.Header().Get("Content-Type"), allow: cw.Header().Get("Allow"),
				requestID: httpserver.RequestIDFromContext(r.Context()), body: cw.buf.Bytes(),
			})
		} else {
			c.abort(ck)
		}
	})
}

// answered writes begin's answer when it is not the caller's to run: 422 for a key first used with another request,
// the replay, or 409 while another request holds the key. False when the caller claimed the key.
func answered(w http.ResponseWriter, r *http.Request, fp [sha256.Size]byte, replay *idempotencyEntry, inflight bool) bool {
	switch {
	case replay != nil && replay.fingerprint != fp:
		httpserver.WriteJSONStatus(w, http.StatusUnprocessableEntity, httpreply.ErrorJSONWithCode(
			"this Idempotency-Key was already used with a different request", codeKeyReused,
		))
	case replay != nil:
		writeIdempotentReplay(w, r, replay)
	case inflight:
		// Genuine retries are sequential, so a true-concurrent duplicate gets 409.
		httpreply.Conflict(w, "request already in progress")
	default:
		return false
	}
	return true
}

// requestFingerprint is a hash of whether a program or marotte's page sent r (apicaller.Is) and r's body, which it
// reads and puts back for the handler; the zero fingerprint for any path but fingerprintedPath. False, with the body
// restored, for a body over idempotencyMaxFingerprint or one that failed to read.
func requestFingerprint(r *http.Request) ([sha256.Size]byte, bool) {
	var fp [sha256.Size]byte
	if r.URL.Path != fingerprintedPath {
		return fp, true
	}
	head, err := io.ReadAll(io.LimitReader(r.Body, idempotencyMaxFingerprint+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	if err != nil || len(head) > idempotencyMaxFingerprint {
		return fp, false
	}
	h := sha256.New()
	if apicaller.Is(r) {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	h.Write(head)
	copy(fp[:], h.Sum(nil))
	return fp, true
}

// writeIdempotentReplay writes a cached response under r's request id. securityMiddleware already
// set the baseline security headers; only the Content-Type and a 405's Allow need restoring.
func writeIdempotentReplay(w http.ResponseWriter, r *http.Request, e *idempotencyEntry) {
	if e.ct != "" {
		w.Header().Set("Content-Type", e.ct)
	}
	if e.allow != "" {
		w.Header().Set("Allow", e.allow)
	}
	body := e.body
	id := httpserver.RequestIDFromContext(r.Context())
	if e.status >= 400 && httpserver.ValidRequestID(e.requestID) && httpserver.ValidRequestID(id) {
		body = bytes.Replace(body, requestIDMember(e.requestID), requestIDMember(id), 1)
	}
	w.WriteHeader(e.status)
	_, _ = w.Write(body)
}

// requestIDMember is the request_id member as an envelope's JSON encoding writes it, for an id
// httpserver.ValidRequestID accepts, which needs no escaping.
func requestIDMember(id string) []byte { return []byte(`"request_id":"` + id + `"`) }

// idempotencyWriter writes through to the client while buffering status and body. It
// implements only http.ResponseWriter, deliberately not Flusher/Hijacker/ReaderFrom, so every
// byte flows through Write into the buffer. Past limit it sets overflow and stops buffering.
type idempotencyWriter struct {
	rec      *httpserver.StatusRecorder
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (cw *idempotencyWriter) Header() http.Header { return cw.rec.Header() }

func (cw *idempotencyWriter) WriteHeader(code int) { cw.rec.WriteHeader(code) }

func (cw *idempotencyWriter) Write(p []byte) (int, error) {
	n, err := cw.rec.Write(p)
	if !cw.overflow {
		if cw.buf.Len()+n > cw.limit {
			cw.overflow = true
			cw.buf.Reset() // won't cache → free the partial buffer
		} else {
			cw.buf.Write(p[:n])
		}
	}
	return n, err
}
