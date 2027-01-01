package marotte

// KeyFault is what is wrong with the key file, by its name in /healthz.
type KeyFault string

// The faults. While one stands no secret opens and none is saved.
const (
	KeyFine    KeyFault = ""
	KeyMissing KeyFault = "key_file_missing" // and something is sealed with it
	KeyForeign KeyFault = "key_file_foreign" // it is that of another installation
	KeyOlder   KeyFault = "key_file_older"   // it is from before a later one that is missing (KeyFile.LaterKeyAt)
	// KeyUnusable is a file that is there, or cannot be made, and that marotte cannot use (KeyFile.Reason).
	KeyUnusable KeyFault = "key_file_unusable"
)

// KeyFile is how the key file stands, and what has to be entered again with a new one.
type KeyFile struct {
	Fault KeyFault `json:"fault"`
	// Path is where the file has to be on the server.
	Path string `json:"path"`
	// Reason is what is wrong with a file that cannot be used, and what helps.
	Reason string `json:"reason"`
	// LaterKeyAt is since when the store has had the key that KeyOlder misses, in unix ms, else 0.
	LaterKeyAt  int64 `json:"later_key_at"`
	KiroSignIns int   `json:"kiro_sign_ins"`
	APIKeys     int   `json:"api_keys"`
	GitAccounts int   `json:"git_accounts"`
	// ToolSecrets are the sign-ins and secrets of MCP servers.
	ToolSecrets int `json:"tool_secrets"`
	// Browsers are those that get notifications.
	Browsers int `json:"browsers"`
}
