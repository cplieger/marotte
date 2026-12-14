package wirenum_test

import (
	"encoding/json"
	"testing"

	"github.com/cplieger/marotte/internal/wirenum"
)

func TestRange(t *testing.T) {
	const maxSafe = 1<<53 - 1
	tests := []struct {
		name   string
		r      func() (int64, int64)
		lo, hi int64
	}{
		{"Int spans the signed safe integers", wirenum.Int(0).Range, -maxSafe, maxSafe},
		{"Int64 spans the signed safe integers", wirenum.Int64(0).Range, -maxSafe, maxSafe},
		{"Counter spans the non-negative safe integers", wirenum.Counter(0).Range, 0, maxSafe},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lo, hi := tt.r()
			if lo != tt.lo || hi != tt.hi {
				t.Errorf("Range() = (%d, %d), want (%d, %d)", lo, hi, tt.lo, tt.hi)
			}
		})
	}
}

func TestCounterUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want wirenum.Counter
		ok   bool
	}{
		{"zero", `0`, 0, true},
		{"largest safe integer", `9007199254740991`, 1<<53 - 1, true},
		{"null keeps the value", `null`, 7, true},
		{"negative", `-1`, 0, false},
		{"past the safe integers", `9007199254740992`, 0, false},
		{"past int64", `18446744073709551615`, 0, false},
		{"fraction", `1.5`, 0, false},
		{"exponent", `1e3`, 0, false},
		{"string", `"5"`, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := wirenum.Counter(7)
			err := json.Unmarshal([]byte(tt.in), &got)
			if (err == nil) != tt.ok {
				t.Fatalf("Unmarshal(%s) error = %v, want ok %v", tt.in, err, tt.ok)
			}
			if tt.ok && got != tt.want {
				t.Errorf("Unmarshal(%s) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestCounterOf(t *testing.T) {
	tests := []struct {
		name string
		in   uint64
		want wirenum.Counter
	}{
		{"zero", 0, 0},
		{"largest safe integer", 1<<53 - 1, 1<<53 - 1},
		{"past the safe integers is held at the top", 1 << 53, 1<<53 - 1},
		{"largest uint64 is held at the top", ^uint64(0), 1<<53 - 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wirenum.CounterOf(tt.in); got != tt.want {
				t.Errorf("CounterOf(%d) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestCounterUint64(t *testing.T) {
	tests := []struct {
		name string
		in   wirenum.Counter
		want uint64
	}{
		{"zero", 0, 0},
		{"largest safe integer", 1<<53 - 1, 1<<53 - 1},
		{"negative is zero", -1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.Uint64(); got != tt.want {
				t.Errorf("Counter(%d).Uint64() = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}
