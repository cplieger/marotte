// Package buildstamp is the client bundle's build identity, written by cmd/bundle beside the bundle
// it names and read by the server from the tree it embeds, so a page can tell it is talking to a
// process of another build.
package buildstamp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
)

// Name is the file's path relative to the served static tree.
const Name = "build.json"

type manifest struct {
	Build string `json:"build"`
}

var stampRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// Encode renders the file for stamp, which must be 16 lowercase hex characters.
func Encode(stamp string) ([]byte, error) {
	if !stampRE.MatchString(stamp) {
		return nil, fmt.Errorf("build stamp %q is not 16 lowercase hex characters", stamp)
	}
	return json.Marshal(manifest{Build: stamp})
}

// Read answers the stamp in fsys's Name, or "" when the tree holds no bundle (a cold clone's
// go test, a go run before cmd/bundle). A file that is present but malformed is an error.
func Read(fsys fs.FS) (string, error) {
	data, err := fs.ReadFile(fsys, Name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", Name, err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return "", fmt.Errorf("decode %s: %w", Name, err)
	}
	if !stampRE.MatchString(m.Build) {
		return "", fmt.Errorf("%s names build %q, want 16 lowercase hex characters", Name, m.Build)
	}
	return m.Build, nil
}
