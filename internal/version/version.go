// Package version holds the build's version.
package version

import (
	"cmp"
	"os"
)

// Command is the subcommand that prints Build and ends.
const Command = "version"

// stamped is the release tag the image build links in with `-ldflags "-X <module path>/internal/version.stamped=<tag>"`.
// The linker silently discards a path that matches no package, which leaves "dev".
var stamped = "dev"

// Build is the release this program is, "dev" for a plain go build. BUILD_VERSION comes first: an image that is built
// and tested before it has a number gets it as an environment variable when it is published.
var Build = take("BUILD_VERSION")

// take reads the variable and removes it, so that no agent or shell marotte starts inherits it: a program built and run
// there can read the same name and would call itself marotte's version.
func take(name string) string {
	v := cmp.Or(os.Getenv(name), stamped)
	_ = os.Unsetenv(name)
	return v
}
