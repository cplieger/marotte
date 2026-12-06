package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// heldFirstRecord holds an unreadable entry under loadMarker ahead of a readable one, so a save that writes
// readable servers first moves the held entry down the file.
const heldFirstRecord = `{"version":1,"servers":[
{"id":"bbbb","name":"` + loadMarker + `","transport":"stdio","command":"cb","args":"x","enabled":true},
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true}]}`

// heldConflictPaste imports a server under the held name.
var heldConflictPaste = json.RawMessage(`{"mcpServers":{"` + loadMarker + `":{"command":"different"}}}`)

// recordPositionOf is the one-based place of the first entry of the record at path whose text holds marker.
func recordPositionOf(t *testing.T, path, marker string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	for i, entry := range f.Servers {
		if strings.Contains(string(entry), marker) {
			return i + 1
		}
	}
	t.Fatalf("no record entry holds %q: %s", marker, raw)
	return 0
}

// A held entry's refusal names the place the entry has in the file as it is now: a save moves it below the
// readable servers, and a save that fails and is put back leaves it where it was.
func TestHeldName_ThePositionFollowsTheEntryInTheFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fail  bool
		wants string
	}{
		{name: "after a save", wants: "entry 3 of marotte's mcp.json"},
		{name: "after a save that was put back", fail: true, wants: "entry 1 of marotte's mcp.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, kas := seedStoreDir(t, heldFirstRecord, "")
			var breakKAS atomic.Bool
			kasDir := filepath.Dir(kas)
			captureSlog(t)
			s, err := New(t.Context(), dir, nil, withKASConfigPath(kas),
				WithWaitForReady(func(context.Context) (bool, bool) {
					if breakKAS.Load() {
						if err := os.RemoveAll(kasDir); err != nil {
							t.Errorf("Setup: remove KAS's directory: %v", err)
						}
						if err := os.WriteFile(kasDir, nil, 0o600); err != nil {
							t.Errorf("Setup: block KAS's directory: %v", err)
						}
					}
					return false, true
				}))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			breakKAS.Store(tc.fail)
			_, err = s.Create(t.Context(), &Server{Name: "two", Transport: TransportStdio, Command: "c2", Enabled: true})
			if tc.fail != (err != nil) {
				t.Fatalf("Create(two) = %v, want failure %v", err, tc.fail)
			}
			breakKAS.Store(false)
			if tc.fail {
				if err := os.Remove(kasDir); err != nil {
					t.Fatalf("Setup: unblock KAS's directory: %v", err)
				}
			}
			if got, want := recordPositionOf(t, s.path, loadMarker), map[bool]int{false: 3, true: 1}[tc.fail]; got != want {
				t.Fatalf("Setup: the held entry is at %d in the file, want %d", got, want)
			}

			mux := http.NewServeMux()
			s.RegisterRoutes(mux)
			logs := captureSlog(t)
			rec := doJSON(t, mux, http.MethodPost, "/api/mcp/import", heldConflictPaste)
			assertConflictValueFree(t, rec, logs.String(), tc.wants)
		})
	}
}

// Two unreadable entries under one name, spelled alike or as case variants, are both named, whatever order a
// map visits them in.
func TestHeldName_EveryEntryUnderTheNameIsNamed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		second string
	}{
		{name: "the same spelling", second: loadMarker},
		{name: "a case variant", second: strings.ToUpper(loadMarker)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"` + loadMarker + `","transport":"stdio","command":"cb","args":"x","enabled":true},
{"id":"cccc","name":"` + tc.second + `","transport":"stdio","command":"cc","args":"y","enabled":true}]}`
			dir, kas := seedStoreDir(t, record, "")
			captureSlog(t)
			s := openSeeded(t, dir, kas)
			mux := http.NewServeMux()
			s.RegisterRoutes(mux)
			for range 8 {
				logs := captureSlog(t)
				rec := doJSON(t, mux, http.MethodPost, "/api/mcp/import", heldConflictPaste)
				assertConflictValueFree(t, rec, logs.String(), "entries 2 and 3 of marotte's mcp.json")
				if out := rec.Body.String() + logs.String(); strings.Contains(out, tc.second) {
					t.Errorf("the conflict quotes the second name: %s", out)
				}
			}
		})
	}
}

// A KAS key a named unreadable entry already holds stays that entry's one reservation when the orphan check later
// reads KAS's file, whether KAS spells the key alike or as a case variant: the refusal still names the entry.
func TestHoldOrphans_AKeyANamedEntryHoldsKeepsItsOneReservation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kasKey string
	}{
		{name: "the same spelling", kasKey: loadMarker},
		{name: "a case variant", kasKey: strings.ToUpper(loadMarker)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"` + loadMarker + `","transport":"stdio","command":"cb","args":"x","enabled":true},
{"id":"cccc","name":5,"transport":"stdio","command":"cc","enabled":true}]}`
			dir, kas := seedStoreDir(t, record, `{"mcpServers":{"one":{"command":"c1"},"`+tc.kasKey+`":{"command":"cb"}}}`)
			captureSlog(t)
			s := openSeeded(t, dir, kas)
			mux := http.NewServeMux()
			s.RegisterRoutes(mux)
			logs := captureSlog(t)
			rec := doJSON(t, mux, http.MethodPost, "/api/mcp/import", heldConflictPaste)
			assertConflictValueFree(t, rec, logs.String(), "entry 2 of marotte's mcp.json")
			var reservations [][]int
			for name, entries := range s.held {
				if nameKey(name) == nameKey(loadMarker) {
					reservations = append(reservations, entries)
				}
			}
			if len(reservations) != 1 || !slices.Equal(reservations[0], []int{0}) {
				t.Errorf("reservations under the held name = %v, want one holding unreadable entry 0", reservations)
			}
		})
	}
}
