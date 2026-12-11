package bridge_test

import (
	"bytes"
	"context"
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

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/filemode"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/signin/kiro"
)

const (
	// captureSignInEnv names the marotte sign-in vault file a capture answers kiro-cli's credential ask from.
	captureSignInEnv = "MAROTTE_CAPTURE_SIGNIN"
	signInFile       = "signin.json"
	signInPrecheck   = 5 * time.Second
)

// signInWords are the record's keys whose values a capture carries as ordinary words, so it may hold them.
var signInWords = []string{"region", "provider"}

var errVaultReadOnly = errors.New("the capture opens the sign-in vault read-only")

// readOnlyDisk refuses every write, so no vault the capture opens can change the file the running marotte owns.
type readOnlyDisk struct{ filemode.Disk }

func (readOnlyDisk) Remove(string) error  { return errVaultReadOnly }
func (readOnlyDisk) SyncDir(string) error { return errVaultReadOnly }

func (readOnlyDisk) Stage(context.Context, string) (filemode.Staged, error) {
	return nil, errVaultReadOnly
}

// OpenNoFollow refuses a chmod on the handle too: the vault's read narrows a wider-than-private file to 0600 on it.
func (d readOnlyDisk) OpenNoFollow(path string) (filemode.Handle, error) {
	h, err := d.Disk.OpenNoFollow(path)
	if err != nil {
		return nil, err
	}
	return readOnlyHandle{h}, nil
}

type readOnlyHandle struct{ filemode.Handle }

func (readOnlyHandle) Chmod(fs.FileMode) error { return errVaultReadOnly }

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

// captureSignIn answers kiro-cli's host callback through marotte's own vault, opened on the file at each ask so the
// renewals the running marotte saves reach the capture. values are every record value it read, which no capture
// may hold.
type captureSignIn struct {
	values map[string]struct{}
	decl   signin.Declaration
	dir    string
	mu     sync.Mutex
}

// liveSignIn is the vault MAROTTE_CAPTURE_SIGNIN names, checked to answer now. It skips when the variable is unset.
func liveSignIn(t *testing.T) *captureSignIn {
	t.Helper()
	path := os.Getenv(captureSignInEnv)
	if path == "" {
		t.Skip(captureSignInEnv + " names no marotte sign-in vault (" + signInFile + ") to answer kiro-cli's credential ask from")
	}
	// An inherited KIRO_API_KEY outranks the host callback's answer inside KAS.
	if os.Getenv("KIRO_API_KEY") != "" {
		t.Fatal("KIRO_API_KEY is set, and it outranks the vault's answer inside KAS: unset it for the capture")
	}
	s, err := openCaptureSignIn(path)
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

func openCaptureSignIn(path string) (*captureSignIn, error) {
	if !filepath.IsAbs(path) || filepath.Base(path) != signInFile {
		return nil, fmt.Errorf("%s is %q, want the absolute path of marotte's %s", captureSignInEnv, path, signInFile)
	}
	return &captureSignIn{values: map[string]struct{}{}, decl: kiro.New().Declaration(), dir: filepath.Dir(path)}, nil
}

// open opens the vault on the file under lifetime.
func (s *captureSignIn) open(lifetime context.Context) *signin.Vault {
	return signin.Open(lifetime, s.dir, readOnlyDisk{filemode.OS()}, captureBackend{Backend: kiro.New(), note: s.note})
}

// answer is the vault's answer to one host callback, as marotte answers it.
func (s *captureSignIn) answer(ctx context.Context) (json.RawMessage, *marotte.RPCError) {
	lifetime, stop := context.WithCancel(context.Background())
	v := s.open(lifetime)
	rep := v.Answer(ctx, v.Admit(s.decl.Backend))
	stop()
	v.Wait()
	return rep.Result, rep.Err
}

// read reads the file's record into values without answering.
func (s *captureSignIn) read() {
	lifetime, stop := context.WithCancel(context.Background())
	v := s.open(lifetime)
	stop()
	v.Wait()
}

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
