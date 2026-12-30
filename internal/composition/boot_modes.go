package composition

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cplieger/marotte/internal/pathless"
)

// claimFolders claims the folders this instance writes into. Who else can write to them is the operator's own affair: the
// tools engine and the install of kiro-cli name them in the log. ~/.ssh alone gets its mode, since ssh refuses a wider one,
// and only once the claim holds, so a live instance's folder is left alone.
func claimFolders(cfg *Config) (*heldRoots, error) {
	roots, err := claimRoots(ownedRoots(cfg))
	if err != nil {
		return nil, err
	}
	if home, err := os.UserHomeDir(); err == nil {
		closeSSHDir(filepath.Join(home, ".ssh"))
	}
	return roots, nil
}

// closeSSHDir sets dir to 0700 where it is another. A link is left alone.
func closeSSHDir(dir string) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var old fs.FileMode
	if err == nil {
		defer func() { _ = f.Close() }()
		var info fs.FileInfo
		if info, err = f.Stat(); err == nil {
			if old = info.Mode().Perm(); old == 0o700 {
				return
			}
			err = f.Chmod(0o700)
		}
	}
	if err != nil {
		slog.Warn("the mode of ~/.ssh could not be set, and ssh refuses keys others can read", "error", pathless.Cause(err))
		return
	}
	slog.Warn("~/.ssh could be entered by others, which ssh refuses; it is closed now", "mode", fmt.Sprintf("%04o", uint32(old)))
}
