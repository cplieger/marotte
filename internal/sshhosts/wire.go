package sshhosts

import "github.com/cplieger/marotte/internal/wirenum"

// FieldError is one field a refusal names, with the sentence saying why.
type FieldError struct {
	Field string `json:"field"`
	Error string `json:"error"`
}

// View is everything Settings → Integrations → SSH hosts shows. No field carries private key bytes.
type View struct {
	Keys     []Key     `json:"keys"`
	Hosts    []Host    `json:"hosts"`
	Problems []Problem `json:"problems"`
	// Backups lists the displaced copies of config under .marotte/displaced, metadata only.
	Backups []Backup `json:"backups"`
}

// Backup is one displaced copy of config. Size and Origin are its manifest row's, zero for a slot with no row;
// Observed is the slot's size now.
type Backup struct {
	Path     string        `json:"path"`
	Origin   string        `json:"origin"`
	State    BackupState   `json:"state"`
	Size     wirenum.Int64 `json:"size"`
	Observed wirenum.Int64 `json:"observed"`
}

// BackupState is how a displaced copy compares with the bytes its row recorded.
type BackupState string

// The BackupState values.
const (
	backupVerified   BackupState = "verified"
	backupPending    BackupState = "pending"
	backupDiffers    BackupState = "differs"
	backupUnrecorded BackupState = "unrecorded"
)

// Values lists BackupState's wire members in declaration order.
func (BackupState) Values() []string {
	return []string{
		string(backupVerified),
		string(backupPending),
		string(backupDiffers),
		string(backupUnrecorded),
	}
}

