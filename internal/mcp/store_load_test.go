package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// partialRecord is a store with an unreadable entry ("args" is a string) between two readable ones.
const partialRecord = `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"bad","transport":"stdio","command":"cb","args":"x","enabled":true},
{"id":"cccc","name":"two","transport":"stdio","command":"c2","enabled":true}]}`

// badKASEntry is the KAS declaration marotte last rendered for the unreadable "bad" entry.
const badKASEntry = `{"command":"cb","args":["kept"]}`

func seedStoreDir(t *testing.T, record, kasBody string) (dir, kas string) {
	t.Helper()
	dir = t.TempDir()
	kas = filepath.Join(dir, "kas", "mcp.json")
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	if kasBody != "" {
		if err := os.MkdirAll(filepath.Dir(kas), 0o700); err != nil {
			t.Fatal(err)
		}
		writeKASFile(t, kas, kasBody)
	}
	return dir, kas
}

func openSeeded(t *testing.T, dir, kas string) *Store {
	t.Helper()
	s, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// listBody is GET /api/mcp as the browser reads it.
func listBody(t *testing.T, s *Store) (names []string, unreadable int) {
	t.Helper()
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/mcp", http.NoBody))
	var body struct {
		Servers []struct {
			Name string `json:"name"`
		} `json:"servers"`
		Unreadable int `json:"unreadable"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET /api/mcp body %s: %v", rec.Body.String(), err)
	}
	for _, sv := range body.Servers {
		names = append(names, sv.Name)
	}
	return names, body.Unreadable
}

func kasServerKeys(t *testing.T, kas string) map[string]json.RawMessage {
	t.Helper()
	return objectOrEmpty(readKAS(t, kas)[kasServerKey])
}

func TestLoad_OneUnreadableEntryAmongThreeLoadsTheOtherTwo(t *testing.T) {
	dir, kas := seedStoreDir(t, partialRecord, "")
	logs := captureSlog(t)
	s := openSeeded(t, dir, kas)

	names, unreadable := listBody(t, s)
	if strings.Join(names, ",") != "one,two" {
		t.Errorf("listed servers = %v, want [one two]", names)
	}
	if unreadable != 1 {
		t.Errorf("unreadable = %d, want 1", unreadable)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "position=2") ||
		strings.Contains(logs.String(), "name=bad") {
		t.Errorf("no WARN naming the second entry by position only:\n%s", logs.String())
	}
	siblings := corruptSiblings(t, dir)
	if len(siblings) != 1 {
		t.Fatalf("corrupt siblings = %v, want one copy of the original", siblings)
	}
	if got, err := os.ReadFile(filepath.Join(dir, siblings[0])); err != nil || string(got) != partialRecord {
		t.Errorf("copy = %q, %v; want the original bytes", got, err)
	}
	if info, err := os.Stat(filepath.Join(dir, siblings[0])); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("copy mode = %v, %v; want 0600", info, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mcp.json")); err != nil {
		t.Errorf("the record must stay in place: %v", err)
	}
}

func TestLoad_ANullEntryIsUnreadable(t *testing.T) {
	record := `{"version":1,"servers":[null,{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true}]}`
	dir, kas := seedStoreDir(t, record, "")
	captureSlog(t)
	s := openSeeded(t, dir, kas)

	names, unreadable := listBody(t, s)
	if strings.Join(names, ",") != "one" || unreadable != 1 {
		t.Errorf("list = %v, unreadable %d; want [one], 1", names, unreadable)
	}
}

func TestHeal_KeepsAnUnreadableEntrysLastKASDeclaration(t *testing.T) {
	dir, kas := seedStoreDir(t, partialRecord,
		`{"mcpServers":{"one":{"command":"c1"},"bad":`+badKASEntry+`,"two":{"command":"c2"}}}`)
	captureSlog(t)
	s := openSeeded(t, dir, kas)

	if _, err := s.HealKASConfig(t.Context(), "poll"); err != nil {
		t.Fatalf("HealKASConfig: %v", err)
	}
	got := kasServerKeys(t, kas)
	if len(got) != 3 || !sameJSONValue(got["bad"], json.RawMessage(badKASEntry)) {
		t.Errorf("kas mcpServers after heal = %s, want one, two and bad's last declaration", readKAS(t, kas)[kasServerKey])
	}
	if healed, err := s.HealKASConfig(t.Context(), "poll"); err != nil || healed {
		t.Errorf("second heal = %v, %v; a held entry is not drift", healed, err)
	}

	if _, err := s.Create(t.Context(), &Server{Name: "three", Transport: TransportStdio, Command: "c3", Enabled: true}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := kasServerKeys(t, kas); len(got) != 4 || !sameJSONValue(got["bad"], json.RawMessage(badKASEntry)) {
		t.Errorf("kas mcpServers after a save = %s, want bad still held", readKAS(t, kas)[kasServerKey])
	}
	record, err := os.ReadFile(filepath.Join(dir, "mcp.json"))
	if err != nil || !strings.Contains(string(record), `"args": "x"`) {
		t.Errorf("a save dropped the unreadable entry from the record:\n%s", record)
	}

	reopened := openSeeded(t, dir, kas)
	if names, unreadable := listBody(t, reopened); len(names) != 3 || unreadable != 1 {
		t.Errorf("after a restart: list %v, unreadable %d; want 3 servers and 1 unreadable", names, unreadable)
	}
	if _, err := reopened.HealKASConfig(t.Context(), "poll"); err != nil {
		t.Fatalf("HealKASConfig after restart: %v", err)
	}
	if got := kasServerKeys(t, kas); !sameJSONValue(got["bad"], json.RawMessage(badKASEntry)) {
		t.Errorf("after a restart the heal dropped bad: %s", readKAS(t, kas)[kasServerKey])
	}
}

// An entry whose name does not read holds every key KAS's file had at boot that no readable
// server has, and nothing a later delete removes.
func TestHeal_ANamelessUnreadableEntryHoldsTheBootOrphans(t *testing.T) {
	record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":5,"transport":"stdio","command":"cb","enabled":true}]}`
	dir, kas := seedStoreDir(t, record, `{"mcpServers":{"one":{"command":"c1"},"orphan":`+badKASEntry+`}}`)
	captureSlog(t)
	s := openSeeded(t, dir, kas)

	if _, err := s.HealKASConfig(t.Context(), "poll"); err != nil {
		t.Fatalf("HealKASConfig: %v", err)
	}
	if got := kasServerKeys(t, kas); !sameJSONValue(got["orphan"], json.RawMessage(badKASEntry)) {
		t.Errorf("kas mcpServers = %s, want the boot orphan held", readKAS(t, kas)[kasServerKey])
	}

	if err := s.delete(t.Context(), "aaaa"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got := kasServerKeys(t, kas)
	if _, ok := got["one"]; ok {
		t.Errorf("a deleted readable server stayed in KAS's file: %s", readKAS(t, kas)[kasServerKey])
	}
	if _, ok := got["orphan"]; !ok {
		t.Errorf("the delete dropped the held orphan: %s", readKAS(t, kas)[kasServerKey])
	}
	writeKASFile(t, kas, `{"mcpServers":{"orphan":`+badKASEntry+`,"later":{"command":"l"}}}`)
	if _, err := s.HealKASConfig(t.Context(), "poll"); err != nil {
		t.Fatalf("HealKASConfig: %v", err)
	}
	if _, ok := kasServerKeys(t, kas)["later"]; ok {
		t.Errorf("a key added after boot was held: %s", readKAS(t, kas)[kasServerKey])
	}
}

// The first KAS file marotte can read after a boot over an unreadable one is the snapshot, and a
// delete that is the first read still removes its own server.
func TestHeal_ANamelessEntryHoldsTheOrphansOfTheFirstReadableKASFile(t *testing.T) {
	record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"cccc","name":"two","transport":"stdio","command":"c2","enabled":true},
{"id":"bbbb","name":5,"transport":"stdio","command":"cb","enabled":true}]}`
	dir, kas := seedStoreDir(t, record, "# not json\n")
	captureSlog(t)
	s := openSeeded(t, dir, kas)

	writeKASFile(t, kas, `{"mcpServers":{"one":{"command":"c1"},"two":{"command":"c2"},"orphan":`+badKASEntry+`}}`)
	if err := s.delete(t.Context(), "cccc"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got := kasServerKeys(t, kas)
	if _, ok := got["two"]; ok {
		t.Errorf("the deleted server stayed in KAS's file: %s", readKAS(t, kas)[kasServerKey])
	}
	if !sameJSONValue(got["orphan"], json.RawMessage(badKASEntry)) {
		t.Errorf("kas mcpServers = %s, want the orphan held", readKAS(t, kas)[kasServerKey])
	}

	writeKASFile(t, kas, `{"mcpServers":{"one":{"command":"c1"},"orphan":`+badKASEntry+`,"later":{"command":"l"}}}`)
	if _, err := s.HealKASConfig(t.Context(), "poll"); err != nil {
		t.Fatalf("HealKASConfig: %v", err)
	}
	got = kasServerKeys(t, kas)
	if _, ok := got["later"]; ok {
		t.Errorf("a key added after the snapshot was held: %s", readKAS(t, kas)[kasServerKey])
	}
	if _, ok := got["orphan"]; !ok {
		t.Errorf("the heal dropped the held orphan: %s", readKAS(t, kas)[kasServerKey])
	}
}

// A server under a held name would take the held KAS key over, and its delete would then leave
// the key in KAS's file.
func TestNames_AHeldNameIsRefused(t *testing.T) {
	stdio := func(name, command string) *Server {
		return &Server{Name: name, Transport: TransportStdio, Command: command, Enabled: true}
	}
	for _, tc := range []struct {
		do   func(t *testing.T, s *Store) error
		name string
	}{
		{name: "create", do: func(t *testing.T, s *Store) error {
			_, err := s.Create(t.Context(), stdio("BAD", "new"))
			return err
		}},
		{name: "rename", do: func(t *testing.T, s *Store) error {
			_, err := s.update(t.Context(), "aaaa", stdio("bad", "c1"))
			return err
		}},
		{name: "import", do: func(t *testing.T, s *Store) error {
			_, err := s.importServers(t.Context(), importOf(stdio("bad", "new")))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, kas := seedStoreDir(t, partialRecord,
				`{"mcpServers":{"one":{"command":"c1"},"bad":`+badKASEntry+`,"two":{"command":"c2"}}}`)
			captureSlog(t)
			s := openSeeded(t, dir, kas)

			if err := tc.do(t, s); !errors.Is(err, errNameConflict) {
				t.Errorf("%s under a held name = %v, want errNameConflict", tc.name, err)
			}
			if got := kasServerKeys(t, kas); !sameJSONValue(got["bad"], json.RawMessage(badKASEntry)) {
				t.Errorf("kas mcpServers = %s, want bad's last declaration unchanged", readKAS(t, kas)[kasServerKey])
			}
		})
	}
}

func TestNames_AnOrphanKeyIsRefusedBeforeTheFirstReadableKASFile(t *testing.T) {
	record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":5,"transport":"stdio","command":"cb","enabled":true}]}`
	for _, tc := range []struct {
		do   func(t *testing.T, s *Store) error
		name string
	}{
		{name: "create", do: func(t *testing.T, s *Store) error {
			_, err := s.Create(t.Context(), &Server{Name: "orphan", Transport: TransportStdio, Command: "new", Enabled: true})
			return err
		}},
		{name: "rename", do: func(t *testing.T, s *Store) error {
			_, err := s.update(t.Context(), "aaaa", &Server{Name: "orphan", Transport: TransportStdio, Command: "c1", Enabled: true})
			return err
		}},
		{name: "import", do: func(t *testing.T, s *Store) error {
			_, err := s.importServers(t.Context(), importOf(&Server{Name: "orphan", Transport: TransportStdio, Command: "new", Enabled: true}))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, kas := seedStoreDir(t, record, "# not json\n")
			captureSlog(t)
			s := openSeeded(t, dir, kas)
			writeKASFile(t, kas, `{"mcpServers":{"one":{"command":"c1"},"orphan":`+badKASEntry+`}}`)

			if err := tc.do(t, s); !errors.Is(err, errNameConflict) {
				t.Errorf("%s under the orphan key = %v, want errNameConflict", tc.name, err)
			}
			if got := kasServerKeys(t, kas); !sameJSONValue(got["orphan"], json.RawMessage(badKASEntry)) {
				t.Errorf("kas mcpServers = %s, want the orphan unchanged", readKAS(t, kas)[kasServerKey])
			}
		})
	}
}

