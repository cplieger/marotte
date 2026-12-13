package kiro

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/signin"
)

// toggledProfiles is a ListAvailableProfiles page whose profiles carry the given deviceCodeSignIn toggles, "" for none.
func toggledProfiles(toggles map[string]string, arns ...string) scripted {
	ps := make([]map[string]any, len(arns))
	for i, a := range arns {
		p := map[string]any{"arn": a, "profileName": "name-" + a[len(a)-4:]}
		if tg := toggles[a]; tg != "" {
			p["optInFeatures"] = map[string]any{"deviceCodeSignIn": map[string]string{"toggle": tg}}
		}
		ps[i] = p
	}
	b, _ := json.Marshal(map[string]any{"profiles": ps})
	return scripted{status: 200, body: string(b)}
}

// governed is an ENABLED Enterprise Management answer whose body configures each key to its value.
func governed(kv ...string) scripted {
	var cfg []map[string]string
	for i := 0; i+1 < len(kv); i += 2 {
		cfg = append(cfg, map[string]string{"key": kv[i], "value": kv[i+1], "source": "POLICY", "composeBehavior": "OVERRIDE"})
	}
	b, _ := json.Marshal(map[string]any{
		"enterpriseManagementStatus": "ENABLED",
		"manifest":                   map[string]string{"hash": "sha256:00", "versionId": "v1", "generatedAt": "2026-12-01T00:00:00Z"},
		"body":                       map[string]any{"policy": "{}", "configuration": cfg},
	})
	return scripted{status: 200, body: string(b)}
}

func optionIDs(options []signin.Option) []string {
	ids := make([]string, len(options))
	for i, o := range options {
		ids[i] = o.ID
	}
	return ids
}

func TestSignIn_AProfileClosedToDeviceCodeSignInIsNotOffered(t *testing.T) {
	aws := newFakeAWS(t, "alice")
	aws.set(func(f *fakeAWS) {
		f.profiles = toggledProfiles(map[string]string{arnUSEast: "ON", arnEUCentra: "OFF"}, arnUSEast, arnEUCentra, arnUSEast2)
	})
	c := &chooser{pick: arnUSEast2}
	r, err := signInChoosing(t, backendFor(aws), idcParams, c.choose)
	if err != nil {
		t.Fatal(err)
	}
	if c.called != 1 || !slices.Equal(optionIDs(c.asked[0]), []string{arnUSEast, arnUSEast2}) {
		t.Errorf("asked %d times, %v; want one ask without the profile whose toggle is OFF", c.called, c.asked)
	}
	if r.ProfileArn != arnUSEast2 {
		t.Errorf("record profile = %q, want the pick", r.ProfileArn)
	}
}

func TestSignIn_OneProfileLeftOpenToDeviceCodeSignInIsTakenWithoutAsking(t *testing.T) {
	aws := newFakeAWS(t, "alice")
	aws.set(func(f *fakeAWS) {
		f.profiles = toggledProfiles(map[string]string{arnUSEast: "OFF"}, arnUSEast, arnEUCentra)
	})
	r, err := signInDirect(t, backendFor(aws), idcParams)
	if err != nil {
		t.Fatal(err)
	}
	if r.ProfileArn != arnEUCentra {
		t.Errorf("record profile = %q, want the one profile left open", r.ProfileArn)
	}
}

func TestSignIn_EveryProfileClosedToDeviceCodeSignInStoresNothing(t *testing.T) {
	h := newVaultHarness(t, "alice")
	h.aws.set(func(f *fakeAWS) {
		f.governance = map[string]scripted{arnEUCentra: governed(deviceCodeSettingKey, "false")}
	})
	st := h.signIn("alice", idcParams, toggledProfiles(map[string]string{arnUSEast: "OFF"}, arnUSEast, arnEUCentra))
	if st.Kind != signin.StatusSignedOut || st.SignIn.Error != textDeviceCodeClosed {
		t.Errorf("Status = %+v, want signed_out with %q", st, textDeviceCodeClosed)
	}
	if _, ok := h.answer(); ok {
		t.Error("a credential was answered after the sign-in was refused")
	}
}

