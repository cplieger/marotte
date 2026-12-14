package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

// stamp orders the stored document's versions, compared epoch first: revision counts Update's
// writes within one epoch, and only a later epoch counts again from 1. Both fields stay within
// jsonx.MaxSafeInteger because pages compare them as numbers.
type stamp struct {
	epoch    uint64
	revision uint64
}

// decodeStampField decodes one stamp field, refusing a value above jsonx.MaxSafeInteger.
func decodeStampField(dst *uint64, raw json.RawMessage) error {
	var v uint64
	if err := decodeInto(&v, raw); err != nil {
		return err
	}
	if v > jsonx.MaxSafeInteger {
		return fmt.Errorf("settings: version field %d is above %d", v, uint64(jsonx.MaxSafeInteger))
	}
	*dst = v
	return nil
}

// decodeStampCounter is decodeStampField for a wire Counter.
func decodeStampCounter(dst *wirenum.Counter, raw json.RawMessage) error {
	var v uint64
	if err := decodeStampField(&v, raw); err != nil {
		return err
	}
	*dst = wirenum.CounterOf(v)
	return nil
}

// stampOf reads doc's KeySettingsEpoch and KeySettingsRevision; an absent or malformed value,
// one above jsonx.MaxSafeInteger included, is 0.
func stampOf(doc map[string]json.RawMessage) stamp {
	var s stamp
	if raw, ok := doc[KeySettingsEpoch]; ok {
		_ = decodeStampField(&s.epoch, raw)
	}
	if raw, ok := doc[KeySettingsRevision]; ok {
		_ = decodeStampField(&s.revision, raw)
	}
	return s
}

// next is the stamp a write over a document stamped stored commits at now, or false when no later
// stamp fits under jsonx.MaxSafeInteger. It continues the count only over the stamp this process
// last wrote (c.committed), and only while nothing it published or applied since is above it
// (c.high). Otherwise it starts an epoch above all three, in milliseconds: a count read back from
// a restored copy could repeat one a page holds. With the epoch saturated by a hand-edited stamp,
// the count continues above them.
func (c *cache) next(stored stamp, now time.Time) (stamp, bool) {
	top := c.committed
	if top.below(c.high) {
		top = c.high
	}
	if stored.epoch != 0 && stored.revision != 0 && stored == c.committed && top == c.committed {
		return stored.successor()
	}
	if epoch := max(uint64(max(now.UnixMilli(), 0)), stored.epoch+1, top.epoch+1); epoch <= jsonx.MaxSafeInteger {
		return stamp{epoch: epoch, revision: 1}, true
	}
	if stored.below(top) {
		return top.successor()
	}
	return stored.successor()
}

// raise lifts c.high to s. writeMu must be held.
func (c *cache) raise(s stamp) {
	if c.high.below(s) {
		c.high = s
	}
}

// successor is the next stamp after s within jsonx.MaxSafeInteger: the next revision, else the
// next epoch's first.
func (s stamp) successor() (stamp, bool) {
	switch {
	case s.revision < jsonx.MaxSafeInteger:
		return stamp{epoch: s.epoch, revision: s.revision + 1}, true
	case s.epoch < jsonx.MaxSafeInteger:
		return stamp{epoch: s.epoch + 1, revision: 1}, true
	}
	return stamp{}, false
}

func (s stamp) below(than stamp) bool {
	return s.epoch < than.epoch || (s.epoch == than.epoch && s.revision < than.revision)
}

func (s stamp) write(doc map[string]json.RawMessage) {
	doc[KeySettingsEpoch] = json.RawMessage(strconv.FormatUint(s.epoch, 10))
	doc[KeySettingsRevision] = json.RawMessage(strconv.FormatUint(s.revision, 10))
}

func (s stamp) event() marotte.ServerEvent {
	return marotte.NewEvent(marotte.EventSettingsUpdated, "",
		marotte.SettingsUpdatedPayload{SettingsEpoch: wirenum.CounterOf(s.epoch), SettingsRevision: wirenum.CounterOf(s.revision)})
}

// Announce publishes a settings_updated event stamped with the stored document's version, for a
// change to the effective settings that writes nothing, such as a kiro-cli default. It holds
// Update's lock, so no write's event leaves between its read and its publish. With no readable
// document the stamp is 0, as a settings read answers then.
func Announce(ctx context.Context, configDir string, publish func(context.Context, marotte.ServerEvent)) {
	if configDir == "" {
		publish(ctx, stamp{}.event())
		return
	}
	c := getCache(configDir)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	s := readStamp(configDir)
	c.raise(s)
	publish(ctx, s.event())
}

func readStamp(configDir string) stamp {
	doc, err := Stored(configDir)
	if err == nil {
		return stampOf(doc)
	}
	slog.Warn("settings: change announced without a version", "error", fmt.Errorf("%w: %w", ErrUnreadable, err))
	return stamp{}
}
