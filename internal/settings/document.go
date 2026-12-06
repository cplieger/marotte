package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
)

// Document is one generation of config.json, parsed once. Every value decoded from it comes from the same bytes, with
// no I/O, so readers that take a Document cannot mix two readings. The zero Document is the absent document.
type Document struct {
	raw map[string]json.RawMessage
}

// ErrUnparseable marks a Read whose generation holds bytes that are not one JSON object of at most maxBytes; an
// oversized file lands here too.
var ErrUnparseable = errors.New("settings: config.json does not parse")

// Read reads config.json once and parses it once, answering an absent or unreadable read by ownedfile's rule: while
// such a read is held, the applied document under its generation. gen is the generation the bytes were stored under;
// an adopted absence is the empty document, one generation while it stays absent. err wraps ErrUnparseable, with that
// generation's gen, for refused bytes; any other err (it wraps ErrUnreadable when the file was read, else it is ctx's)
// has gen 0.
func Read(ctx context.Context, configDir string) (doc Document, gen uint64, err error) {
	g := readGeneration(ctx, configDir)
	if g.err != nil {
		return Document{}, 0, g.err
	}
	raw, err := parsedOf(configDir, g)
	if err != nil {
		return Document{}, g.gen, fmt.Errorf("%w: %w", ErrUnparseable, err)
	}
	return Document{raw: raw}, g.gen, nil
}

// errStoredMismatch is why a stored key did not decode, worded without encoding/json's text, which quotes the
// stored value.
const errStoredMismatch = "the stored value does not fit its type"

// Lookup decodes key from d: found reports the key was present and decoded; err wraps errKeyParse for a present key
// that does not decode into T, a stored null included (decodeInto).
func Lookup[T any](d Document, key string) (value T, found bool, err error) {
	var zero T
	v, ok := d.raw[key]
	if !ok {
		return zero, false, nil
	}
	var out T
	if decodeInto(&out, v) != nil {
		return zero, false, fmt.Errorf("%w %s: %s", errKeyParse, key, errStoredMismatch)
	}
	return out, true, nil
}

// LookupOr is Lookup with a default: an absent key reads as def, and a key that does not decode reads as def and logs
// "settings: parse <key>" at Warn.
func LookupOr[T any](d Document, key string, def T) T {
	v, ok, err := Lookup[T](d, key)
	if err != nil {
		slog.Warn("settings: parse "+key, "error", err)
	}
	if !ok {
		return def
	}
	return v
}

// Into decodes key into out and reports success, logging a key that does not decode. A stored null does not decode:
// encoding/json would leave out as it was and report success.
func (d Document) Into(key string, out any) bool {
	v, ok := d.raw[key]
	if !ok {
		return false
	}
	if string(v) == "null" || json.Unmarshal(v, out) != nil {
		slog.Warn("settings: parse "+key, "error", errStoredMismatch)
		return false
	}
	return true
}

// DebugLogsIn is DebugLogs over d: anything but a stored true is info.
func DebugLogsIn(d Document) bool {
	var on bool
	return d.Into(KeyDebugLogs, &on) && on
}

// HighThroughputIn reports whether the next engine starts with the high throughput launcher; an absent or invalid
// value is the default.
func HighThroughputIn(d Document) bool {
	return LookupOr(d, KeyHighThroughput, defaultHighThroughput)
}

// MCPWaitForReadyIn is MCPWaitForReady over d: anything but a stored true is off.
func MCPWaitForReadyIn(d Document) bool {
	return LookupOr(d, KeyMCPWaitForReady, false)
}
