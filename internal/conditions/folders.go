package conditions

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/go/health/v2"
)

// Folder is one that marotte writes in. Its ID is a fixed name.
type Folder struct{ ID, Path string }

// Folders looks at folders, and tells one below another that takes nothing no second time, so the outer one comes first.
func Folders(folders ...Folder) Look {
	since := map[string]time.Time{}
	return func(context.Context) (wrong []health.Condition, unasked []string, why error) {
		var said []string
		for _, f := range folders {
			if slices.ContainsFunc(said, func(dir string) bool { return strings.HasPrefix(f.Path+"/", dir+"/") }) || !refuses(f.Path) {
				delete(since, f.ID)
				continue
			}
			said = append(said, f.Path)
			if since[f.ID].IsZero() {
				since[f.ID] = time.Now()
			}
			wrong = append(wrong, health.Condition{
				Code: FolderRefuses, ID: f.ID, Level: health.LevelProblem, Since: whole(since[f.ID]), Unhealthy: true,
			})
		}
		return wrong, nil, nil
	}
}

func whole(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

const (
	mayEnter = 1
	mayWrite = 2
)

// refuses says that dir is mounted and takes nothing. What is mounted lies on another disk than "/", which for a folder
// that is not there its nearest one above tells. A path nobody mounted is no fault of a disk.
func refuses(dir string) bool {
	var root, at syscall.Stat_t
	if syscall.Stat("/", &root) != nil {
		return false
	}
	for {
		err := syscall.Stat(dir, &at)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ESTALE) || errors.Is(err, syscall.ENOTCONN) {
			return true // a disk that is broken or a share that is gone
		}
		if dir == "/" || !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.ENOTDIR) {
			return false
		}
		dir = filepath.Dir(dir)
	}
	if at.Dev == root.Dev {
		return false
	}
	if syscall.Access(dir, mayEnter|mayWrite) != nil {
		return true
	}
	var disk syscall.Statfs_t
	return syscall.Statfs(dir, &disk) == nil && disk.Blocks > 0 && disk.Bavail == 0
}