// TestSignIn_EnterpriseManagementDecidesDeviceCodeSignIn: an ENABLED answer configuring the key once with a JSON
// boolean decides; any other answer leaves the profile's own toggle to decide, as kiro-cli 3.10.2 does.
func TestSignIn_EnterpriseManagementDecidesDeviceCodeSignIn(t *testing.T) {
	for _, tc := range []struct {
		governance scripted
		name       string
		toggle     string
		offered    bool
	}{
		{name: "enabled_false_closes", governance: governed(deviceCodeSettingKey, "false"), toggle: "ON"},
		{name: "enabled_true_opens", governance: governed(deviceCodeSettingKey, " true\n"), toggle: "OFF", offered: true},
		{name: "enabled_other_keys_only", governance: governed("web_tools.enabled", "false"), toggle: "OFF"},
		{name: "enabled_without_body", governance: scripted{status: 200, body: `{"enterpriseManagementStatus":"ENABLED"}`}, toggle: "ON", offered: true},
		{name: "duplicate_setting", governance: governed(deviceCodeSettingKey, "false", deviceCodeSettingKey, "false"), toggle: "ON", offered: true},
		{name: "invalid_setting", governance: governed(deviceCodeSettingKey, "no"), toggle: "ON", offered: true},
		{name: "disabled", governance: scripted{status: 200, body: `{"enterpriseManagementStatus":"DISABLED"}`}, toggle: "OFF"},
		{name: "unchanged", governance: scripted{status: 200, body: `{"enterpriseManagementStatus":"UNCHANGED"}`}, toggle: "ON", offered: true},
		{name: "unknown_status", governance: scripted{status: 200, body: `{"enterpriseManagementStatus":"LATER"}`}, toggle: "OFF"},
		{name: "refused", governance: scripted{status: 403, body: `{"message":"no"}`}, toggle: "ON", offered: true},
		{name: "unreachable", governance: scripted{status: 500}, toggle: "OFF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			aws := newFakeAWS(t, "alice")
			aws.set(func(f *fakeAWS) {
				f.profiles = toggledProfiles(map[string]string{arnEUCentra: tc.toggle}, arnUSEast, arnEUCentra)
				f.governance = map[string]scripted{arnEUCentra: tc.governance}
			})
			c := &chooser{pick: arnUSEast}
			r, err := signInChoosing(t, backendFor(aws), idcParams, c.choose)
			if err != nil {
				t.Fatal(err)
			}
			if offered := c.called == 1 && slices.Contains(optionIDs(c.asked[0]), arnEUCentra); offered != tc.offered {
				t.Errorf("profile offered = %v (asked %v), want %v", offered, c.asked, tc.offered)
			}
			if r.ProfileArn != arnUSEast {
				t.Errorf("record profile = %q, want %q", r.ProfileArn, arnUSEast)
			}
		})
	}
}

func TestSignIn_EnterpriseManagementIsAskedPerProfileOfItsControlPlane(t *testing.T) {
	aws := newFakeAWS(t, "alice")
	aws.set(func(f *fakeAWS) {
		f.pages = map[string]map[string]scripted{hostManagement: {"": profileList("", arnUSEast, arnEUCentra)}}
	})
	b := backendFor(aws)
	pointAtHosts(b, aws.srv.URL, map[string]string{"eu-central-1": hostManagement + "-eu"})
	c := &chooser{pick: arnUSEast}
	if _, err := signInChoosing(t, b, idcParams, c.choose); err != nil {
		t.Fatal(err)
	}
	var reads []call
	for _, cl := range aws.servedPath("/") {
		if cl.target == enterpriseManagementTarget {
			reads = append(reads, cl)
		}
	}
	if len(reads) != 2 {
		t.Fatalf("Enterprise Management reads = %d, want one per profile", len(reads))
	}
	hostOf := map[string]string{}
	for _, cl := range reads {
		var body struct {
			ProfileArn    string `json:"profileArn"`
			ClientSurface string `json:"clientSurface"`
		}
		if err := json.Unmarshal([]byte(cl.body), &body); err != nil {
			t.Fatal(err)
		}
		if body.ClientSurface != "CLI" || cl.auth != "Bearer alice-access" {
			t.Errorf("read %+v (%+v), want one as CLI with the sign-in's token", cl, body)
		}
		hostOf[body.ProfileArn] = cl.host
	}
	if want := map[string]string{arnUSEast: hostManagement, arnEUCentra: hostManagement + "-eu"}; !maps.Equal(hostOf, want) {
		t.Errorf("reads by profile = %v, want each profile's own control plane %v", hostOf, want)
	}
}

func TestSignIn_BuilderIDReadsNoEnterpriseManagement(t *testing.T) {
	aws := newFakeAWS(t, "alice")
	if _, err := signInDirect(t, backendFor(aws), builderID()); err != nil {
		t.Fatal(err)
	}
	for _, cl := range aws.served() {
		if cl.target == enterpriseManagementTarget {
			t.Errorf("Builder ID read Enterprise Management: %+v", cl)
		}
	}
}
