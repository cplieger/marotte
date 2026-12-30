package composition

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/ownersock"
)

const (
	// adminSocketSetting names where marotte listens for its own user, outside every volume: it lives as long as the process.
	adminSocketSetting = "ADMIN_SOCKET"
	adminSocketDefault = "/run/marotte/admin.sock"
)

func adminSocket() string {
	if path := os.Getenv(adminSocketSetting); path != "" {
		return path
	}
	return adminSocketDefault
}

// serveAdmin serves mux to marotte's own user alone, and answers how it ends. Without the socket marotte runs on, and git
// over HTTPS asks for a password.
func serveAdmin(ctx context.Context, path string, mux *http.ServeMux) (stop func(context.Context) error) {
	ln, err := ownersock.Listen(ownersock.Config{Path: path, Logger: slog.Default()})
	if err != nil {
		slog.Error("git gets no sign-in for the accounts in Integrations: the socket its helper asks could not be made",
			"setting", adminSocketSetting, "path", path, "error", err)
		return func(context.Context) error { return nil }
	}
	srv := httpserver.New(httpserver.Chain(mux, httpserver.Recoverer()))
	srv.ConnContext = ownersock.ConnContext
	served := make(chan struct{})
	go func() {
		defer close(served)
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("the socket for marotte's own user ended", "error", err)
		}
	}()
	return func(ctx context.Context) error {
		err := srv.Shutdown(ctx)
		<-served
		return err
	}
}
