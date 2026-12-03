package server

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/filewatch"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/workspace"
)

// kiroSettingsExpiry is how long the settings document is trusted while no watch is live: the
// ask core's askRequery interval, so a TUI edit shows within a minute. A test shortens it.
var kiroSettingsExpiry = 60 * time.Second

// kiroSettingsCache holds the last `settings list` document. The zero value is an empty,
// unwatched cache.
type kiroSettingsCache struct {
	filledAt time.Time
	// listed is the kept document, nil when none is kept. Readers share it and never write it.
	listed map[string]string
	fill   *settingsFill
	// gen counts invalidations, so a fill that began before one is answered but not kept.
	gen     uint64
	mu      sync.Mutex
	watched bool
}

// settingsFill is one `settings list` spawn every reader arriving while it runs waits on.
type settingsFill struct {
	done   chan struct{}
	listed map[string]string
}

// cachedKiroSettings answers the settings document, nil when kiro-cli could not list it. The
// spawn outlives a reader that leaves, since other readers may share it.
func (s *Server) cachedKiroSettings(ctx context.Context) map[string]string {
	c := &s.kiroSettings
	c.mu.Lock()
	if c.listed != nil && (c.watched || time.Since(c.filledAt) < kiroSettingsExpiry) {
		listed := c.listed
		c.mu.Unlock()
		return listed
	}
	f := c.fill
	if f == nil {
		f = &settingsFill{done: make(chan struct{})}
		c.fill = f
		go s.fillKiroSettings(context.WithoutCancel(ctx), f, c.gen)
	}
	c.mu.Unlock()
	select {
	case <-f.done:
		return f.listed
	case <-ctx.Done():
		return nil
	}
}

func (s *Server) fillKiroSettings(ctx context.Context, f *settingsFill, gen uint64) {
	ctx, cancel := context.WithTimeout(ctx, s.cliTimeouts.Settings)
	listed := s.readKiroSettingsList(ctx)
	cancel()
	c := &s.kiroSettings
	c.mu.Lock()
	f.listed = listed
	if c.fill == f {
		c.fill = nil
	}
	if listed != nil && c.gen == gen {
		c.listed, c.filledAt = listed, time.Now()
	}
	c.mu.Unlock()
	close(f.done)
}

// refreshKiroSettings lists afresh, ignoring a kept document, and keeps the answer for later
// reads: a check that writes on what it reads (the seed, a lock) must not act on a document
// the 60 s expiry still trusts.
func (s *Server) refreshKiroSettings(ctx context.Context) map[string]string {
	s.invalidateKiroSettings()
	return s.cachedKiroSettings(ctx)
}

// invalidateKiroSettings drops the kept document, so the next read lists again.
func (s *Server) invalidateKiroSettings() {
	c := &s.kiroSettings
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.listed, c.fill = nil, nil
}

func (s *Server) setKiroSettingsWatched(live bool) {
	c := &s.kiroSettings
	c.mu.Lock()
	c.watched = live
	c.mu.Unlock()
	// A change made before the watch was added, or while it was blind, raised no event.
	if live {
		s.kiroSettingsChanged()
	}
}

// kiroSettingsChanged drops the kept document and tells every tab to reread the effective settings
// (settings_updated), which carry kiro-cli's model and effort defaults.
func (s *Server) kiroSettingsChanged() {
	s.invalidateKiroSettings()
	if s.agent != nil {
		settings.Announce(context.Background(), s.configDir, s.agent.Broadcast)
	}
}

// WatchKiroSettings drops the settings cache and announces the change whenever kiro-cli's global or
// workspace cli.json changes, and trusts the cache with no expiry while the watch is live. stop ends the watch, waiting
// for a report in flight, and is idempotent. An error leaves the cache on its expiry.
func (s *Server) WatchKiroSettings() (stop func(), err error) {
	home, err := workspace.KiroHomeDir()
	if err != nil {
		return nil, err
	}
	targets := []filewatch.Target{{File: filepath.Join(home, "settings", "cli.json"), Root: home}}
	if filepath.IsAbs(s.workDir) {
		targets = append(targets, filewatch.Target{
			File: filepath.Join(s.workDir, ".kiro", "settings", "cli.json"),
			Root: s.workDir,
		})
	}
	w, err := filewatch.Start(targets,
		func(file string) {
			slog.Debug("kiro-cli settings changed on disk", "file", file)
			s.kiroSettingsChanged()
		},
		func(live bool) {
			if !live {
				slog.Warn("kiro-cli settings watch is blind; settings re-read every minute",
					"expiry", kiroSettingsExpiry)
			}
			s.setKiroSettingsWatched(live)
		})
	if err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		w.Close()
		s.setKiroSettingsWatched(false)
	}), nil
}
