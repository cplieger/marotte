package settings

import (
	"encoding/json"
	"log/slog"
)

// KeyWorkspaceTrust is whether the agent engine starts trusted or with kiro-cli's --workspace-trust=untrusted, for
// every chat and run at once. It applies when the engine restarts.
const KeyWorkspaceTrust = "workspace_trust"

// The values of KeyWorkspaceTrust. Trusted is kiro-cli's own default and sends no flag.
const (
	workspaceTrustTrusted   = "trusted"
	WorkspaceTrustUntrusted = "untrusted"
)

// validWorkspaceTrust reports whether v is one of KeyWorkspaceTrust's two values.
func validWorkspaceTrust(v string) bool {
	return v == workspaceTrustTrusted || v == WorkspaceTrustUntrusted
}

func decodeWorkspaceTrust(dst *string, raw json.RawMessage) error {
	return decodeChecked(dst, raw, KeyWorkspaceTrust, validWorkspaceTrust)
}

// WorkspaceTrustIn is the trust d stores: trusted for an absent key, known false for a present value that is not one
// of the two, which says nothing about the owner's choice.
func WorkspaceTrustIn(d Document) (trust string, known bool) {
	v, found, err := Lookup[string](d, KeyWorkspaceTrust)
	switch {
	case err != nil:
		slog.Warn("settings: parse "+KeyWorkspaceTrust, "error", err)
		return workspaceTrustTrusted, false
	case !found:
		return workspaceTrustTrusted, true
	case validWorkspaceTrust(v):
		return v, true
	}
	return workspaceTrustTrusted, false
}
