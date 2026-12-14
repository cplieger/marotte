// Package wirenum holds the integer types marotte's wire structs use for a field wider than 32 bits.
// Each carries a Range within JavaScript's safe integers, which wiregen requires of such a field and
// the generated decoders enforce, so a value the server sends is one the browser reads exactly.
package wirenum

import (
	"errors"
	"strconv"
)

// maxSafe is the largest integer a JSON number holds exactly in a JavaScript or float64 reader
// (RFC 8259 section 6).
const maxSafe = 1<<53 - 1

// Int is an int wire field.
type Int int

// Range bounds an Int to the integers a JSON number holds exactly.
func (Int) Range() (lo, hi int64) { return -maxSafe, maxSafe }

// Int64 is an int64 wire field.
type Int64 int64

// Range bounds an Int64 to the integers a JSON number holds exactly.
func (Int64) Range() (lo, hi int64) { return -maxSafe, maxSafe }

// Counter is a non-negative wire field its owner keeps as a uint64. It is signed because wiregen
// reads a Range only on a signed integer type.
type Counter int64

// Range bounds a Counter to the non-negative integers a JSON number holds exactly.
func (Counter) Range() (lo, hi int64) { return 0, maxSafe }

// CounterOf is u as a Counter, held at Range's top, which a uint64 counted up from zero does not
// reach in practice.
func CounterOf(u uint64) Counter {
	if u > maxSafe {
		return maxSafe
	}
	return Counter(u)
}

// Uint64 is c as the uint64 its owner keeps; a negative c, which UnmarshalJSON never yields, is 0.
func (c Counter) Uint64() uint64 {
	if c < 0 {
		return 0
	}
	return uint64(c)
}

// errCounter is a decoded Counter outside Range; it carries no input text, which a client chose.
var errCounter = errors.New("wirenum: a Counter is an integer from 0 to 2^53-1")

// UnmarshalJSON refuses a number outside Range, as the uint64 a Counter stands for refuses a
// negative one; null leaves c unchanged, as for any number.
func (c *Counter) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	v, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil || v < 0 || v > maxSafe {
		return errCounter
	}
	*c = Counter(v)
	return nil
}
