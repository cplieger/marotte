package composition

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/server"
	"github.com/cplieger/marotte/internal/sshhosts"
	"github.com/cplieger/marotte/internal/steering"
)

// openSSHDir is the directory ssh reads for this uid, opened and locked, or the reason, logged, why there is none; it
// is the only source of the SSH directory.
func openSSHDir(ctx context.Context, home string, uid int, runner sshhosts.Runner, seams sshhosts.DirSeams) (*sshhosts.Dir, error) {
	dir, err := sshhosts.OpenDir(ctx, runner, home, uid, seams)
	if err != nil {
		slog.Warn("ssh hosts disabled", "reason", err.Error())
	}
	return dir, err
}

// sshProtected is what the file browser must never show for SSH: the SSH directory (home's .ssh when the gate
// failed, so a disabled service still hides the keys), its private directory and marotte's cache, and the whole of
// home unless a browse root lies inside it, when only home's credential paths are.
func sshProtected(home string, dir *sshhosts.Dir, browseRoots []filebrowse.Root) (dirs, files []string) {
	ssh := filepath.Join(home, ".ssh")
	if dir != nil {
		ssh = dir.Path
	}
	dirs = []string{ssh, filepath.Join(ssh, ".marotte"), filepath.Join(home, ".cache", "marotte")}
	var inside string
	for _, r := range browseRoots {
		if pathinside.Root(home).Contains(filepath.Clean(r.Dir)) {
			inside = r.Label
			break
		}
	}
	if inside == "" {
		return append(dirs, home), nil
	}
	slog.Info("browse root inside HOME; protecting its credential paths only", "home", home, "browse_root", inside)
	for _, d := range []string{".ssh", ".aws", ".config", kiroDirName, ".local", ".docker"} {
		dirs = append(dirs, filepath.Join(home, d))
	}
	return dirs, []string{filepath.Join(home, ".gitconfig"), filepath.Join(home, ".git-credentials")}
}

// wireSSHHosts mounts /api/ssh over dir and returns the service for Shutdown to close; with no dir the routes answer
// off, why there is none, and the service is nil.
func wireSSHHosts(appCtx context.Context, dir *sshhosts.Dir, off error, runner sshhosts.Runner, hub eventHub, steer *steering.Generator) (server.Option, *sshhosts.Service) {
	if dir == nil {
		return server.WithSSH(sshhosts.Off{Err: off}), nil
	}
	svc, err := newSSHHosts(appCtx, dir, runner, hub, steer)
	if err != nil {
		slog.Warn("ssh hosts disabled", "error", err)
		return server.WithSSH(sshhosts.Off{Err: err}), nil
	}
	return server.WithSSH(sshhosts.NewHTTPHandler(svc)), svc
}

// newSSHHosts is the SSH hosts service on dir, whose aliases steer lists from now on, telling every tab and the
// steering file after each change.
func newSSHHosts(appCtx context.Context, dir *sshhosts.Dir, runner sshhosts.Runner, hub eventHub, steer *steering.Generator) (*sshhosts.Service, error) {
	svc, err := sshhosts.New(&sshhosts.Config{Dir: dir, Runner: runner, OnChange: func(ctx context.Context) {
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
