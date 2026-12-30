package composition

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/ownersock"
)

// adminSocketSetting moves the socket marotte listens on for its own user, for a config folder that can hold none.
const adminSocketSetting = "ADMIN_SOCKET"

func adminSocket(configDir string) string {
	return cmp.Or(os.Getenv(adminSocketSetting), filepath.Join(configDir, "admin", "admin.sock"))
}

// serveAdmin serves mux to marotte's own user alone, and answers how it ends. Without the socket marotte runs on, and git
// over HTTPS asks for a password.
func serveAdmin(path string, mux *http.ServeMux) (stop func(context.Context) error) {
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
		if err != nil {
			_ = srv.Close() // ends what still asks, since the store closes next
		}
		<-served
		return err
	}
}
