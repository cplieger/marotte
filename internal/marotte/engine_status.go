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
// running engine was spawned with, or EngineReasonKiroCLIVersion, EngineReasonAccountSwitch, EngineReasonSignOut, EngineReasonAPIKey,
// EngineReasonIdentityProvider or EngineReasonSecretStore.
type EngineReason string

const (
	// EngineReasonKiroCLIVersion means another kiro-cli version became active.
	EngineReasonKiroCLIVersion EngineReason = "kiro_cli_version"
	// EngineReasonAccountSwitch means a sign-in the running engine cannot take live is waiting for it.
	EngineReasonAccountSwitch EngineReason = "account_switch"
	// EngineReasonSignOut means the running engine was answered an account that has since been signed out.
	EngineReasonSignOut EngineReason = "sign_out"
	// EngineReasonAPIKey means another API key is saved than the running engine was started with.
	EngineReasonAPIKey EngineReason = "api_key"
	// EngineReasonIdentityProvider means the organization identity provider changed after the running engine began,
	// so that engine can no longer save an organization sign-in.
	EngineReasonIdentityProvider EngineReason = "identity_provider"
	// EngineReasonSecretStore means that marotte can keep the sign-ins of MCP servers again, which the running engine was
	// not told.
	EngineReasonSecretStore EngineReason = "secret_store"
)

// EngineStatus is GET /api/engine's answer and the engine_status event's payload.
type EngineStatus struct {
	Since    time.Time   `json:"since"`
	LastExit *EngineExit `json:"last_exit,omitempty"`
	State    EngineState `json:"state"`
	// HighThroughputOff is why the ready engine runs without the high throughput optimizations its setting asks for;
	// "" while it runs with them, while the setting is off and while no engine is ready.
	HighThroughputOff ThroughputOff       `json:"high_throughput_off,omitempty"`
	Busy              EngineBusy          `json:"busy"`
	Restart           EngineRestart       `json:"restart"`
	Version           EngineStatusVersion `json:"version"`
	// Unavailable: marotte found no kiro-cli and has no install to wait for, so State stays down and nothing restarts.
	Unavailable bool `json:"unavailable"`
	// Untrusted is the workspace trust the running (or last) engine process was spawned with, not the stored setting:
	// a trust change applies only at a restart.
	Untrusted bool `json:"untrusted"`
	// FlagsLeftOut: kiro-cli did not start with the flags of Settings (KeyACPArgs), so the ready engine runs without them.
	FlagsLeftOut bool `json:"flags_left_out,omitempty"`
}

// ThroughputOff is why an engine started without the high throughput optimizations its setting asks for.
type ThroughputOff string

const (
	// ThroughputOffNodePathSet means marotte's environment sets KIRO_KAS_NODE_PATH, so kiro-cli runs that node.
	ThroughputOffNodePathSet ThroughputOff = "node_path_set"
	// ThroughputOffServerPathSet means marotte's environment sets KIRO_KAS_SERVER_PATH, so the agent server is not
	// in kiro-cli's runtime and kiro-cli's node cannot be located.
	ThroughputOffServerPathSet ThroughputOff = "server_path_set"
	// ThroughputOffCLIUnreadable means marotte cannot read which node kiro-cli bundles out of the kiro-cli binary.
	ThroughputOffCLIUnreadable ThroughputOff = "cli_unreadable"
	// ThroughputOffNoLauncher means marotte cannot locate its own binary, which starts the node.
	ThroughputOffNoLauncher ThroughputOff = "launcher_unknown"
	// ThroughputOffNodeUnverified means the node kiro-cli extracted cannot be read or is not the node it bundles.
	ThroughputOffNodeUnverified ThroughputOff = "node_unverified"
	// ThroughputOffNodeVersion means kiro-cli's node is not the Node.js version the optimizations were validated on,
	// or cannot report its version.
	ThroughputOffNodeVersion ThroughputOff = "node_version"
)

// ThroughputOffCodes is every ThroughputOff.
//
//deadset:ignore DS1102 -- internal/agent's status test pins internal/obs's reason list to it, and obs imports no marotte
func ThroughputOffCodes() []ThroughputOff {
	return []ThroughputOff{
		ThroughputOffNodePathSet, ThroughputOffServerPathSet, ThroughputOffCLIUnreadable, ThroughputOffNoLauncher,
		ThroughputOffNodeUnverified, ThroughputOffNodeVersion,
	}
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
}

// EngineBusy is what a restart now would interrupt.
type EngineBusy struct {
	Turns []EngineBusyTurn `json:"turns"`
	Runs  []EngineBusyRun  `json:"runs"`
	Jobs  []EngineBusyJob  `json:"jobs"`
}

// EngineBusyJob is a background job a restart would end. ChatName is its chat's.
type EngineBusyJob struct {
	ChatName    string `json:"chat_name"`
	Description string `json:"description"`
}

// EngineBusyTurn is a chat whose reply a restart would stop.
type EngineBusyTurn struct {
	ChatID ChatID `json:"chat_id"`
	Name   string `json:"name"`
}

// EngineBusyRun is a workflow run a restart would pause and resume. Name is its display name
// (RunDisplayName), "" when nothing names it yet; ChatName is its launching chat's, "" while
// that could not be named.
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