// Key is one key pair in the SSH directory, described by its public half only. Ref is the private half's path
// relative to the SSH directory, "marotte-keys/<name>/id" for a managed pair or "<name>" for a legacy flat one;
// Location is "managed" or "legacy".
type Key struct {
	Name        string `json:"name"`
	Ref         string `json:"ref"`
	Location    string `json:"location"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	// PublicKey is the .pub file's line.
	PublicKey string    `json:"public_key"`
	Status    KeyStatus `json:"status"`
	UsedBy    []string  `json:"used_by"`
}

// KeyStatus is whether a key pair can be used as its public half shows.
type KeyStatus string

// The KeyStatus values.
const (
	// keyUsable is a pair whose private half derives its public half.
	keyUsable KeyStatus = "usable"
	// keyMissing is a pair with either half absent or not a regular file.
	keyMissing KeyStatus = "missing"
	// keyMismatched is a private half that derives another key than the public half shows.
	keyMismatched KeyStatus = "mismatched"
	// keyUnreadable is a private half ssh-keygen cannot read without a passphrase.
	keyUnreadable KeyStatus = "unreadable"
)

// Values lists KeyStatus's wire members in declaration order.
func (KeyStatus) Values() []string {
	return []string{
		string(keyUsable),
		string(keyMissing),
		string(keyMismatched),
		string(keyUnreadable),
	}
}

// Host is one alias ssh resolves. A managed host has Key set to a key's ref and IdentityFile is that key's path,
// with KeyStatus that key's status, and Revision names its stored block; a hand-written one has Key "", no
// Revision and IdentityFile as its config line spells it.
type Host struct {
	Alias        string    `json:"alias"`
	Revision     string    `json:"revision,omitempty"`
	HostName     string    `json:"hostname"`
	User         string    `json:"user"`
	Key          string    `json:"key"`
	KeyStatus    KeyStatus `json:"key_status,omitempty"`
	IdentityFile string    `json:"identity_file"`
	ProxyJump    string    `json:"proxy_jump"`
	Note         string    `json:"note"`
	// Mapping is, for a managed host, whether the current tree maps its alias to its row; MappingDetail says why
	// it does not. Both are empty on a hand-written host, which has no row to compare.
	Mapping       MappingState `json:"mapping,omitempty"`
	MappingDetail string       `json:"mapping_detail,omitempty"`
	Port          wirenum.Int  `json:"port"`
	HandWritten   bool         `json:"hand_written"`
}

// MappingState is what GET /api/ssh found when it evaluated a managed alias over the current tree.
type MappingState string

// The MappingState values.
const (
	mappingVerified MappingState = "verified"
	// mappingOverridden is another config line winning a mapped field.
	mappingOverridden MappingState = "overridden"
	// mappingUnverified is a reachable file marotte cannot read or evaluate, or ssh -G failing.
	mappingUnverified MappingState = "unverified"
)

// Values lists MappingState's wire members in declaration order.
func (MappingState) Values() []string {
	return []string{string(mappingVerified), string(mappingOverridden), string(mappingUnverified)}
}

// Save is a host Save's answer: the View after it and whether ssh was seen to use the saved mapping.
type Save struct {
	Verification Verification `json:"verification"`
	View         View         `json:"view"`
}

// Verification is Save step 5's walk of the published tree. File is the file, relative to the SSH directory when
// it lies there, whose value won or that could not be read.
type Verification struct {
	State  VerificationState  `json:"state"`
	File   string             `json:"file,omitempty"`
	Reason VerificationReason `json:"reason,omitempty"`
}

// VerificationState is whether the published tree maps the saved alias to the saved row.
type VerificationState string

// The VerificationState values.
const (
	verificationVerified   VerificationState = "verified"
	verificationUnverified VerificationState = "unverified"
)

// Values lists VerificationState's wire members in declaration order.
func (VerificationState) Values() []string {
	return []string{string(verificationVerified), string(verificationUnverified)}
}

// VerificationReason is why a published Save is unverified.
type VerificationReason string

// The VerificationReason values.
const (
	// verificationInterference is another config line winning a mapped field; File names it.
	verificationInterference VerificationReason = "interference"
	// verificationUnreadable is a reachable file marotte cannot read or ssh's mode rule refuses; File names it.
	verificationUnreadable VerificationReason = "unreadable"
	// verificationUnevaluated is ssh -G failing on the published tree; no File.
	verificationUnevaluated VerificationReason = "unevaluated"
)

// Values lists VerificationReason's wire members in declaration order.
func (VerificationReason) Values() []string {
	return []string{string(verificationInterference), string(verificationUnreadable), string(verificationUnevaluated)}
}

// ProblemCode names why part of the SSH directory is missing from a View.
type ProblemCode string

// The ProblemCode values.
const (
	// problemConfigUnreadable is a config file that is not a regular file within the size cap; Subject is its path
	// relative to the SSH directory.
	problemConfigUnreadable ProblemCode = "config_unreadable"
	// problemManagedBlockSkipped is a marotte.conf block that failed validation; Subject is its alias. The next
	// save rewrites the file without it.
	problemManagedBlockSkipped ProblemCode = "managed_block_skipped"
	// problemRecoveryNeeded is data start-up recovery left under ~/.ssh/.marotte; Subject is its path relative to
	// the SSH directory and Detail why it was kept.
	problemRecoveryNeeded ProblemCode = "recovery_needed"
	// problemKeyStorageUnsupported is storage that cannot publish a key in one step; Generate and Import are off.
	problemKeyStorageUnsupported ProblemCode = "key_storage_unsupported"
	// problemDisplacedFull is the Bound refusing the last Include write; Count and Bytes are the slots counted,
	// without the prospective copy. Reported until an Include write is admitted.
	problemDisplacedFull ProblemCode = "displaced_full"
	// problemConfigBackup is a displaced copy whose bytes differ from its row: an editor wrote into it through a
	// file it had open across the Include exchange. Subject is its path relative to the SSH directory.
	problemConfigBackup ProblemCode = "config_backup"
)

// Values lists ProblemCode's wire members in declaration order.
func (ProblemCode) Values() []string {
	return []string{
		string(problemConfigUnreadable),
		string(problemManagedBlockSkipped),
		string(problemRecoveryNeeded),
		string(problemKeyStorageUnsupported),
		string(problemDisplacedFull),
		string(problemConfigBackup),
	}
}

// Problem is one part of the SSH directory a View leaves out.
type Problem struct {
	Code    ProblemCode   `json:"code"`
	Subject string        `json:"subject"`
	Detail  string        `json:"detail,omitempty"`
	Bytes   wirenum.Int64 `json:"bytes,omitempty"`
	Count   wirenum.Int   `json:"count,omitempty"`
}

// ScanState is how the keys a host presents compare with its known_hosts lines.
type ScanState string

// The ScanState values. Only scanNew may be trusted.
const (
	scanNew         ScanState = "new"
	scanPinned      ScanState = "pinned"
	scanChanged     ScanState = "changed"
	scanRevoked     ScanState = "revoked"
	scanUnreachable ScanState = "unreachable"
)

// Values lists ScanState's wire members in declaration order.
func (ScanState) Values() []string {
	return []string{
		string(scanNew),
		string(scanPinned),
		string(scanChanged),
		string(scanRevoked),
		string(scanUnreachable),
	}
}

// Scan is the host keys one alias presented. HostPattern is the name ssh looks the host up by in known_hosts.
type Scan struct {
	State       ScanState `json:"state"`
	HostPattern string    `json:"host_pattern"`
	// Detail is ssh's last stderr line when no key was read.
	Detail string    `json:"detail"`
	Keys   []HostKey `json:"keys"`
}

// HostKey is one host key, by type and SHA256 fingerprint.
type HostKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
}

// CheckCode is the outcome of one batch-mode ssh login.
type CheckCode string

// The CheckCode values.
const (
	checkOK             CheckCode = "ok"
	checkAuthRefused    CheckCode = "auth_refused"
	checkHostKeyUnknown CheckCode = "host_key_unknown"
	checkHostKeyChanged CheckCode = "host_key_changed"
	checkUnreachable    CheckCode = "unreachable"
	checkFailed         CheckCode = "failed"
)

// Values lists CheckCode's wire members in declaration order.
func (CheckCode) Values() []string {
	return []string{
		string(checkOK),
		string(checkAuthRefused),
		string(checkHostKeyUnknown),
		string(checkHostKeyChanged),
		string(checkUnreachable),
		string(checkFailed),
	}
}

// CheckResult is the result of a test login; Detail is ssh's last stderr line.
type CheckResult struct {
	Code   CheckCode `json:"code"`
	Detail string    `json:"detail"`
}

// HostInput is a request to add a managed host, or with Replace to change an existing one; a replacing request
// carries the Revision of the row the person edited.
type HostInput struct {
	Alias     string      `json:"alias"`
	Revision  string      `json:"revision,omitempty"`
	HostName  string      `json:"hostname"`
	User      string      `json:"user"`
	Key       string      `json:"key"`
	ProxyJump string      `json:"proxy_jump"`
	Note      string      `json:"note"`
	Port      wirenum.Int `json:"port"`
	Replace   bool        `json:"replace"`
}

// Reason names why an /api/ssh request was refused.
type Reason string

// The Reason values.
const (
	reasonAliasTaken   Reason = "alias_taken"
	reasonHandWritten  Reason = "hand_written"
	reasonUnknownAlias Reason = "unknown_alias"
	reasonJumpInUse    Reason = "jump_in_use"
	// reasonHostMoved is a replace or remove naming a revision the stored block no longer has; Refusal.Revision is
	// the stored one.
	reasonHostMoved Reason = "host_moved"
	// reasonRemoveUnverified is a published removal whose re-read marotte.conf is not the one marotte wrote;
	// Refusal.File names it.
	reasonRemoveUnverified Reason = "remove_unverified"
	reasonKeyExists        Reason = "key_exists"
	// reasonKeyStorageUnsupported is storage that cannot publish a key with one RENAME_NOREPLACE.
	reasonKeyStorageUnsupported Reason = "key_storage_unsupported"
	// reasonKeyWriteFailed is a publication that failed with the staging whole and nothing published.
	reasonKeyWriteFailed Reason = "key_write_failed"
	// reasonKeyWriteUncertain is a publication whose outcome is unknown; Refusal.Visible says which names exist.
	reasonKeyWriteUncertain Reason = "key_write_uncertain"
	// reasonKeyUnusable is a Save or Check of a host whose key is not usable; Refusal.Ref and Status name it.
	reasonKeyUnusable      Reason = "key_unusable"
	reasonConfigUnreadable Reason = "config_unreadable"
	// reasonOverridden is a Save whose proposed tree maps the alias to other values; Refusal.Fields names each.
	reasonOverridden Reason = "overridden"
	// reasonConfigUnsupported is a config line marotte will not evaluate; Refusal.File, Line, Directive, Criterion
	// and Detail name it.
	reasonConfigUnsupported Reason = "config_unsupported"
	// reasonConfigTooLarge is a Save or Remove whose rendered file would be over 256 KiB; Refusal.File names it.
	reasonConfigTooLarge Reason = "config_too_large"
	// The Include write's refusals; Refusal.Step, Surviving, ConflictFile and Observed say where it stopped.
	reasonConfigChanged     Reason = "config_changed"
	reasonConfigConflict    Reason = "config_conflict"
	reasonIncludeMissing    Reason = "include_missing"
	reasonConfigWriteFailed Reason = "config_write_failed"
	reasonSSHUnavailable    Reason = "ssh_unavailable"
	reasonResolveFailed     Reason = "resolve_failed"
	reasonKeyMoved          Reason = "key_moved"
	reasonStateMoved        Reason = "state_moved"
	// reasonTargetMoved is a Trust or Check whose alias resolves to another host than the scan read;
	// Refusal.HostPattern is the one it resolves to now.
	reasonTargetMoved Reason = "target_moved"
	// reasonNotPinned is a Check of a host ~/.ssh/known_hosts holds no non-revoked pin for.
	reasonNotPinned Reason = "not_pinned"
	// reasonConfigMismatch is a Scan, Trust or Check of a host ssh would reach otherwise than marotte lists it;
	// Refusal.Fields names each field: include, userknownhostsfile or a mapped field.
	reasonConfigMismatch Reason = "config_mismatch"
	// reasonSSHDirMoved is an operation stopped because the pathname ~/.ssh names another directory than marotte's.
	reasonSSHDirMoved Reason = "ssh_dir_moved"
	// reasonConfigChangedDuringCheck is a walked file that changed before the act; Refusal.File names it, and Step
	// is published when marotte.conf was already published and config left untouched.
	reasonConfigChangedDuringCheck Reason = "config_changed_during_check"
	// reasonLookupIncomplete is a host-key source ssh reads that marotte cannot read whole; Refusal.Source names
	// it and Detail says why: absent, unreadable, not_regular, too_large, malformed, or lookup_too_large when
	// ssh-keygen's answer for the host passed its cap.
	reasonLookupIncomplete Reason = "lookup_incomplete"
)

// Values lists Reason's wire members in declaration order.
func (Reason) Values() []string {
	return []string{
		string(reasonAliasTaken),
		string(reasonHandWritten),
		string(reasonUnknownAlias),
		string(reasonJumpInUse),
		string(reasonHostMoved),
		string(reasonRemoveUnverified),
		string(reasonKeyExists),
		string(reasonKeyStorageUnsupported),
		string(reasonKeyWriteFailed),
		string(reasonKeyWriteUncertain),
		string(reasonKeyUnusable),
		string(reasonConfigUnreadable),
		string(reasonOverridden),
		string(reasonConfigUnsupported),
		string(reasonConfigTooLarge),
		string(reasonConfigChanged),
		string(reasonConfigConflict),
		string(reasonIncludeMissing),
		string(reasonConfigWriteFailed),
		string(reasonSSHUnavailable),
		string(reasonResolveFailed),
		string(reasonKeyMoved),
		string(reasonStateMoved),
		string(reasonTargetMoved),
		string(reasonNotPinned),
		string(reasonConfigMismatch),
		string(reasonSSHDirMoved),
		string(reasonConfigChangedDuringCheck),
		string(reasonLookupIncomplete),
	}
}

// Refusal is the body of a coded /api/ssh refusal; each field is set only for the codes its own comment names, and
// every path is relative to ~/.ssh.
type Refusal struct {
	// Scan is the fresh scan behind a state_moved trust.
	Scan  *Scan  `json:"scan,omitempty"`
	Error string `json:"error"`
	Code  Reason `json:"code"`
	// Visible is which of a key's names exist after key_write_uncertain: "published", "staging", "both" or "neither".
	Visible string `json:"visible,omitempty"`
	// Ref names key_unusable's key.
	Ref string `json:"ref,omitempty"`
	// Status is key_unusable's key status.
	Status KeyStatus `json:"status,omitempty"`
	// File is config_too_large's, remove_unverified's, config_unsupported's, config_unreadable's and
	// config_changed_during_check's file.
	File string `json:"file,omitempty"`
	// Revision is host_moved's stored revision, empty when the alias is gone.
	Revision string `json:"revision,omitempty"`
	// Step is the last step an Include write refusal completed, or "published" when config_changed_during_check
	// stopped a change already published.
	Step string `json:"step,omitempty"`
	// ConflictFile is the version of config an Include write refusal asks the person to compare.
	ConflictFile string `json:"conflict_file,omitempty"`
	// Observed is what config held when an Include write stopped.
	Observed string `json:"observed,omitempty"`
	// Mapping is the alias's mapping after race_stopped, in the tree the editor left, as on SSHHost.
	Mapping MappingState `json:"mapping,omitempty"`
	// MappingDetail explains Mapping after race_stopped, as on SSHHost.
	MappingDetail string `json:"mapping_detail,omitempty"`
	// Alias is config_unsupported's alias when one host's resolution, not the config tree, is the cause.
	Alias string `json:"alias,omitempty"`
	// Directive is config_unsupported's directive.
	Directive string `json:"directive,omitempty"`
	// Criterion is config_unsupported's Match criterion.
	Criterion string `json:"criterion,omitempty"`
	// Detail is config_unsupported's reason (too_large, unresolved, depth, relative_path or personal_shared) and
	// lookup_incomplete's.
	Detail string `json:"detail,omitempty"`
	// Source is lookup_incomplete's source.
	Source string `json:"source,omitempty"`
	// HostPattern is target_moved's pattern, the host the alias names now.
	HostPattern string `json:"host_pattern,omitempty"`
	// UsedBy names the aliases blocking a host removal (jump_in_use).
	UsedBy []string `json:"used_by,omitempty"`
	// Surviving is every place a version of config an Include write refusal touched now lies.
	Surviving []string `json:"surviving,omitempty"`
	// Fields are overridden's and config_mismatch's fields.
	Fields []FieldError `json:"fields,omitempty"`
	// Line is config_unsupported's line.
	Line wirenum.Int `json:"line,omitempty"`
}
