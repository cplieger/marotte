package marotte

import "time"

// EngineState is where the one agent engine stands.
type EngineState string

// The engine states, in the order a generation passes through them.
const (
	EngineStarting   EngineState = "starting"
	EngineReady      EngineState = "ready"
	EngineRestarting EngineState = "restarting"
	EngineDown       EngineState = "down"
)

// EngineReason names what a pending restart would apply: a Settings key whose engine value differs from the one the
// running engine was spawned with, or EngineReasonKiroCLIVersion, EngineReasonAccountSwitch, EngineReasonSignOut or
// EngineReasonIdentityProvider.
type EngineReason string

const (
	// EngineReasonKiroCLIVersion means another kiro-cli version became active.
	EngineReasonKiroCLIVersion EngineReason = "kiro_cli_version"
	// EngineReasonAccountSwitch means a sign-in the running engine cannot take live is waiting for it.
	EngineReasonAccountSwitch EngineReason = "account_switch"
	// EngineReasonSignOut means the running engine was answered an account that has since been signed out.
	EngineReasonSignOut EngineReason = "sign_out"
	// EngineReasonIdentityProvider means the organization identity provider changed after the running engine began,
	// so that engine can no longer save an organization sign-in.
	EngineReasonIdentityProvider EngineReason = "identity_provider"
)

// EngineStatus is GET /api/engine's answer and the engine_status event's payload.
type EngineStatus struct {
	Since    time.Time           `json:"since"`
	LastExit *EngineExit         `json:"last_exit,omitempty"`
	State    EngineState         `json:"state"`
	Busy     EngineBusy          `json:"busy"`
	Restart  EngineRestart       `json:"restart"`
	Version  EngineStatusVersion `json:"version"`
	// Unavailable: marotte found no kiro-cli and has no install to wait for, so State stays down and nothing restarts.
	Unavailable bool `json:"unavailable"`
	// Untrusted is the workspace trust the running (or last) engine process was spawned with, not the stored setting:
	// a trust change applies only at a restart.
	Untrusted bool `json:"untrusted"`
}

// EngineStatusVersion orders snapshots that reach a reader by two paths, the GET and the event, in any order, and
// across marotte restarts: BootMS is the Unix millisecond the process's engine owner was built and Seq rises with each
// snapshot it takes. A snapshot is newer when (BootMS, Seq) is higher, compared in that order. The order across
// processes holds while the wall clock does not step back past a restart.
type EngineStatusVersion struct {
	BootMS int64  `json:"boot_ms"`
	Seq    uint64 `json:"seq"`
}

// EngineRestart is whether a restart is pending and what it would apply.
type EngineRestart struct {
	Reasons []EngineReason `json:"reasons"`
	Pending bool           `json:"pending"`
	// ConfigUnreadable: config.json could not be read at the last look, so no queued reason applies until it can;
	// Reasons stay queued.
	ConfigUnreadable bool `json:"config_unreadable"`
}

// EngineBusy is what a restart now would interrupt.
type EngineBusy struct {
	Turns []EngineBusyTurn `json:"turns"`
	Runs  []EngineBusyRun  `json:"runs"`
}

// EngineBusyTurn is a chat whose reply a restart would stop.
type EngineBusyTurn struct {
	ChatID ChatID `json:"chat_id"`
	Name   string `json:"name"`
}

// EngineBusyRun is a workflow run a restart would pause and resume. Name is its display name
// (RunDisplayName), "" when nothing names it yet; ChatName is its launching chat's, "" for a
// parentless run.
type EngineBusyRun struct {
	WorkflowID string `json:"workflow_id"`
	Name       string `json:"name"`
	ChatName   string `json:"chat_name,omitempty"`
}

// EngineExit is the engine's last end: its cause and when.
type EngineExit struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	// Exit is the kiro-cli process's own status, "exit_code=N" or "signal=NAME"; "" when unknown.
	Exit string `json:"exit,omitempty"`
	// Cause is what kiro-cli's last stderr lines prove ended it: no_space, task_limit, js_heap_oom or
	// relay_write_timeout, or workspace_trust_unsupported for a kiro-cli before 3.9.0 refusing the untrusted start's
	// flag; workspace_trust_unknown for a start marotte held because no read settled the trust; "" when none applies.
	Cause string `json:"cause,omitempty"`
}
