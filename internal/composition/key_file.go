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
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/push"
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
	// said is the fault that the log has.
	said string
	mu   sync.Mutex
	// done says that there is a key and that everybody has read with it.
	done bool
}

func newKeyFile(ctx context.Context, db *store.DB) *keyFile {
	k := &keyFile{db: db}
	_, err := db.Keys().Sealer(ctx)
	k.done = err == nil
	k.say(err)
	return k
}

func (k *keyFile) Fault() marotte.KeyFault { return k.db.Keys().Fault() }

// State counts what a new key leaves shut.
func (k *keyFile) State(ctx context.Context) (marotte.KeyFile, error) {
	keys := k.db.Keys()
	n, err := keys.Sealed(ctx)
	return marotte.KeyFile{
		Fault: keys.Fault(), Path: keys.Path(), Reason: keys.Reason(),
		KiroSignIns: n["kiro_sign_ins"], GitAccounts: n["forge_connections"], ToolSecrets: n["tool_secrets"], Browsers: n["push_devices"],
	}, err
}

// BeginAnew is a person's word that the key from before is lost. It is done to its end also when the person leaves.
func (k *keyFile) BeginAnew(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), newKeyBudget)
	defer cancel()
	k.mu.Lock()
	defer k.mu.Unlock()
	err := beginNewKey(ctx, k.db)
	if err == nil || errors.Is(err, store.ErrKeyFits) {
		k.readAgain(ctx)
	}
	return err
}

// run looks for a key until ctx ends, so a file that was put back counts without a restart.
func (k *keyFile) run(ctx context.Context) {
	for every := time.NewTicker(keyLook); ; {
		select {
		case <-ctx.Done():
			every.Stop()
			return
		case <-every.C:
			k.look(ctx)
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

// beginNewKey makes the new key. What was sealed stays, but the key pair for notifications with its devices goes, since
// marotte can never send to them without it.
func beginNewKey(ctx context.Context, db *store.DB) error {
	seal, err := db.Keys().BeginAnew(ctx)
	fits := errors.Is(err, store.ErrKeyFits)
	if fits { // a try before this one may have ended ahead of the next step
		seal, err = db.Keys().Sealer(ctx)
	}
	if err != nil {
		return err
	}
	if err := push.Forget(ctx, db.Setup(), seal); err != nil {
		return fmt.Errorf("the new key counts, but the key for notifications of before could not be deleted (%w). Do the same again", err)
	}
	if fits {
		return store.ErrKeyFits
	}
	slog.Info("marotte began with a new key file: each sign-in and secret has to be entered again", "path", db.Keys().Path())
	return nil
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
		_, _ = fmt.Fprintf(errs, "usage: marotte %s %s\n\n%s begins with a new key file when the one of before is lost for good. "+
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
	_, _ = fmt.Fprintln(out, "marotte has a new key. Sign in again to Kiro, each account at a git site and each MCP server, and turn notifications on again in each browser.")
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
