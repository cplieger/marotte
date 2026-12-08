package settings

import "encoding/json"

// KeyWorkspaceTrust is whether the agent engine starts trusted or with kiro-cli's --workspace-trust=untrusted, for
// every chat and run at once. It applies when the engine restarts.
const KeyWorkspaceTrust = "workspace_trust"

// The values of KeyWorkspaceTrust. Trusted is kiro-cli's own default and sends no flag.
const (
	WorkspaceTrustTrusted   = "trusted"
	WorkspaceTrustUntrusted = "untrusted"
)

// ValidWorkspaceTrust reports whether v is one of KeyWorkspaceTrust's two values.
func ValidWorkspaceTrust(v string) bool {
	return v == WorkspaceTrustTrusted || v == WorkspaceTrustUntrusted
}

func decodeWorkspaceTrust(dst *string, raw json.RawMessage) error {
	return decodeChecked(dst, raw, KeyWorkspaceTrust, ValidWorkspaceTrust)
}

// WorkspaceTrustIn is the trust the next engine starts with: trusted over an absent, unreadable or invalid value.
func WorkspaceTrustIn(d Document) string {
	if v := LookupOr(d, KeyWorkspaceTrust, WorkspaceTrustTrusted); ValidWorkspaceTrust(v) {
		return v
	}
	return WorkspaceTrustTrusted
}