// renderKASServers writes a key as the server's name, so only a hand edit makes the two spellings differ.
func TestHeal_AHeldKeyMatchesItsEntryByNameKey(t *testing.T) {
	for _, tc := range []struct{ entry, fileKey string }{
		{entry: "bad", fileKey: "BAD"},
		{entry: "my-server", fileKey: "my_server"},
	} {
		t.Run(tc.fileKey, func(t *testing.T) {
			record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"` + tc.entry + `","transport":"stdio","command":"cb","args":"x","enabled":true}]}`
			dir, kas := seedStoreDir(t, record, `{"mcpServers":{"one":{"command":"c1"},"`+tc.fileKey+`":`+badKASEntry+`}}`)
			captureSlog(t)
			s := openSeeded(t, dir, kas)

			if _, err := s.HealKASConfig(t.Context(), "poll"); err != nil {
				t.Fatalf("HealKASConfig: %v", err)
			}
			if got := kasServerKeys(t, kas); !sameJSONValue(got[tc.fileKey], json.RawMessage(badKASEntry)) {
				t.Errorf("kas mcpServers after heal = %s, want %s kept", readKAS(t, kas)[kasServerKey], tc.fileKey)
			}
			if _, err := s.Create(t.Context(), &Server{Name: tc.fileKey, Transport: TransportStdio, Command: "new", Enabled: true}); !errors.Is(err, errNameConflict) {
				t.Errorf("Create(%q) = %v, want errNameConflict", tc.fileKey, err)
			}
		})
	}
}

func TestDelete_AReadableServerSharingAnUnreadableEntrysNameLeavesKAS(t *testing.T) {
	record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"one","transport":"stdio","command":"cb","args":"x","enabled":true},
{"id":"cccc","name":"two","transport":"stdio","command":"c2","enabled":true}]}`
	dir, kas := seedStoreDir(t, record, `{"mcpServers":{"one":{"command":"c1"},"two":{"command":"c2"}}}`)
	captureSlog(t)
	s := openSeeded(t, dir, kas)

	if err := s.delete(t.Context(), "aaaa"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := kasServerKeys(t, kas)["one"]; ok {
		t.Errorf("the deleted server stayed in KAS's file: %s", readKAS(t, kas)[kasServerKey])
	}
}

func TestLoad_AnIdenticalCopyAsideIsNotRepeated(t *testing.T) {
	dir, kas := seedStoreDir(t, partialRecord, "")
	for name, body := range map[string]string{
		"mcp.json.corrupt.20000101-000000.1": `{"version":1,"servers":[]}`,
		"mcp.json.corrupt.20000101-000000.2": partialRecord,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logs := captureSlog(t)
	openSeeded(t, dir, kas)
	openSeeded(t, dir, kas)

	if siblings := corruptSiblings(t, dir); len(siblings) != 2 {
		t.Errorf("corrupt siblings = %v, want only the two seeded copies", siblings)
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Errorf("a boot over an existing copy logged an error:\n%s", logs.String())
	}
}

func TestLoad_ShapesThatKeepTodaysBehaviour(t *testing.T) {
	for _, tc := range []struct{ name, record string }{
		{name: "every entry unreadable", record: `{"version":1,"servers":[{"id":"bbbb","name":"bad","args":"x"},{"id":"cccc","name":"worse","env":"y"}]}`},
		{name: "not an object", record: `[{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true}]`},
		{name: "servers not an array", record: `{"version":1,"servers":{"one":{"id":"aaaa"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, kas := seedStoreDir(t, tc.record, `{"mcpServers":{"one":{"command":"c1"}}}`)
			logs := captureSlog(t)
			s := openSeeded(t, dir, kas)

			if names, unreadable := listBody(t, s); len(names) != 0 || unreadable != 0 {
				t.Errorf("list = %v, unreadable %d; want an empty store", names, unreadable)
			}
			if _, err := os.Stat(filepath.Join(dir, "mcp.json")); !os.IsNotExist(err) {
				t.Errorf("the record was not moved aside: %v", err)
			}
			if siblings := corruptSiblings(t, dir); len(siblings) != 1 {
				t.Errorf("corrupt siblings = %v, want one", siblings)
			}
			if !strings.Contains(logs.String(), "moved aside") {
				t.Errorf("no 'moved aside' WARN:\n%s", logs.String())
			}
		})
	}
}

// A record over the read cap is left in place with KAS's file, and every save is refused until it is shrunk, so a
// boot never renders an empty server set over the working configuration.
func TestLoad_AnOversizedRecordIsHeldReadOnly(t *testing.T) {
	record := `{"version":1,"servers":[],"pad":"` + strings.Repeat("x", recordMaxBytes) + `"}`
	const kasBody = `{"mcpServers":{"one":{"command":"c1"}}}`
	dir, kas := seedStoreDir(t, record, kasBody)
	s := openSeeded(t, dir, kas)

	if got, err := os.ReadFile(kas); err != nil || string(got) != kasBody {
		t.Errorf("KAS file after boot = %q (%v), want it untouched", got, err)
	}
	if info, err := os.Stat(filepath.Join(dir, "mcp.json")); err != nil || info.Size() != int64(len(record)) {
		t.Errorf("record after boot = %v (%v), want it left in place", info, err)
	}
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "new", Command: "c2", Enabled: true}); !errors.Is(err, errRecordOversized) {
		t.Errorf("Create = %v, want errRecordOversized", err)
	}
	if got, _ := os.ReadFile(kas); string(got) != kasBody {
		t.Errorf("KAS file after a refused save = %q, want it untouched", got)
	}
}

// A provider save, removal or import refused for an oversized record keeps the stored organization sign-in.
func TestLoad_AnOversizedRecordKeepsTheOrganizationSignIn(t *testing.T) {
	record := `{"version":1,"servers":[],"pad":"` + strings.Repeat("x", recordMaxBytes) + `"}`
	dir, kas := seedStoreDir(t, record, `{"mcpServers":{}}`)
	s := openSeeded(t, dir, kas)
	deleted := 0
	s.SetIdentityProviderChange(func(bool) (GrantChange, error) { deleted++; return fakeGrant{}, nil })

	if _, err := s.putIdentityProvider(t.Context(), acme()); !errors.Is(err, errRecordOversized) {
		t.Errorf("putIdentityProvider = %v, want errRecordOversized", err)
	}
	if err := s.deleteIdentityProvider(t.Context()); !errors.Is(err, errRecordOversized) {
		t.Errorf("deleteIdentityProvider = %v, want errRecordOversized", err)
	}
	if _, err := s.importServers(t.Context(), &importRequest{identityProvider: acme()}); !errors.Is(err, errRecordOversized) {
		t.Errorf("importServers = %v, want errRecordOversized", err)
	}
	if deleted != 0 {
		t.Errorf("the stored sign-in was deleted %d times, want none", deleted)
	}
}

// A save whose KAS rendering would pass the cap, with KAS's own keys filling the file, is refused before marotte's
// record is written: a crash between the two writes must never leave a record the next boot cannot render.
func TestPersist_RendersKASBeforeTheRecordWrite(t *testing.T) {
	s, kas := newIsolatedStore(t)
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "first", Command: "c", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	doc := readKAS(t, kas)
	cur, _ := json.Marshal(doc)
	pad := kasFileMaxBytes - len(cur) - 64
	doc["foreign"] = json.RawMessage(strconv.Quote(strings.Repeat("f", pad)))
	data, _ := json.Marshal(doc)
	if err := os.WriteFile(kas, data, 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "second", Command: "c", Args: []string{strings.Repeat("a", argMax)}, Enabled: true})

	if !errors.Is(err, errRecordTooLarge) {
		t.Fatalf("Create = %v, want errRecordTooLarge", err)
	}
	if after, err := os.Stat(s.path); err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the record was rewritten before the KAS rendering was checked: %v", err)
	}
}

// A save whose record would pass the read cap is refused before either file changes.
func TestPersist_RefusesARecordOverTheReadCap(t *testing.T) {
	s, kas := newIsolatedStore(t)
	args := make([]string, maxArgs)
	for i := range args {
		args[i] = strings.Repeat("a", argMax)
	}
	var err error
	created := 0
	for i := 0; err == nil && i < recordMaxBytes/(maxArgs*argMax)+2; i++ {
		_, err = s.Create(t.Context(), &Server{Transport: TransportStdio, Name: fmt.Sprintf("s%d", i), Command: "c", Args: args, Enabled: true})
		if err == nil {
			created++
		}
	}
	if !errors.Is(err, errRecordTooLarge) {
		t.Fatalf("Create past the cap = %v, want errRecordTooLarge", err)
	}
	if names, _ := listBody(t, s); len(names) != created {
		t.Errorf("servers = %d, want the %d saved before the refusal", len(names), created)
	}
	if info, err := os.Stat(kas); err != nil || info.Size() > kasFileMaxBytes {
		t.Errorf("KAS file = %v (%v), want it within its cap", info, err)
	}
	reopened, err := New(t.Context(), filepath.Dir(filepath.Dir(kas)), nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatal(err)
	}
	if names, _ := listBody(t, reopened); len(names) != created {
		t.Errorf("servers after a restart = %d, want %d", len(names), created)
	}
}
