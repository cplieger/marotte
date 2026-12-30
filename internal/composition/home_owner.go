package composition

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/cplieger/go/core/filesafe"
)

const (
	// installFile holds this installation's id, in the config folder.
	installFile = "marotte-install"
	// ownerFile names the installation a Kiro home belongs to, in the home.
	ownerFile = "marotte-owner"
)

// removesIn reports whether marotte may delete old workflows and sessions of kiroHome: this process holds the home
// alone and the home is this installation's. A new config folder beside an old home names none of the home's chats, so
// a marotte on it would take every session of them for an orphan. A home with no owner becomes this one's.
func removesIn(ctx context.Context, roots *heldRoots, configDir, kiroHome string) bool {
	if _, held := roots.fullyHeldKiroHome(); !held {
		slog.Warn("retention: the Kiro home could not be locked, so another marotte may use it and nothing in it is removed by age")
		return false
	}
	install, err := readOrMake(ctx, filepath.Join(configDir, installFile), newInstallID())
	if err == nil {
		var owner []byte
		want := fmt.Appendf(nil, `{"v":1,"install":%q}`, install)
		owner, err = readOrMake(ctx, filepath.Join(kiroHome, ownerFile), want)
		if err == nil && !bytes.Equal(owner, want) {
			slog.Warn("retention: this Kiro home belongs to another marotte installation, so nothing in it is removed by age",
				"hint", "delete the file marotte-owner in the Kiro home to give it to this one")
			return false
		}
	}
	if err != nil {
		slog.Warn("retention: whose Kiro home this is could not be read, so nothing in it is removed by age", "error", err)
		return false
	}
	return true
}

func newInstallID() []byte {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return []byte(hex.EncodeToString(raw))
}

// readOrMake answers the file at path, written with body first when there is none.
func readOrMake(ctx context.Context, path string, body []byte) ([]byte, error) {
	got, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		_, err = filesafe.WriteFile(ctx, path, body, filesafe.WithMode(0o600))
		return body, err
	}
	return got, err
}
