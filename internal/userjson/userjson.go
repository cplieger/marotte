// Package userjson prepares the bytes of a JSON file a person may have saved with an editor,
// refusing by name a file saved in a wide encoding (UTF-16 or UTF-32) that no JSON reader here accepts.
package userjson

import (
	"bytes"
	"fmt"
)

// bom is the UTF-8 byte order mark a Windows editor prepends to a saved file; encoding/json rejects it.
var bom = []byte{0xEF, 0xBB, 0xBF}

// wideMarks lists the wide-encoding byte order marks. UTF-32LE comes before UTF-16LE because
// FF FE 00 00 begins with FF FE.
var wideMarks = []struct {
	family string
	mark   []byte
}{
	{familyUTF32, []byte{0xFF, 0xFE, 0x00, 0x00}},
	{familyUTF32, []byte{0x00, 0x00, 0xFE, 0xFF}},
	{familyUTF16, []byte{0xFF, 0xFE}},
	{familyUTF16, []byte{0xFE, 0xFF}},
}

// The wide encoding families an EncodingError names.
const (
	familyUTF16 = "UTF-16"
	familyUTF32 = "UTF-32"
)

// EncodingError reports a file saved in a wide encoding. Family is "UTF-16" or "UTF-32".
type EncodingError struct {
	Family string
}

func (e *EncodingError) Error() string {
	return fmt.Sprintf("it is saved as %s; re-save it as UTF-8", e.Family)
}

// Body returns data without one leading UTF-8 byte order mark, as Python's utf-8-sig codec
// decodes it: a second mark stays, and fails the parse. Data without a mark is returned as is.
// Data that opens with a UTF-16 or UTF-32 mark, or reads as unmarked UTF-32 (`{\0\0\0` or
// `\0\0\0{`) or unmarked UTF-16 (its first four bytes alternate NULs, as `{\0"\0` or
// `\0{\0"`), fails with an *EncodingError.
func Body(data []byte) ([]byte, error) {
	for _, w := range wideMarks {
		if bytes.HasPrefix(data, w.mark) {
			return nil, &EncodingError{Family: w.family}
		}
	}
	if unmarkedUTF32(data) {
		return nil, &EncodingError{Family: familyUTF32}
	}
	if unmarkedUTF16(data) {
		return nil, &EncodingError{Family: familyUTF16}
	}
	return bytes.TrimPrefix(data, bom), nil
}

// unmarkedUTF32 reports data whose first character is ASCII encoded as one UTF-32 code unit, in
// either byte order.
func unmarkedUTF32(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	le := data[0] != 0 && data[1] == 0 && data[2] == 0 && data[3] == 0
	be := data[0] == 0 && data[1] == 0 && data[2] == 0 && data[3] != 0
	return le || be
}

// unmarkedUTF16 reports data whose first two characters are ASCII encoded as UTF-16 code units
// with a zero high byte, in either byte order. JSON forbids a raw NUL, so a UTF-8 document
// never matches.
func unmarkedUTF16(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	le := data[0] != 0 && data[1] == 0 && data[2] != 0 && data[3] == 0
	be := data[0] == 0 && data[1] != 0 && data[2] == 0 && data[3] != 0
	return le || be
}

// Empty reports body holding only JSON whitespace (RFC 8259 §2: space, tab, LF, CR). \v and \f
// are not JSON whitespace, so bytes.TrimSpace would wave through a file JSON rejects.
func Empty(body []byte) bool {
	return len(bytes.Trim(body, " \t\n\r")) == 0
}
