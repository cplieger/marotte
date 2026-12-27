package subject

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
)

type testRow struct {
	Name string
	N    int
}

func newTestRows(v *Versions) *Rows[testRow] {
	return NewRows(v, KindRuns, "", func(a, b testRow) bool { return a == b })
}

func keysOf(rows []*Row[testRow]) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Key)
	}
	slices.Sort(out)
	return out
}

func TestRows_SinceAnswersChangedRemovedAndVersion(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	r.Apply(map[string]testRow{"a": {"a", 1}, "b": {"b", 1}, "c": {"c", 1}}, nil)
	held := r.Version()
	r.Apply(map[string]testRow{"a": {"a", 2}}, nil)
	r.Apply(nil, []string{"b"})

	d := r.Since(held)
	if d.Whole {
		t.Fatalf("Since(%d) answered whole; the ring holds every version after it", held)
	}
	if got := keysOf(d.Upserts); !slices.Equal(got, []string{"a"}) {
		t.Errorf("Since upserts = %v, want [a]", got)
	}
	if !slices.Equal(d.Removed, []string{"b"}) {
		t.Errorf("Since removed = %v, want [b]", d.Removed)
	}
	if d.Version != r.Version() {
		t.Errorf("Since version = %d, want %d", d.Version, r.Version())
	}
	if cur, _ := v.Current(KindRuns, ""); cur != strconv.FormatUint(r.Version(), 10) {
		t.Errorf("Versions.Current = %q, want the collection's version %d", cur, r.Version())
	}
}

func TestRows_SinceCurrentAnswersNothing(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	r.Apply(map[string]testRow{"a": {"a", 1}}, nil)
	d := r.Since(r.Version())
	if d.Whole || len(d.Upserts) != 0 || len(d.Removed) != 0 || d.Version != r.Version() {
		t.Fatalf("Since(current) = %+v, want no rows at version %d", d, r.Version())
	}
}

func TestRows_ARowRemovedThenAddedIsAnUpsertOnly(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	r.Apply(map[string]testRow{"a": {"a", 1}}, nil)
	held := r.Version()
	r.Apply(nil, []string{"a"})
	r.Apply(map[string]testRow{"a": {"a", 3}}, nil)
	d := r.Since(held)
	if got := keysOf(d.Upserts); !slices.Equal(got, []string{"a"}) || len(d.Removed) != 0 {
		t.Fatalf("Since = upserts %v removed %v, want upserts [a] and no removal", got, d.Removed)
	}
}

func TestRows_SinceOlderThanTheRingIsWhole(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	r.Apply(map[string]testRow{"a": {"a", 0}, "gone": {"gone", 0}}, nil)
	held := r.Version()
	r.Apply(nil, []string{"gone"})
	for i := 1; i <= RingVersions; i++ {
		r.Apply(map[string]testRow{"a": {"a", i}}, nil)
	}
	d := r.Since(held)
	if !d.Whole {
		t.Fatalf("Since(%d) after %d more versions: Whole false, want true", held, RingVersions+1)
	}
	if got := keysOf(d.Upserts); !slices.Equal(got, []string{"a"}) {
		t.Errorf("whole upserts = %v, want every current row [a]", got)
	}
	if len(d.Removed) != 0 {
		t.Errorf("whole removed = %v, want none: a whole answer replaces what the client holds", d.Removed)
	}
	// The oldest version the ring still holds answers a delta.
	if d := r.Since(r.Version() - RingVersions); d.Whole {
		t.Errorf("Since(current-%d) answered whole; the ring holds %d versions", RingVersions, RingVersions)
	}
}

func TestRows_SinceFromAnotherEpochIsWhole(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	r.Apply(map[string]testRow{"a": {"a", 1}}, nil)
	// A version this process never minted: the client held it from a process before a restart.
	d := r.Since(r.Version() + 5)
	if !d.Whole || !slices.Equal(keysOf(d.Upserts), []string{"a"}) {
		t.Fatalf("Since(unminted) = %+v, want whole with [a]", d)
	}
}

func TestRows_AnUnchangedValueMintsNothing(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	if _, ok := r.Apply(map[string]testRow{"a": {"a", 1}}, nil); !ok {
		t.Fatal("first Apply minted nothing")
	}
	before := r.Version()
	if c, ok := r.Apply(map[string]testRow{"a": {"a", 1}}, []string{"never-held"}); ok {
		t.Fatalf("Apply of an unchanged value and an absent removal = %+v, want no change", c)
	}
	if r.Version() != before {
		t.Fatalf("version moved %d -> %d on an unchanged value", before, r.Version())
	}
}

func TestRows_RowsAreImmutableAndCarryTheirRV(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	r.Apply(map[string]testRow{"a": {"a", 1}, "b": {"b", 1}}, nil)
	first := r.Version()
	snap := r.Snapshot()
	r.Apply(map[string]testRow{"a": {"a", 2}}, nil)

	var heldA *Row[testRow]
	for _, row := range snap.Upserts {
		if row.Key == "a" {
			heldA = row
		}
	}
	if heldA == nil || heldA.Value.N != 1 || heldA.RV != first {
		t.Fatalf("held snapshot's row a = %+v, want the old value at rv %d", heldA, first)
	}
	now := r.Snapshot()
	for _, row := range now.Upserts {
		switch row.Key {
		case "a":
			if row == heldA || row.Value.N != 2 || row.RV != r.Version() {
				t.Errorf("row a = %+v, want a new row at rv %d", row, r.Version())
			}
		case "b":
			if row.RV != first {
				t.Errorf("row b rv = %d, want %d: it has not changed since", row.RV, first)
			}
		}
	}
	if !now.Whole || now.Version != r.Version() {
		t.Errorf("Snapshot = whole %v version %d, want whole at %d", now.Whole, now.Version, r.Version())
	}
}

func TestRows_ApplyAnswersTheChangeItMinted(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	r.Apply(map[string]testRow{"a": {"a", 1}, "b": {"b", 1}}, nil)
	c, ok := r.Apply(map[string]testRow{"a": {"a", 1}, "b": {"b", 2}}, []string{"a"})
	if !ok {
		t.Fatal("Apply minted nothing")
	}
	if got := keysOf(c.Upserts); !slices.Equal(got, []string{"b"}) {
		t.Errorf("change upserts = %v, want [b]: a is removed in the same change", got)
	}
	if !slices.Equal(c.Removed, []string{"a"}) || c.Version != r.Version() || c.Whole {
		t.Errorf("change = %+v, want removed [a] at %d", c, r.Version())
	}
	if c.Stamp().Kind != string(KindRuns) || c.Stamp().Version != strconv.FormatUint(c.Version, 10) {
		t.Errorf("change stamp = %+v, want kind runs at %d", c.Stamp(), c.Version)
	}
}

func TestRow_EncodesLowercaseKeysAndADecimalStringRV(t *testing.T) {
	row := Row[testRow]{Key: "a", Value: testRow{"a", 1}, RV: 1<<53 + 1}
	got, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"value":{"Name":"a","N":1},"key":"a","rv":"9007199254740993"}`
	if string(got) != want {
		t.Errorf("Row encodes as %s, want %s", got, want)
	}
}
