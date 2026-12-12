package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/marotte/internal/asidefile"
	"github.com/cplieger/marotte/internal/filemode"
	"github.com/cplieger/marotte/internal/jsonfault"
	"github.com/cplieger/marotte/internal/userjson"
)

type entryError struct {
	err      error
	position int
}

// recordMaxBytes caps the read of mcp.json, marotte's own record, at KAS's file's cap: both hold the same servers.
const recordMaxBytes = kasFileMaxBytes

// Seams: a test running as root cannot make a read or a rename fail.
var (
	readRecordFile = filesafe.ReadBounded
	renameAside    = os.Rename
)

// readRecord reads mcp.json, bounded; ok is false when there is no record to load: none, one that is no regular
// file, moved aside like a corrupt record, so a FIFO planted at the name never blocks boot, or one over the cap or
// unreadable, left in place with recordHeld set.
func (s *Store) readRecord() (raw []byte, ok bool) {
	raw, err := readRecordFile(context.Background(), s.path, recordMaxBytes)
	switch {
	case asidefile.Absent(err):
		return nil, false
	case errors.Is(err, filesafe.ErrFileTooLarge):
		slog.Error("mcp: mcp.json is over its size cap; it and KAS's file are left as they are and MCP changes are refused until it is shrunk",
			"path", s.path, "limit", recordMaxBytes)
		s.recordHeld = errRecordOversized
		return nil, false
	case errors.Is(err, filesafe.ErrNotRegular):
		s.moveAside(err)
		return nil, false
	case err != nil:
		slog.Error("mcp: mcp.json could not be read; it and KAS's file are left as they are and MCP changes are refused until it reads",
			"path", s.path, "error", err)
		s.recordHeld = errRecordUnread
		return nil, false
	}
	return raw, true
}

// load reads the record. A file that does not decode as the record's envelope, or whose every
// entry is unreadable, is moved aside and the store starts empty. Otherwise each unreadable entry
// is logged by its 1-based position and kept for persist, the file is copied aside, and the KAS
// keys the entries may own are held (held, orphanCheck).
func (s *Store) load() {
	raw, ok := s.readRecord()
	if !ok {
		return
	}
	// mcp.json holds plaintext API keys, so its 0600 is the whole protection; EnforceFile reports a
	// filesystem that stores wider and refuses a symlink. Warn-and-continue, so a reshaped /config
	// still boots and can be repaired.
	if _, chErr := filemode.EnforceFile(s.path, 0o600); chErr != nil {
		slog.Warn("mcp: mcp.json is not 0600 and could not be made 0600; the API keys in it may be readable by other users on this host",
			"path", s.path, "error", chErr)
	}
	data, bErr := userjson.Body(raw)
	if bErr != nil {
		s.moveAside(bErr)
		return
	}
	if userjson.Empty(data) {
		return
	}
	var f file
	if uErr := json.Unmarshal(data, &f); uErr != nil {
		s.moveAside(errors.New(jsonfault.Reason(uErr)))
		return
	}
	servers, unreadable, errs := decodeEntries(f.Servers)
	if len(servers) == 0 && len(unreadable) > 0 {
		s.moveAside(fmt.Errorf("entry at position %d: %s", errs[0].position, jsonfault.Reason(errs[0].err)))
		return
	}
	s.servers = servers
	s.loadIdentityProvider(f.IdentityProvider)
	if len(unreadable) == 0 {
		if s.heldIdentityProvider != nil {
			s.copyAside(raw)
		}
		return
	}
	s.unreadable = unreadable
	s.unreadableAt = make([]int, len(unreadable))
	s.held = make(map[string][]int, len(unreadable))
	owned := s.serverKeys()
	for i, entry := range unreadable {
		s.unreadableAt[i] = errs[i].position
		name, named := heldName(entry)
		slog.Warn("mcp: an mcp.json entry is unreadable; it stays in the file and out of the server list until it is fixed",
			"path", s.path, "position", errs[i].position, "error", jsonfault.Reason(errs[i].err))
		switch {
		case !named:
			s.orphanCheck = owned
		case !owned[nameKey(name)]:
			s.held[name] = append(s.held[name], i)
		}
	}
	s.copyAside(raw)
}

