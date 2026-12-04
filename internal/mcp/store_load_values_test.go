package mcp

import (
	"strings"
	"testing"
)

const (
	loadMarker = "ghp_s3cr3t"
	loadDigits = "99999999999999999999999"
)

func assertLoadLogValueFree(t *testing.T, logs string, wants ...string) {
	t.Helper()
	for _, bad := range []string{loadMarker, loadDigits} {
		if strings.Contains(logs, bad) {
			t.Errorf("load log quotes %q:\n%s", bad, logs)
		}
	}
	for _, w := range wants {
		if !strings.Contains(logs, w) {
			t.Errorf("load log lacks %q:\n%s", w, logs)
		}
	}
}

func TestLoad_AnUnreadableEntryIsLoggedByPositionOnly(t *testing.T) {
	record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"` + loadMarker + `","transport":"stdio","command":"cb","timeout_ms":` + loadDigits + `,"enabled":true}]}`
	dir, kas := seedStoreDir(t, record, "")
	logs := captureSlog(t)
	openSeeded(t, dir, kas)
	assertLoadLogValueFree(t, logs.String(), "position=2", "an mcp.json entry is unreadable")
}

func TestLoad_AnAllBadRecordMovedAsideLogsNoValue(t *testing.T) {
	record := `{"version":1,"servers":[{"id":"bbbb","name":"x","transport":"stdio","command":"cb","timeout_ms":` + loadDigits + `}]}`
	dir, kas := seedStoreDir(t, record, "")
	logs := captureSlog(t)
	openSeeded(t, dir, kas)
	assertLoadLogValueFree(t, logs.String(), "moved aside", "position 1")
}

func TestLoad_AnInvalidStoredIssuerLogsNoValue(t *testing.T) {
	record := `{"version":1,"servers":[],"identity_provider":{"issuer":"` + loadMarker + `","client_id":"c"}}`
	dir, kas := seedStoreDir(t, record, "")
	logs := captureSlog(t)
	openSeeded(t, dir, kas)
	assertLoadLogValueFree(t, logs.String(), "identity provider is unreadable", "issuer")
}
