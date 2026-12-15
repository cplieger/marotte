package filebrowse

import "github.com/cplieger/marotte/internal/wirenum"

// FileStat is GET /api/file/stat's reply: the facts the viewer picks a view from.
type FileStat struct {
	Path string `json:"path"`
	// FileID is the identity of a file at or below WholeFileMax, absent for a larger one.
	FileID   string `json:"file_id,omitempty"`
	Modified string `json:"modified"`
	// ReadOnlyReason names the read grant that served the file, which the editor never offers to
	// edit; absent for a file the mounts serve.
	ReadOnlyReason ReadOnlyReason `json:"read_only_reason,omitempty"`
	Size           wirenum.Int64  `json:"size"`
	// Large is the server's verdict that the file is over WholeFileMax.
	Large  bool `json:"large"`
	Binary bool `json:"binary"`
	// UTF8 is false for a large file, which is not read.
	UTF8 bool `json:"utf8"`
	// Renamable is false for a file the file browser's rename always refuses.
	Renamable bool `json:"renamable"`
}

// FileRead is GET /api/file's reply: the whole file, at or below WholeFileMax. Content is
// the bytes as a string; when UTF8 is false JSON has replaced the invalid sequences, so
// the client must not offer to save it.
type FileRead struct {
	Path     string `json:"path"`
	FileID   string `json:"file_id"`
	Modified string `json:"modified"`
	Content  string `json:"content"`
	// ReadOnlyReason is FileStat's.
	ReadOnlyReason ReadOnlyReason `json:"read_only_reason,omitempty"`
	Size           wirenum.Int64  `json:"size"`
	UTF8           bool           `json:"utf8"`
	Renamable      bool           `json:"renamable"`
}

// FileWriteResult is PUT /api/file's success reply; FileID is the identity of the bytes
// this request wrote.
type FileWriteResult struct {
	// Content is present when the file's owner wrote other bytes than were sent.
	Content *string       `json:"content,omitempty"`
	FileID  string        `json:"file_id"`
	Size    wirenum.Int64 `json:"size"`
	OK      bool          `json:"ok"`
}

// RefusalCode is the machine-readable reason on a FileRefusal.
type RefusalCode string

const (
	// refusalChanged is a file that moved under the read, or whose identity differs from
	// the one the request carried.
	refusalChanged RefusalCode = "changed"
	// refusalTooLarge is a file or a body over WholeFileMax.
	refusalTooLarge RefusalCode = "too_large"
	// refusalBinary is a file with a NUL in its first 8 KiB.
	refusalBinary RefusalCode = "binary"
	// refusalInvalidFileID is a malformed file_id parameter or body field.
	refusalInvalidFileID RefusalCode = "invalid_file_id"
)

// Values lists RefusalCode's wire members in declaration order.
func (RefusalCode) Values() []string {
	return []string{
		string(refusalChanged),
		string(refusalTooLarge),
		string(refusalBinary),
		string(refusalInvalidFileID),
	}
}

// ContentKind classifies the bytes on disk behind a refused stale save.
type ContentKind string

const (
	// contentText is valid UTF-8 with no NUL; the refusal carries the content.
	contentText ContentKind = "text"
	// contentBinary has a NUL in its first 8 KiB; no content is sent.
	contentBinary ContentKind = "binary"
	// contentNotUTF8 is invalid UTF-8, which JSON would rewrite; no content is sent.
	contentNotUTF8 ContentKind = "not_utf8"
	// contentTooLarge is a file now over WholeFileMax; no content is sent.
	contentTooLarge ContentKind = "too_large"
)

// Values lists ContentKind's wire members in declaration order.
func (ContentKind) Values() []string {
	return []string{
		string(contentText),
		string(contentBinary),
		string(contentNotUTF8),
		string(contentTooLarge),
	}
}

// FileRefusal is the error body of the viewer routes that a client branches on.
type FileRefusal struct {
	// Content is the disk text behind a refused save, present only for contentText.
	Content     *string        `json:"content,omitempty"`
	Size        *wirenum.Int64 `json:"size,omitempty"`
	Error       string         `json:"error"`
	Code        RefusalCode    `json:"code"`
	FileID      string         `json:"file_id,omitempty"`
	ContentKind ContentKind    `json:"content_kind,omitempty"`
}
