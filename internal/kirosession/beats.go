package kirosession

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	beatEvery = 30 * time.Second
	// beatDeadAfter is four missed renewals and slack.
	beatDeadAfter  = 135 * time.Second
	beatStaleAfter = 24 * time.Hour
)

// startNanos is the wall clock read once at process start; it tells this process's beat from one an earlier
// process with the same pid and host left behind.
var startNanos = time.Now().UnixNano()

type ownBeat struct {
	dir *Dir
	s   *Staged
}

// beatSeen is a foreign beat's identity when the watch last saw it change, and the boottime of that sighting.
type beatSeen struct {
	dev, ino uint64
	mtime    int64
	since    time.Duration
}

// Beats is this process's beat in each root's marotte-beats folder and the watch over every other beat there.
// Foreign beats are judged by change on CLOCK_BOOTTIME, never by pid: in a container marotte's pid and hostname
// repeat across restarts, so a pid test would call a beat an unclean stop left live forever.
type Beats struct {
	watch   map[string]beatSeen
	name    string
	own     []ownBeat
	mu      sync.Mutex
	renewed time.Duration
}

func beatName(install string) string {
	host := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' {
			return r
		}
		return '_'
	}, hostID())
	if host == "" || strings.Trim(host, ".") == "" {
		host = "host"
	}
	return fmt.Sprintf("%s-%s-%d-%d%s", install, host, os.Getpid(), startNanos, beatSuffix)
}

// startBeats creates this process's beat in each root's marotte-beats folder, keeping each descriptor to renew.
func startBeats(install string, roots ...*Dir) (*Beats, error) {
	b := &Beats{name: beatName(install), watch: map[string]beatSeen{}}
	for _, root := range roots {
		if err := mkdirDurable(root, beatsDirName); err != nil {
			b.close()
			return nil, err
		}
		dir, err := openDirAt(root, beatsDirName)
		if err != nil {
			b.close()
			return nil, err
		}
		s, err := stage(dir, b.name, nil)
		if err != nil {
			dir.close()
			b.close()
			return nil, err
		}
		b.own = append(b.own, ownBeat{dir: dir, s: s})
	}
	b.renewed = bootNow()
	return b, nil
}

// Run renews the beats every beatEvery until ctx ends, and answers nil then.
func (b *Beats) Run(ctx context.Context) error {
	tick := time.NewTicker(beatEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if err := b.renew(); err != nil {
				slog.Warn("run retention: could not renew this marotte's beat", "error", err)
			}
		}
	}
}

// RenewIfStale renews the beats when the last renewal is more than beatEvery old on CLOCK_BOOTTIME, so a process
// frozen by SIGSTOP or docker pause beats again before a write it acknowledges. An error refuses that write.
func (b *Beats) RenewIfStale() error {
	b.mu.Lock()
	stale := bootNow()-b.renewed > beatEvery
	b.mu.Unlock()
	if !stale {
		return nil
	}
	return b.renew()
}

func (b *Beats) renew() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	errs := make([]error, 0, len(b.own))
	for i := range b.own {
		errs = append(errs, b.renewOne(&b.own[i]))
	}
	err := errors.Join(errs...)
	if err == nil {
		b.renewed = bootNow()
	}
	return err
}

// renewOne touches the beat, re-creating it when its name no longer holds the kept file.
func (b *Beats) renewOne(o *ownBeat) error {
	err := o.s.renew(o.dir, b.name)
	if !errors.Is(err, ErrLost) {
		return err
	}
	if uerr := unlinkPrivate(o.dir, b.name); uerr != nil && !errors.Is(uerr, unix.ENOENT) {
		return uerr
	}
	s, err := stage(o.dir, b.name, nil)
	if err != nil {
		return err
	}
	o.s.close()
	o.s = s
	return nil
}

// close unlinks this process's beats; a clean exit leaves none behind.
func (b *Beats) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, o := range b.own {
		if err := unlinkPrivate(o.dir, b.name); err != nil && !errors.Is(err, unix.ENOENT) {
			slog.Warn("run retention: could not remove this marotte's beat", "path", o.dir.path+"/"+b.name, "error", err)
		}
		o.s.close()
		o.dir.close()
	}
	b.own = nil
}

// foreign answers a *NotExclusiveError while any other beat is live: changed, or first seen, less than
// beatDeadAfter ago on CLOCK_BOOTTIME.
func (b *Beats) foreign(a *Authority) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := bootNow()
	seen := make(map[string]beatSeen, len(b.watch))
	var live *NotExclusiveError
	for _, o := range b.own {
		if err := b.watchDir(a, o.dir, now, seen, &live); err != nil {
			return err
		}
	}
	b.watch = seen
	if live != nil {
		return live
	}
	return nil
}

// watchDir watches every foreign beat in dir, keeping in live the one that stays live the shortest.
func (b *Beats) watchDir(a *Authority, dir *Dir, now time.Duration, seen map[string]beatSeen, live **NotExclusiveError) error {
	names, err := listNames(dir)
	if err != nil {
		return &NotExclusiveError{Reason: reasonLiveBeat, Root: dir.path, Err: err}
	}
	for _, name := range names {
		if name == b.name || !strings.HasSuffix(name, beatSuffix) {
			continue
		}
		left, err := b.watchOne(a, dir, name, now, seen)
		if err != nil {
			return err
		}
		if left > 0 && (*live == nil || left < (*live).RetryIn) {
			*live = &NotExclusiveError{Reason: reasonLiveBeat, Root: dir.path + "/" + name, RetryIn: left}
		}
	}
	return nil
}

// watchOne records dir/name's sighting in seen and answers how long the beat stays live, zero once dead. A
// claimed process unlinks a dead beat whose mtime is beatStaleAfter behind the wall.
func (b *Beats) watchOne(a *Authority, dir *Dir, name string, now time.Duration, seen map[string]beatSeen) (time.Duration, error) {
	key := dir.path + "/" + name
	var st unix.Stat_t
	err := unix.Fstatat(dir.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return 0, nil
	}
	if err != nil {
		return 0, &NotExclusiveError{Reason: reasonLiveBeat, Root: key, Err: err}
	}
	cur := beatSeen{dev: uint64(st.Dev), ino: st.Ino, mtime: st.Mtim.Nano(), since: now} //nolint:unconvert // Stat_t.Dev's width differs between architectures.
	if prev, ok := b.watch[key]; ok && prev.dev == cur.dev && prev.ino == cur.ino && prev.mtime == cur.mtime {
		cur.since = prev.since
	}
	if left := cur.since + beatDeadAfter - now; left > 0 {
		seen[key] = cur
		a.warnOnce("beat:"+key, "run retention: another marotte is running on this config folder or kiro-cli home; removing nothing while it runs",
			"beat", key)
		return left, nil
	}
	if a.claimed && wallNow().Sub(time.Unix(0, cur.mtime)) > beatStaleAfter {
		if uerr := unlinkPrivate(dir, name); uerr != nil && !errors.Is(uerr, unix.ENOENT) {
			slog.Warn("run retention: could not remove a dead marotte beat", "path", key, "error", uerr)
		}
		return 0, nil
	}
	seen[key] = cur
	return 0, nil
}
