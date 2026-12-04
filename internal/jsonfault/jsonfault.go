// Package jsonfault words an encoding/json decode failure without the text it quotes, for a decode of operator or
// stored data whose refusal reaches a log line or a client response.
package jsonfault

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Reason is why err's decode failed, naming the byte offset of a syntax error or the field of a type mismatch.
// encoding/json's own text quotes the offending character or value, and a custom UnmarshalJSON (time.Time's) quotes
// the whole value, so neither is returned.
func Reason(err error) string {
	var syntax *json.SyntaxError
	var mistyped *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		return fmt.Sprintf("not valid JSON (at byte %d)", syntax.Offset)
	case errors.As(err, &mistyped) && mistyped.Field != "":
		return fmt.Sprintf("%q has the wrong type", mistyped.Field)
	case errors.As(err, &mistyped):
		return "a value has the wrong type"
	}
	return "a value is not in the form its field takes"
}
