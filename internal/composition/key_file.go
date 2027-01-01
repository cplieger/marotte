package composition

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/marotte/internal/beat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// AdminCommand is the subcommand for what only the server's owner decides. It asks the marotte that runs.
const AdminCommand = "admin"

const (
	newKeyVerb   = "new-key"
	newKeyRoute  = "/key-file/new"
	newKeyBudget = 30 * time.Second
)

// keyLook is how often marotte looks for a key file that could not be used. A var for a test.
var keyLook = 10 * time.Second

// keyFile is the key file while marotte runs.
type keyFile struct {
	db *store.DB
	// changed has everybody read again what did not open.
	changed func(context.Context) error
	// seen has what is wrong with marotte looked at again, so a key that fits shows at once. nil does nothing.
	seen func(context.Context)
	// said is the fault that the log has.
	said string
	mu   sync.Mutex
	// done says that there is a key and that everybody has read with it.
	done bool
}

func newKeyFile(ctx context.Context, db *store.DB) *keyFile {
	k := &keyFile{db: db}
	_, err := db.Keys().Sealer(ctx)
	k.say(err)
	return k
}

// State counts what a new key leaves shut.
func (k *keyFile) State(ctx context.Context) (marotte.KeyFile, error) {
	keys := k.db.Keys()
	n, err := keys.Sealed(ctx)
	later := int64(0)
	if at := keys.Newer(); !at.IsZero() {
		later = at.UnixMilli()
	}
	return marotte.KeyFile{
		Fault: keys.Fault(), Path: keys.Path(), Reason: keys.Reason(), LaterKeyAt: later,
		KiroSignIns: n["kiro_sign_ins"], APIKeys: n["kiro_api_keys"], GitAccounts: n["forge_connections"], ToolSecrets: n["tool_secrets"], Browsers: n["push_devices"],
	}, err
}

// BeginAnew is a person's word that the last key is lost. It is done to its end also when the person leaves.
func (k *keyFile) BeginAnew(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), newKeyBudget)
	defer cancel()
	k.mu.Lock()
	defer k.mu.Unlock()
	err := k.db.Keys().BeginAnew(ctx)
	if err == nil {
		slog.Info("marotte goes on with a new key file: what was sealed with another one has to be entered again", "path", k.db.Keys().Path())
	}
	if err == nil || errors.Is(err, store.ErrKeyFits) {
		k.readAgain(ctx)
	}
	return err
}

// run looks for a key until ctx ends, so a file that was put back counts without a restart. The first look has everybody
// read once more, since one of them can have met a busy store at the start.
func (k *keyFile) run(ctx context.Context) {
	for every := time.NewTicker(keyLook); ; {
		select {
		case <-ctx.Done():
			every.Stop()
			return
		case <-every.C:
			k.look(ctx)
			beat.Turned(ctx)
		}
	}
}

func (k *keyFile) look(ctx context.Context) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.done {
		return
	}
	if _, err := k.db.Keys().Sealer(ctx); err != nil {
		k.say(err)
		return
	}
	k.readAgain(ctx)
}

// readAgain is done once everybody has read with the key, else the next look does it again. The caller holds mu.
func (k *keyFile) readAgain(ctx context.Context) {
	err := k.changed(ctx)
	k.done = err == nil
	k.say(err)
	if k.seen != nil {
		k.seen(ctx)
	}
}

// say logs err when it is not the one of before.
func (k *keyFile) say(err error) {
	now := ""
	if err != nil {
		now = err.Error()
	}
	switch {
	case now == k.said:
	case err != nil:
		slog.Error("saved sign-ins and secrets cannot be used, and none can be saved; marotte looks again every ten seconds", "error", err)
	default:
		slog.Info("saved sign-ins and secrets can be used again")
	}
	k.said = now
}

// registerNewKey serves the command on mux, which only the owner's socket may serve.
func (k *keyFile) registerNewKey(mux *http.ServeMux) {
	mux.HandleFunc("POST "+newKeyRoute, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := ownersock.Peer(r.Context()); !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if err := k.BeginAnew(r.Context()); err != nil {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, err.Error())
		}
	})
}

// RunAdmin runs the command and answers the exit code.
func RunAdmin(ctx context.Context, args []string, out, errs io.Writer) int {
	if len(args) != 1 || args[0] != newKeyVerb {
		_, _ = fmt.Fprintf(errs, "usage: marotte %s %s\n\n%s begins with a new key file, or goes on with the one that is there, when the right one is lost for good. "+
			"Each sign-in and secret has to be entered again then. When you still have the file, put it back instead.\n", AdminCommand, newKeyVerb, newKeyVerb)
		return 2
	}
	slog.SetLogLoggerLevel(slog.LevelWarn) // a person reads this
	ctx, cancel := context.WithTimeout(ctx, newKeyBudget)
	defer cancel()
	err := askNewKey(ctx, adminSocket(resolveBootPaths(envx.Source{}).configDir))
	if e, ok := errors.AsType[*ownersock.Error](err); ok && e.Code == ownersock.CodeUnavailable {
		err = errors.New("marotte does not run. Start it, it also starts without its key file")
	}
	if err != nil {
		_, _ = fmt.Fprintf(errs, "marotte has no new key: %v.\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(out, "marotte goes on with its key file. Enter again what does not open with it: the sign-in to Kiro or its API key, to each account at a git site and to each MCP server, and notifications in each browser.")
	return 0
}

func askNewKey(ctx context.Context, socket string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://marotte"+newKeyRoute, http.NoBody)
	if err != nil {
		return err
	}
	res, err := ownersock.Client(socket).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	text, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err != nil || len(text) == 0 {
		return fmt.Errorf("the marotte that runs answered %d", res.StatusCode)
	}
	return errors.New(string(text))
}
