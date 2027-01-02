package bridge_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/signin/kiro"
	"github.com/cplieger/marotte/internal/store"
)

const (
	// captureSignInEnv names the config folder of the marotte whose sign-in a capture answers kiro-cli's credential ask
	// from.
	captureSignInEnv = "MAROTTE_CAPTURE_SIGNIN"
	setupDB          = store.DirName + "/marotte.db"
	keyFile          = "keys/marotte.key"
	signInPrecheck   = 5 * time.Second
)

// signInWords are the record's keys whose values a capture carries as ordinary words, so it may hold them.
var signInWords = []string{"region", "provider"}

// captureBackend is marotte's kiro backend with renewal refused: marotte is the account's one refresher, and a
// second refresher of its rotating refresh token would invalidate marotte's. Validate hands every record the
// vault reads to note.
type captureBackend struct {
	*kiro.Backend
	note func(signin.Credential)
}

func (captureBackend) Refresh(context.Context, signin.Credential) (signin.Credential, error) {
	return signin.Credential{}, errors.New("the capture leaves renewal to marotte")
}

func (b captureBackend) Validate(c signin.Credential) error {
	if err := b.Backend.Validate(c); err != nil {
		return err
	}
	b.note(c)
	return nil
}

// captureSignIn answers kiro-cli's host callback through marotte's own vault, opened at each ask on a copy of what the
// running marotte has saved, so its renewals reach the capture and nothing is written in its folder. values are every
// record value it read, which no capture may hold.
type captureSignIn struct {
	values map[string]struct{}
	decl   signin.Declaration
	dir    string
	mu     sync.Mutex
}

// liveSignIn is the sign-in of the marotte MAROTTE_CAPTURE_SIGNIN names, checked to answer now. It skips when the
// variable is unset.
func liveSignIn(t *testing.T) *captureSignIn {
	t.Helper()
	dir := os.Getenv(captureSignInEnv)
	if dir == "" {
		t.Skip(captureSignInEnv + " names no config folder of a signed-in marotte to answer kiro-cli's credential ask from")
	}
	// An inherited KIRO_API_KEY outranks the host callback's answer inside KAS.
	if os.Getenv("KIRO_API_KEY") != "" {
		t.Fatal("KIRO_API_KEY is set, and it outranks the vault's answer inside KAS: unset it for the capture")
	}
	s, err := openCaptureSignIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), signInPrecheck)
	defer cancel()
	if _, rpcErr := s.answer(ctx); rpcErr != nil {
		t.Fatalf("the vault %s names refuses kiro-cli's credential ask: %s", captureSignInEnv, rpcErr.Message)
	}
	return s
}

func openCaptureSignIn(dir string) (*captureSignIn, error) {
	if _, err := os.Stat(filepath.Join(dir, setupDB)); err != nil || !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%s is %q, want the absolute path of marotte's config folder, which holds %s", captureSignInEnv, dir, setupDB)
	}
	return &captureSignIn{values: map[string]struct{}{}, decl: kiro.New().Declaration(), dir: dir}, nil
}

// withVault runs fn on a vault over the sign-ins as they are saved now.
func (s *captureSignIn) withVault(fn func(*signin.Vault)) (err error) {
	tmp, err := os.MkdirTemp("", "marotte-capture-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	lifetime, stop := context.WithCancel(context.Background())
	defer stop()
	db, err := s.copyInto(lifetime, tmp)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close(context.Background())) }()
	v := signin.Open(lifetime, db.Setup(), db.Keys(), captureBackend{Backend: kiro.New(), note: s.note})
	fn(v)
	stop()
	v.Wait()
	return nil
}

// copyInto makes a store in tmp with the sign-ins of the running marotte and its key. The store of marotte refuses a copy
// of a file in use, so the rows are read with SQLite alone.
func (s *captureSignIn) copyInto(ctx context.Context, tmp string) (*store.DB, error) {
	raw := filepath.Join(tmp, "raw.db")
	data, wal, err := s.savedFiles()
	if err == nil {
		err = errors.Join(os.WriteFile(raw, data, 0o600), os.WriteFile(raw+"-wal", wal, 0o600))
	}
	if err != nil {
		return nil, err
	}
	key, err := os.ReadFile(filepath.Join(s.dir, keyFile))
	if err != nil {
		return nil, err
	}
	from, err := sql.Open("sqlite", "file:"+raw)
	if err != nil {
		return nil, err
	}
	defer func() { _ = from.Close() }()
	var lapsed bool
	var credential sql.NullString
	err = from.QueryRowContext(ctx, `select lapsed, credential from kiro_sign_ins where backend = ?`, s.decl.Backend).Scan(&lapsed, &credential)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	db, err := store.Open(ctx, tmp, "capture", signin.Part)
	if err != nil {
		return nil, err
	}
	// After the store: a key with no store beside it says that one is gone.
	if err := errors.Join(os.Mkdir(filepath.Join(tmp, filepath.Dir(keyFile)), 0o700), os.WriteFile(filepath.Join(tmp, keyFile), key, 0o600)); err != nil {
		return nil, errors.Join(err, db.Close(context.Background()))
	}
	if err := db.Setup().Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `insert into kiro_sign_ins(backend, lapsed, credential) values(?, ?, ?)`, s.decl.Backend, lapsed, credential)
		return err
	}); err != nil {
		return nil, errors.Join(err, db.Close(context.Background()))
	}
	return db, nil
}

