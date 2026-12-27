package forges

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// recordWithSettings is a record holding raw as its settings.
func recordWithSettings(t *testing.T, raw string) creds.Record {
	t.Helper()
	set, err := creds.NewSettings([]byte(raw))
	if err != nil {
		t.Fatalf("Setup: settings %s: %v", raw, err)
	}
	return creds.Record{Settings: set}
}

func TestConnectionSettings_RoundTripEveryField(t *testing.T) {
	gitea := specFor(KindGitea, "127.0.0.1:3000")
	gitea.WebBaseURL, gitea.APIBaseURL = "http://127.0.0.1:3000", "http://127.0.0.1:3000/api/v1"
	gitea.CAPEM, gitea.ClientCertPEM, gitea.ClientKeyPEM, gitea.Proxy = "ca", "cert", "key", "http://proxy:3128"
	gitea.PrivateAddresses, gitea.PlaintextHTTP, gitea.OAuthClientID = true, true, "client"
	gitea.OwnerScopes = []string{"acme", "group"}
	for _, st := range []standing{standingUsable, standingRefused, standingReconnect} {
		data, err := settingsOf(&gitea, st)
		if err != nil {
			t.Fatalf("settingsOf(%q) = %v", st, err)
		}
		rec := recordWithSettings(t, string(data))
		got, err := specOfRecord(gitea.ID, &rec)
		if err != nil {
			t.Fatalf("specOfRecord over its own settings = %v", err)
		}
		if want := (storedSettings{Standing: st, connectionSpec: gitea}); !reflect.DeepEqual(got, want) {
			t.Errorf("round trip with standing %q = %+v, want %+v", st, got, want)
		}
		if strings.Contains(string(data), gitea.ID) || strings.Contains(string(data), `"kind"`) {
			t.Errorf("settings %s carry the id or kind, which are the record's key", data)
		}
	}
}

func TestConnectionSettings_OverTheirBoundAreRefused(t *testing.T) {
	spec := githubRecord()
	spec.CAPEM = strings.Repeat("a", 64<<10)
	if _, err := settingsOf(&spec, standingUsable); err != errSettingsTooLarge {
		t.Errorf("settingsOf over 64 KiB = %v, want errSettingsTooLarge", err)
	}
}

// Only the standing persists of a status: the login, email and check time are
// memory, learnt again at the next check.
func TestConnectionSettings_OnlyTheStandingOfAStatusPersists(t *testing.T) {
	core := newWhoForge(t)
	core.answer(whoForbidden)
	m, _ := checkManager(t, core)
	if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
		t.Fatalf("check() = %v", err)
	}

	rec, _ := storedRecord(t, m, ghID)
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(rec.Settings.Reveal(), &doc); err != nil {
		t.Fatal(err)
	}
	if string(doc["standing"]) != `"refused"` {
		t.Fatalf("settings = %s, want standing refused", rec.Settings.Reveal())
	}
	for _, key := range []string{"email", "checked_at", "error", "status", "username", "login", "account", "rotation_cursor"} {
		if _, ok := doc[key]; ok {
			t.Errorf("settings carry %q, which is memory: %s", key, rec.Settings.Reveal())
		}
	}
}

func TestConnectionRecords_KindFamilyTable(t *testing.T) {
	cases := []struct {
		kind   Kind
		family forgeapi.Family
		host   string
	}{
		{KindGitHub, forgeapi.FamilyGitHub, "github.com"},
		{KindGitLab, forgeapi.FamilyGitLab, "gitlab.com"},
		{KindGitea, forgeapi.FamilyGitea, ""},
		{KindCodeberg, forgeapi.FamilyGitea, "codeberg.org"},
	}
	for _, c := range cases {
		t.Run(string(c.kind), func(t *testing.T) {
			if got := c.kind.family(); got != c.family {
				t.Errorf("%s.family() = %v, want %v", c.kind, got, c.family)
			}
			if got := c.kind.defaultHost(); got != c.host {
				t.Errorf("%s.DefaultHost() = %q, want %q", c.kind, got, c.host)
			}
		})
	}
	if got := Kind("bitbucket").family(); got != forgeapi.FamilyUnknown {
		t.Errorf("an unknown kind's family = %v, want FamilyUnknown", got)
	}
	spec := specFor(KindCodeberg, "codeberg.org")
	if got := spec.webBase(); got != "https://codeberg.org" {
		t.Errorf("webBase() with no stored base = %q, want https://codeberg.org", got)
	}
}

// Settings are admitted at load by the rules that admitted them at sign-in.
func TestConnectionSettings_InvalidSettingsAreRefused(t *testing.T) {
	cases := map[string]string{
		"an unknown standing":               `{"standing":"maybe"}`,
		"a web base on another host":        `{"web_base_url":"https://evil.test"}`,
		"a web base not in its stored form": `{"web_base_url":"https://GITLAB.com/"}`,
		"a proxy carrying a password":       `{"proxy":"http://u:p@proxy:3128"}`,
		"a socks5h proxy":                   `{"proxy":"socks5h://proxy:1080"}`,
		"a GitLab API base off /api/v4":     `{"api_base_url":"https://gitlab.com/api"}`,
		"settings that do not decode":       `{"owner_scopes":"acme"}`,
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			rec := recordWithSettings(t, bad)
			if got, err := specOfRecord("gitlab:gitlab.com", &rec); err == nil {
				t.Errorf("specOfRecord(%s) = %+v, want it refused", bad, got)
			}
		})
	}
	rec := recordWithSettings(t, `{}`)
	if _, err := specOfRecord("gitea:x.test/p", &rec); err == nil {
		t.Error("specOfRecord under a key with a path = nil error, want the key refused")
	}
	if got, err := specOfRecord("gitlab:gitlab.com", &rec); err != nil || got.Kind != KindGitLab || got.Host != "gitlab.com" {
		t.Errorf("specOfRecord({}) = %+v, %v; want gitlab.com's defaults from its key", got, err)
	}
}
