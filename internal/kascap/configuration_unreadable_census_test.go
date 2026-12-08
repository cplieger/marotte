package kascap

import (
	"regexp"
	"strings"
	"testing"
)

var (
	// configurationUnreadableClassRe is the declaration of KAS's ConfigurationUnreadableError, capturing its binding.
	configurationUnreadableClassRe = regexp.MustCompile(`(` + jsIdent + `)=class extends ` + jsIdent +
		`\{static\{` + jsIdent + `\(this,"ConfigurationUnreadableError"\)\}name="ConfigurationUnreadableError";errorCategory="error";data;` +
		`constructor\(\)\{super\(-32e3,"The configuration cannot be read now"\),this\.data=\{errorType:this\.name\}\}\}`)
	// configurationUnreadableThrowRe is the unnamed-user throw, capturing the thrown binding.
	configurationUnreadableThrowRe = regexp.MustCompile(`async untilUserSettingsReadable\(\)\{if\(await this\.whenUserSettingsStated\("clientCall"\)===` +
		`"unnamed"\)throw new (` + jsIdent + `)\}`)
	// relayedConfigurationThrowRe is readRelayedConfiguration's throw for a relayed session whose sandbox answered no
	// state, capturing the thrown binding.
	relayedConfigurationThrowRe = regexp.MustCompile(`async readRelayedConfiguration\(` + jsIdent + `,` + jsIdent + `\)\{[^{}]*` +
		`(?:\{[^{}]*\}[^{}]*)*if\(this\.requireEnteredRelayedSession\(` + jsIdent + `,` + jsIdent + `\.id\),` + jsIdent +
		`===void 0\)throw new (` + jsIdent + `);`)
	// relayedConfigurationCallRe is getState's one route into readRelayedConfiguration: the session observer of a
	// relayed session. From kiro-cli 3.9.0 the lookup sits on this.relayedResidents.
	relayedConfigurationCallRe = regexp.MustCompile(`case"session":\{let (` + jsIdent + `)=this\.(?:relayedResidents\.)?relayedSessionOf\(` + jsIdent +
		`\.sessionId\);if\((` + jsIdent + `)!==void 0\)return this\.readRelayedConfiguration\((` + jsIdent + `),`)
)

// TestConfigurationUnreadableIsAnUnnamedUser pins the premise of the getState retry (internal/agent
// configurationGetRaw), which asks only as the workspace and connection observers: there KAS's one
// ConfigurationUnreadableError throw is the unnamed-user check, so a retry never repeats a refusal of another cause.
// Its other throw answers a relayed session's session observer, which marotte never asks.
func TestConfigurationUnreadableIsAnUnnamedUser(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		classes := configurationUnreadableClassRe.FindAllStringSubmatch(b.src, -1)
		throws := configurationUnreadableThrowRe.FindAllStringSubmatch(b.src, -1)
		if len(classes) != 1 || len(throws) != 1 || classes[0][1] != throws[0][1] {
			t.Fatalf("found %d ConfigurationUnreadableError declarations and %d untilUserSettingsReadable throws of it, want 1 "+
				"each naming one binding; re-read when KAS answers getState unreadable before keeping internal/agent's retry",
				len(classes), len(throws))
		}
		class := classes[0][1]
		relayed := 0
		for _, m := range relayedConfigurationThrowRe.FindAllStringSubmatch(b.src, -1) {
			if m[1] == class {
				relayed++
			}
		}
		constructed := regexp.MustCompile(`new ` + regexp.QuoteMeta(class) + `(?:[^\w$]|$)`)
		if n := len(constructed.FindAllStringIndex(b.src, -1)); n != 1+relayed {
			t.Errorf("ConfigurationUnreadableError is constructed at %d sites, want the untilUserSettingsReadable throw and "+
				"%d relayed-session throws; re-read each before keeping internal/agent's retry", n, relayed)
		}
		calls := 0
		for _, m := range relayedConfigurationCallRe.FindAllStringSubmatch(b.src, -1) {
			if m[1] == m[2] && m[2] == m[3] {
				calls++
			}
		}
		if relayed > 0 && (calls != 1 || strings.Count(b.src, "this.readRelayedConfiguration(") != 1) {
			t.Errorf("readRelayedConfiguration is reached by %d session-observer routes and %d calls, want 1 each; "+
				"re-read whether a workspace or connection getState can now answer its unreadable throw", calls,
				strings.Count(b.src, "this.readRelayedConfiguration("))
		}
	})
}
