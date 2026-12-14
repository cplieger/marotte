package wirenum_test

import (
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
