package forges

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/sealed/v2"
)

const (
	// credentialStoreDir is the library's credential store under the config
	// directory. The directory is the library's custody; nothing else writes in it.
	credentialStoreDir = "forge-store"
	// credentialKeyDir holds the key every stored secret is sealed under, alone
	// in its directory as sealed requires.
	credentialKeyDir  = "forge-key"
	credentialKeyFile = "forge-store.key"
	// sealedStoreFile is the file creds.FileStore documents writing in its
	// directory; its presence means records sealed under some key exist.
	sealedStoreFile = "credentials.sealed.json"
	// keyOpenWait bounds the wait for a key file lease an exiting instance
	// still holds during a restart; a longer hold degrades and the keeper retries.
	keyOpenWait = 5 * time.Second
)

// credentialStore is the store, the key file whose Sealer it seals under and
// the Connectors over it.
type credentialStore struct {
	store      *creds.FileStore
	keys       *sealed.KeyFile
	connectors *connectors
	// oldRecordFile is where the earlier store kept its credentials.json.
	oldRecordFile string
}

// close ends the Connectors' device sign-ins, then closes the store, then the
// key file its Sealer reads.
func (c *credentialStore) close() error {
	if c.connectors != nil {
		c.connectors.close()
	}
	return errors.Join(c.store.Close(), c.keys.Close())
}

// openCredentialStore opens the key file and the store under configDir,
// creating the key only where the store holds no sealed record. A store that
// cannot be opened is not a boot failure: it answers nil and the reason every
// connection row carries until it is repaired. It logs nothing; the caller
// logs the reason once per distinct value.
func openCredentialStore(ctx context.Context, configDir string) (cs *credentialStore, degraded string) {
	base, err := filepath.Abs(configDir)
	if err != nil {
		return nil, fmt.Sprintf("the forge credential store under %s cannot be used (%v)", configDir, err)
	}
	dir := filepath.Join(base, credentialStoreDir)
	keyPath := filepath.Join(base, credentialKeyDir, credentialKeyFile)
	ctx, cancel := context.WithTimeout(ctx, keyOpenWait)
	defer cancel()
	keys, err := sealed.OpenKeyFile(ctx, keyPath)
	if err != nil {
		return nil, keyOpenReason(keyPath, err)
	}
	if keys.Sealer().KeyIDs().Current == "" {
		if reason := createKey(ctx, keys, keyPath, dir); reason != "" {
			_ = keys.Close()
			return nil, reason
		}
	}
	store, err := creds.OpenFileStore(dir,
		creds.WithSealer(keys.Sealer()),
		creds.WithLogger(slog.Default().With("component", "forges")),
		creds.WithOldRecordDir(dir))
	if err != nil {
		_ = keys.Close()
		return nil, storeOpenReason(dir, err)
	}
	path, _ := store.OldRecordFile()
	return &credentialStore{store: store, keys: keys, oldRecordFile: path}, ""
}

// createKey makes the key of a first start. A store file beside a missing key
// is a lost key, never a new install: a new key opens none of its records.
func createKey(ctx context.Context, keys *sealed.KeyFile, keyPath, dir string) string {
	if _, err := os.Lstat(filepath.Join(dir, sealedStoreFile)); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("the forge key file %s is missing while the credential store %s holds sealed records. "+
			"Restore the key file from a backup, or remove %s and connect every forge again",
			keyPath, dir, filepath.Join(dir, sealedStoreFile))
	}
	if err := keys.Create(ctx); err != nil {
		return keyOpenReason(keyPath, err)
	}
	return ""
}

func keyOpenReason(keyPath string, err error) string {
	hint := ""
	switch {
	case errors.Is(err, sealed.ErrKeyFileInUse):
		hint = ". Another process holds it; stop it, or wait for the previous instance to exit"
	case errors.Is(err, sealed.ErrUnsafeKeyFile):
		hint = ". The file must be this user's at mode 0600, in a directory this user owns at mode 0700"
	case errors.Is(err, sealed.ErrKeyFileFormat):
		hint = ". Restore the key file from a backup"
	}
	return fmt.Sprintf("the forge key file %s cannot be used (%v)%s", keyPath, err, hint)
}

func storeOpenReason(dir string, err error) string {
	hint := ""
	switch {
	case errors.Is(err, creds.ErrDirNotPrivate):
		hint = ". It must be a directory this user owns at mode 0700"
	case errors.Is(err, creds.ErrWriterHeld):
		hint = ". Another process holds it; stop it, or wait for the previous instance to exit"
	case errors.Is(err, creds.ErrFileInvalid):
		hint = ". Restore it from a backup, or remove it and connect every forge again"
	}
	return fmt.Sprintf("the forge credential store %s cannot be used (%v)%s", dir, err, hint)
}
