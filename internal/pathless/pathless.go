// Package pathless words a filesystem error without the path it embeds, for an error about an
// operator's path that must not echo it into a log line or a client response.
package pathless

import (
	"errors"
	"fmt"
	"io/fs"
)

// Cause is err without the path a *fs.PathError embeds: its op and cause, still unwrapping to the
// cause. Any other error is returned unchanged.
func Cause(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Errorf("%s: %w", pe.Op, pe.Err)
	}
	return err
}
