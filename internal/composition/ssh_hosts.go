package composition

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/server"
	"github.com/cplieger/marotte/internal/sshhosts"
	"github.com/cplieger/marotte/internal/steering"
)

// wireSSHHosts mounts /api/ssh over the home directory's .ssh, the directory ssh itself reads. Without a usable
// home the routes stay unmounted.
func wireSSHHosts(appCtx context.Context, hub eventHub, steer *steering.Generator) server.Option {
	home, err := os.UserHomeDir()
	if err != nil {
		slog.Warn("ssh hosts disabled: no home directory", "error", err)
		return server.WithSSH(nil)
	}
	svc, err := newSSHHosts(appCtx, filepath.Join(home, ".ssh"), hub, steer)
	if err != nil {
		slog.Warn("ssh hosts disabled", "error", err)
		return server.WithSSH(nil)
	}
	return server.WithSSH(sshhosts.NewHTTPHandler(svc))
}

// newSSHHosts is the SSH hosts service on dir, whose aliases steer lists from now on, telling every tab and the
// steering file after each change.
func newSSHHosts(appCtx context.Context, dir string, hub eventHub, steer *steering.Generator) (*sshhosts.Service, error) {
	svc, err := sshhosts.New(sshhosts.Config{Dir: dir, OnChange: func(ctx context.Context) {
		hub.Broadcast(ctx, marotte.NewEvent(marotte.EventSSHHostsChanged, "", marotte.SSHHostsChangedPayload{}))
		regenerateSteering(appCtx, steer.Generate)
	}})
	if err != nil {
		return nil, err
	}
	steer.SetSSHSnapshot(func() steering.SSHSnapshot { return sshSnapshot(appCtx, svc) })
	// The boot render ran before this snapshot was wired.
	regenerateSteering(appCtx, steer.Generate)
	return svc, nil
}

// sshSnapshot is svc's aliases for the steering file; a directory it cannot open lists none.
func sshSnapshot(ctx context.Context, svc *sshhosts.Service) steering.SSHSnapshot {
	hosts, err := svc.Hosts(ctx)
	if err != nil {
		slog.Warn("ssh hosts: steering lists none", "error", err)
		return steering.SSHSnapshot{}
	}
	snap := steering.SSHSnapshot{Hosts: make([]steering.SSHHost, 0, len(hosts))}
	for i := range hosts {
		h := &hosts[i]
		snap.Hosts = append(snap.Hosts, steering.SSHHost{
			Alias: h.Alias, User: h.User, HostName: h.HostName, ProxyJump: h.ProxyJump, Note: h.Note,
			Port: h.Port, HandWritten: h.HandWritten,
		})
	}
	return snap
}