// serverKeys is the nameKey of every stored server.
func (s *Store) serverKeys() map[string]bool {
	keys := make(map[string]bool, len(s.servers))
	for _, sv := range s.servers {
		keys[nameKey(sv.Name)] = true
	}
	return keys
}

// jsonNull is JSON's null literal, which is also the name of its type.
const jsonNull = "null"

// loadIdentityProvider reads the record's provider member. One that does not decode or validate is held: written
// back as it is, and its KAS key left as the file has it, so a hand-corrupted record keeps the user's provider in
// force until a save replaces it.
func (s *Store) loadIdentityProvider(raw json.RawMessage) {
	if len(raw) == 0 || string(raw) == jsonNull {
		return
	}
	var idp IdentityProvider
	var reason string
	if err := json.Unmarshal(raw, &idp); err != nil {
		reason = jsonfault.Reason(err)
	} else if err := validateIdentityProvider(&idp); err != nil {
		reason = err.Error()
	}
	if reason != "" {
		slog.Warn("mcp: the mcp.json organization identity provider is unreadable; it stays in the file and in force until it is saved again",
			"path", s.path, "error", reason)
		s.heldIdentityProvider = raw
		return
	}
	s.identityProvider = &idp
}

// decodeEntries decodes each record entry on its own; unreadable and errs are index-aligned.
func decodeEntries(entries []json.RawMessage) (servers []*Server, unreadable []json.RawMessage, errs []entryError) {
	servers = make([]*Server, 0, len(entries))
	for i, entry := range entries {
		var sv Server
		err := json.Unmarshal(entry, &sv)
		if err == nil && string(entry) == jsonNull {
			err = errors.New("the entry is null")
		}
		if err != nil {
			unreadable = append(unreadable, entry)
			errs = append(errs, entryError{position: i + 1, err: err})
			continue
		}
		servers = append(servers, &sv)
	}
	return servers, unreadable, errs
}

// heldName is the KAS key an unreadable entry was rendered under, when its name still reads.
func heldName(entry json.RawMessage) (string, bool) {
	var probe map[string]json.RawMessage
	var name string
	if json.Unmarshal(entry, &probe) != nil || json.Unmarshal(probe["name"], &name) != nil || name == "" {
		return "", false
	}
	return name, true
}

// holdOrphans holds every key of file, the mcpServers member of the first KAS file readKASDoc reads
// after boot, that no server load read and no server stored at that read owns: an unreadable entry
// whose name does not read may own any of them. A key a named entry already holds keeps its
// entries. No save lands before that read (persist reads KAS's file first), so a server deleted
// since boot is never held; heldNameErr takes the snapshot before a new name joins s.servers. A key
// added to KAS's file later is not held.
func (s *Store) holdOrphans(file json.RawMessage) {
	current := s.serverKeys()
	named := make(map[string]bool, len(s.held))
	for name := range s.held {
		named[nameKey(name)] = true
	}
	for name := range objectOrEmpty(file) {
		if key := nameKey(name); !s.orphanCheck[key] && !current[key] && !named[key] {
			s.held[name] = nil
		}
	}
	s.orphanCheck = nil
}

