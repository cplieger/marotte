// Package wirenum holds the integer types marotte's wire structs use for a field wider than 32 bits.
// Each carries a Range within JavaScript's safe integers, which wiregen requires of such a field and
// the generated decoders enforce, so a value the server sends is one the browser reads exactly.
package wirenum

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