// savedFiles reads the file and the log beside it until neither changed in between: a save in the middle would leave a
// file and a log that do not belong together.
func (s *captureSignIn) savedFiles() (data, wal []byte, err error) {
	path := filepath.Join(s.dir, setupDB)
	for range 20 {
		again, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		log, err := os.ReadFile(path + "-wal")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
		if data != nil && bytes.Equal(again, data) && bytes.Equal(log, wal) {
			return data, wal, nil
		}
		data, wal = again, log
	}
	return nil, nil, fmt.Errorf("%s changed at every look", setupDB)
}

// answer is the vault's answer to one host callback, as marotte answers it.
func (s *captureSignIn) answer(ctx context.Context) (result json.RawMessage, rpcErr *marotte.RPCError) {
	if err := s.withVault(func(v *signin.Vault) {
		rep := v.Answer(ctx, v.Admit(s.decl.Backend))
		result, rpcErr = rep.Result, rep.Err
	}); err != nil {
		return nil, &marotte.RPCError{Code: -32603, Message: err.Error()}
	}
	return result, rpcErr
}

// read reads the saved record into values without answering.
func (s *captureSignIn) read() error { return s.withVault(func(*signin.Vault) {}) }

func (s *captureSignIn) note(c signin.Credential) {
	var record any
	_ = json.Unmarshal(c.Data, &record)
	s.mu.Lock()
	defer s.mu.Unlock()
	addSignInValues(record, s.values)
}

func addSignInValues(v any, into map[string]struct{}) {
	switch t := v.(type) {
	case string:
		if t != "" {
			into[t] = struct{}{}
		}
	case map[string]any:
		for key, child := range t {
			if !slices.Contains(signInWords, key) {
				addSignInValues(child, into)
			}
		}
	case []any:
		for _, child := range t {
			addSignInValues(child, into)
		}
	}
}

// heldValues is every record value read so far.
func (s *captureSignIn) heldValues() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]byte, 0, len(s.values))
	for v := range s.values {
		out = append(out, []byte(v))
	}
	slices.SortFunc(out, bytes.Compare)
	return out
}

// refuseSignInValues errors when b holds one of values, raw or JSON-escaped. The error names the value's length
// and offset only: the value is a credential.
func refuseSignInValues(b []byte, values [][]byte) error {
	for _, v := range values {
		quoted, _ := json.Marshal(string(v))
		for _, form := range [][]byte{v, quoted[1 : len(quoted)-1]} {
			if i := bytes.Index(b, form); i >= 0 {
				return fmt.Errorf("holds a %d-byte sign-in value at byte %d", len(v), i)
			}
		}
	}
	return nil
}

// answerEngineRequest answers the host callback from the vault and refuses every other request no session lane
// claimed, so none wedges KAS. KAS's credential ask names no session, so it reaches the engine lane only.
func (c *capture) answerEngineRequest(e *bridge.Engine, msg *marotte.RPCResponse) {
	if msg.ID == nil || msg.Method == "" {
		return
	}
	if msg.Method != c.env.signIn.decl.HostCallback {
		c.t.Logf("engine-lane request %s refused", msg.Method)
		_ = e.Respond(context.Background(), *msg.ID, nil, &marotte.RPCError{Code: -32601, Message: "method not found"})
		return
	}
	result, rpcErr := c.env.signIn.answer(c.t.Context())
	var err error
	if rpcErr != nil {
		c.t.Logf("the vault refused %s: %s", msg.Method, rpcErr.Message)
		err = rpcErr
	}
	if wErr := e.Respond(context.Background(), *msg.ID, result, err); wErr != nil {
		c.t.Logf("answer %s: %v", msg.Method, wErr)
	}
}