// heldNameErr refuses a name whose KAS key an unreadable entry may own: a server under it would
// take the key over, and its delete would then leave the key in KAS's file (renderServersKey).
// MUST be called on the write turn before name joins s.servers: a pending orphan snapshot is taken
// here, or the new server would own the key it is checked against.
func (s *Store) heldNameErr(name string) error {
	if s.orphanCheck != nil {
		if _, _, err := s.readKASDoc(); err != nil {
			return err
		}
	}
	key := nameKey(name)
	var positions []int
	matched := false
	for held, entries := range s.held {
		if nameKey(held) != key {
			continue
		}
		matched = true
		for _, i := range entries {
			positions = append(positions, s.unreadableAt[i])
		}
	}
	if !matched {
		return nil
	}
	entry, that := "an entry of marotte's mcp.json whose name could not be read", "that entry"
	if len(positions) > 0 {
		slices.Sort(positions)
		entry = entryPositions(positions) + " of marotte's mcp.json, which could not be read"
	}
	if len(positions) > 1 {
		that = "those entries"
	}
	return fmt.Errorf("%w: the name may belong to %s. Fix or delete %s in the file, then restart marotte",
		errNameConflict, entry, that)
}

// entryPositions words sorted one-based record positions: "entry 2", "entries 2 and 3", "entries 1, 2 and 4".
func entryPositions(positions []int) string {
	if len(positions) == 1 {
		return fmt.Sprintf("entry %d", positions[0])
	}
	parts := make([]string, len(positions))
	for i, p := range positions {
		parts[i] = strconv.Itoa(p)
	}
	last := len(parts) - 1
	return "entries " + strings.Join(parts[:last], ", ") + " and " + parts[last]
}

func (s *Store) asidePath() string {
	return fmt.Sprintf("%s.corrupt.%s.%d", s.path, time.Now().UTC().Format("20060102-150405"), os.Getpid())
}

// moveAside renames a record load cannot use, so the next persist does not overwrite it. A failed rename holds the
// record (errRecordUnmoved) instead.
func (s *Store) moveAside(cause error) {
	aside := s.asidePath()
	if err := renameAside(s.path, aside); err != nil {
		slog.Error("mcp: preserve corrupt mcp.json failed; it and KAS's file are left as they are and MCP changes are refused",
			"path", s.path, "error", err, "parse_error", cause)
		s.recordHeld = errRecordUnmoved
		return
	}
	slog.Warn("mcp: mcp.json unparseable, moved aside",
		"from", s.path, "to", aside, "parse_error", cause)
}

// copyAside keeps the record as read before a persist re-indents its unreadable entries or held provider, once:
// every copy holds the API keys, so a boot over an unchanged record makes no new one.
func (s *Store) copyAside(raw []byte) {
	if existing, ok := s.identicalAside(raw); ok {
		slog.Warn("mcp: mcp.json has unreadable parts; a copy of it is already aside",
			"path", s.path, "copy", existing, "unreadable", len(s.unreadable),
			"identity_provider_unreadable", s.heldIdentityProvider != nil)
		return
	}
	aside := s.asidePath()
	f, err := os.OpenFile(aside, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.Write(raw)
		if cErr := f.Close(); err == nil {
			err = cErr
		}
		if err != nil {
			err = errors.Join(err, os.Remove(aside))
		}
	}
	if err != nil {
		slog.Error("mcp: copying mcp.json with unreadable parts aside failed",
			"path", s.path, "to", aside, "error", err)
		return
	}
	slog.Warn("mcp: mcp.json has unreadable parts; copied it aside",
		"from", s.path, "to", aside, "unreadable", len(s.unreadable),
		"identity_provider_unreadable", s.heldIdentityProvider != nil)
}

// identicalAside returns a regular mcp.json.corrupt.* sibling whose bytes equal raw.
func (s *Store) identicalAside(raw []byte) (string, bool) {
	dir, base := filepath.Split(s.path)
	entries, err := os.ReadDir(filepath.Clean(dir))
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), base+".corrupt.") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if info, iErr := e.Info(); iErr != nil || info.Size() != int64(len(raw)) {
			continue
		}
		if got, rErr := filesafe.ReadBounded(context.Background(), path, int64(len(raw))); rErr == nil && bytes.Equal(got, raw) {
			return path, true
		}
	}
	return "", false
}
