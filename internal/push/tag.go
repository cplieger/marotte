package push

import (
	"crypto/sha256"
	"encoding/base64"

	"github.com/cplieger/marotte/internal/marotte"
)

// tagLen is the length of a client tag: 22 base64url characters carry 132 bits,
// inside the [A-Za-z0-9_-]{1,64} grammar of the SSE-Client header.
const tagLen = 22

// tagOf derives the presence tag of a push subscription: base64url(sha256(endpoint))
// truncated to tagLen. The page computes the same value and sends it as SSE-Client, so a
// presence row and the subscription it silences share a key. Safe to log; the endpoint is not.
func tagOf(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return base64.RawURLEncoding.EncodeToString(sum[:])[:tagLen]
}

// topicLen is the 24 hashed bytes RFC 8030 section 5.4's Topic can carry: 32 base64url characters, its ceiling.
const topicLen = 24

// topicOf is the RFC 8030 section 5.4 Topic of a push about subject: its OS tag hashed, so the push service keeps
// one stored push per tray slot. The tag carries ':' and '#' and can be longer than a Topic may be.
func topicOf(subject marotte.PushSubject) string {
	sum := sha256.Sum256([]byte(subject.Tag()))
	return base64.RawURLEncoding.EncodeToString(sum[:topicLen])
}
