package sshhosts

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/textsafe"
)

const (
	configName  = "config"
	managedName = "config.d/marotte.conf"
	includeLine = "Include config.d/*.conf"
	// maxConfigBytes caps every ssh_config read; a larger file is reported unreadable rather than parsed.
	maxConfigBytes = 256 << 10
	managedHeader  = "# Written by marotte (Settings > Integrations > SSH hosts). marotte rewrites this file on every change.\n"
	notePrefix     = "# marotte-note: "
	kwHost         = "host"
	kwMatch        = "match"
	kwInclude      = "include"
	kwHostName     = "hostname"
	kwUser         = "user"
	kwPort         = "port"
	kwIdentityFile = "identityfile"
	kwProxyJump    = "proxyjump"
	kwUserKH       = "userknownhostsfile"
	// sshNone is ssh's "none" value of an option: no file, no agent, no command.
	sshNone = "none"
	// revisionLen is how many hex digits of a block's sha256 its revision keeps.
	revisionLen = 16
)

// splitLine returns a config line's lowercased keyword and its argument words, both empty for a blank or comment
// line, as readconf.c's process_config_line reads it: the keyword ends at whitespace or one '=', and the rest is
// split by argvSplit. ok is false for a line ssh refuses with "invalid quotes".
func splitLine(line string) (keyword string, args []string, ok bool) {
	line = strings.Trim(line, " \t\r\n\f")
	if line == "" || line[0] == '#' {
		return "", nil, true
	}
	i := strings.IndexAny(line, " \t\r\n=\"")
	if i < 0 {
		i = len(line)
	} else if line[i] == '"' {
		return "", nil, false
	}
	keyword, rest := line[:i], line[i:]
	if strings.HasPrefix(rest, "=") {
		rest = rest[1:]
	} else if rest = strings.TrimLeft(rest, " \t\r\n"); strings.HasPrefix(rest, "=") {
		rest = rest[1:]
	}
	args, ok = argvSplit(rest)
	if !ok {
		return "", nil, false
	}
	return strings.ToLower(keyword), args, true
}

// argvSplit is OpenSSH 10.0's argv_split (misc.c) with terminate_on_comment set: words split on spaces and tabs,
// '"' and '\” quote and are removed, a backslash escapes '\\', '"', '\” and outside quotes a space and is kept
// before anything else, and a word starting with '#' ends the line. An unclosed quote is not ok.
func argvSplit(s string) ([]string, bool) {
	var out []string
	for i := 0; i < len(s); {
		if s[i] == ' ' || s[i] == '\t' {
			i++
			continue
		}
		if s[i] == '#' {
			break
		}
		w, next, ok := argvWord(s, i)
		if !ok {
			return nil, false
		}
		out, i = append(out, w), next
	}
	return out, true
}

// argvWord is the word of s starting at i and the index after it; ok is false when a quote is left open.
func argvWord(s string, i int) (word string, next int, ok bool) {
	var b strings.Builder
	var quote byte
	for ; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && escapable(s[i+1], quote):
			i++
			b.WriteByte(s[i])
		case quote == 0 && (c == ' ' || c == '\t'):
			return b.String(), i, true
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case quote != 0 && c == quote:
			quote = 0
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), i, quote == 0
}

func escapable(next, quote byte) bool {
	return next == '\'' || next == '"' || next == '\\' || (quote == 0 && next == ' ')
}

// plainHostToken reports whether an unquoted Host word names one alias: no pattern, and no control character, which
// nobody could type or read.
func plainHostToken(s string) bool {
	return s != "" && !strings.ContainsAny(s, "*?!") && !strings.ContainsFunc(s, unicode.IsControl)
}

// parseHandWritten lists each plain alias of the top-level config. Within a block the first value of a keyword
// wins and a repeated alias keeps its first block, as ssh resolves them.
func parseHandWritten(data []byte) []Host {
	p := handWrittenParser{seen: map[string]bool{}}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxConfigBytes)
	for sc.Scan() {
		if kw, args, ok := splitLine(sc.Text()); ok {
			p.line(kw, args)
		}
	}
	for i := range p.out {
		if p.out[i].HostName == "" {
			p.out[i].HostName = p.out[i].Alias
		}
	}
	return p.out
}

// saidUnseen are the hosts the log has named, each once, since the config is read again for every list.
var saidUnseen sync.Map

// sayUnseen names host a in the log when a control character in its name is why it is not listed.
func sayUnseen(a string) {
	if !strings.ContainsFunc(a, unicode.IsControl) {
		return
	}
	if _, said := saidUnseen.LoadOrStore(a, nil); !said {
		slog.Warn("an SSH host is not listed: its name in the SSH config has a character nobody can see", "host", strconv.Quote(a))
	}
}

type handWrittenParser struct {
	seen map[string]bool
	// got is the keywords the current block has set.
	got   map[string]bool
	out   []Host
	block []int
}

func (p *handWrittenParser) line(kw string, args []string) {
	switch kw {
	case kwHost:
		p.block, p.got = nil, map[string]bool{}
		for _, a := range args {
			if plainHostToken(a) && !p.seen[a] {
				p.seen[a] = true
				p.out = append(p.out, Host{Alias: a, Port: 22, HandWritten: true})
				p.block = append(p.block, len(p.out)-1)
			} else {
				sayUnseen(a)
			}
		}
	case kwMatch:
		p.block = nil
	case kwHostName, kwUser, kwPort, kwIdentityFile, kwProxyJump:
		if len(args) == 0 || len(p.block) == 0 || p.got[kw] {
			return
		}
		p.got[kw] = true
		for _, i := range p.block {
			setHandWritten(&p.out[i], kw, args[0])
		}
	}
}

func setHandWritten(h *Host, keyword, value string) {
	switch keyword {
	case kwHostName:
		h.HostName = value
	case "user":
		h.User = value
	case "port":
		// An unparsable port is shown as 0 rather than guessed: ssh itself refuses the file.
		h.Port, _ = strconv.Atoi(value)
		if validPort(h.Port) != nil {
			h.Port = 0
		}
	case "identityfile":
		h.IdentityFile = value
	case kwProxyJump:
		if !strings.EqualFold(value, sshNone) {
			h.ProxyJump = value
		}
	}
}

// managedBlock is one Host block of marotte.conf as read, before validation.
type managedBlock struct {
	values map[string]string
	note   string
	// raw is the block's lines as stored, from its Host line to its last non-blank line, each ending in '\n'.
	raw     []byte
	aliases []string
	hasNote bool
}

// blockRevision is a managed block's revision: the first 16 hex digits of the sha256 of its stored bytes.
func blockRevision(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:revisionLen]
}

// parseManaged reads marotte.conf back into hosts. A block failing any rule is returned in skipped by its alias
// instead, so the next write drops it; unknown lines are dropped the same way.
func parseManaged(data []byte, dir string) (hosts []Host, skipped []string) {
	seen := map[string]bool{}
	for _, b := range scanManagedBlocks(data) {
		h, ok := b.host(dir)
		if !ok || seen[h.Alias] {
			skipped = append(skipped, textsafe.SanitizeSingleLineBounded(strings.Join(b.aliases, " "), 64))
			continue
		}
		seen[h.Alias] = true
		h.Revision = blockRevision(b.raw)
		hosts = append(hosts, h)
	}
	return hosts, skipped
}

func scanManagedBlocks(data []byte) []*managedBlock {
	var p blockScanner
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxConfigBytes)
	for sc.Scan() {
		p.line(sc.Bytes())
	}
	return p.blocks
}

// blockScanner groups marotte.conf's lines into Host blocks, keeping each block's stored bytes.
type blockScanner struct {
	blocks []*managedBlock
	// pending is the blank lines after the current block's last non-blank one, kept only if another of its lines
	// follows.
	pending []byte
}

func (p *blockScanner) line(raw []byte) {
	line := strings.TrimSuffix(string(raw), "\r")
	var cur *managedBlock
	if n := len(p.blocks); n > 0 {
		cur = p.blocks[n-1]
	}
	if strings.TrimSpace(line) == "" {
		if cur != nil {
			p.pending = append(append(p.pending, raw...), '\n')
		}
		return
	}
	kw, args, ok := splitLine(line)
	if ok && kw == kwHost {
		p.pending = p.pending[:0]
		p.blocks = append(p.blocks, &managedBlock{aliases: args, values: map[string]string{}, raw: append(slices.Clone(raw), '\n')})
		return
	}
	if cur == nil {
		return
	}
	cur.raw = append(append(append(cur.raw, p.pending...), raw...), '\n')
	p.pending = p.pending[:0]
	if trimmed := strings.TrimLeft(line, " \t"); strings.HasPrefix(trimmed, notePrefix) {
		if !cur.hasNote {
			cur.note, cur.hasNote = strings.TrimPrefix(trimmed, notePrefix), true
		}
		return
	}
	if _, dup := cur.values[kw]; ok && len(args) == 1 && !dup {
		cur.values[kw] = args[0]
	}
}

func (b *managedBlock) host(dir string) (Host, bool) {
	if len(b.aliases) != 1 || validAlias(b.aliases[0]) != nil {
		return Host{}, false
	}
	hostname, err := parseHostName(b.values[kwHostName])
	if err != nil {
		return Host{}, false
	}
	port, err := strconv.Atoi(b.values["port"])
	if err != nil || validPort(port) != nil {
		return Host{}, false
	}
	key, ok := strings.CutPrefix(b.values["identityfile"], dir+"/")
	if !ok || validKeyRef(key) != nil {
		return Host{}, false
	}
	h := Host{
		Alias: b.aliases[0], HostName: hostname, User: b.values["user"], Port: port, Key: key,
		IdentityFile: dir + "/" + key, ProxyJump: b.values["proxyjump"], Note: b.note,
	}
	if validUser(h.User) != nil || validNote(h.Note) != nil || (h.ProxyJump != "" && (!plainTokenRE.MatchString(h.ProxyJump) || strings.EqualFold(h.ProxyJump, reservedJump))) {
		return Host{}, false
	}
	return h, true
}

// configTooLargeError is a rendered config file over maxConfigBytes; File is its path relative to the SSH
// directory. Nothing was written.
type configTooLargeError struct {
	File string
}

func (e *configTooLargeError) Error() string {
	return fmt.Sprintf("%s would be over %d bytes", e.File, maxConfigBytes)
}

func (*configTooLargeError) Unwrap() error { return errConfigTooLarge }

// renderManaged is marotte.conf for hosts, in the grammar parseManaged reads. It stops at the first block that
// takes the output past maxConfigBytes, so the buffer never holds more than one block beyond the cap.
func renderManaged(hosts []Host) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(managedHeader)
	for i := range hosts {
		h := &hosts[i]
		fmt.Fprintf(&b, "\nHost %s\n", h.Alias)
		if h.Note != "" {
			fmt.Fprintf(&b, "  %s%s\n", notePrefix, h.Note)
		}
		fmt.Fprintf(&b, "  HostName %s\n  User %s\n  Port %d\n  IdentityFile %s\n", h.HostName, h.User, h.Port,
			encodeIdentity(h.IdentityFile))
		b.WriteString("  IdentitiesOnly yes\n  IdentityAgent none\n  AddKeysToAgent no\n")
		if h.ProxyJump != "" {
			fmt.Fprintf(&b, "  ProxyJump %s\n", h.ProxyJump)
		}
		if b.Len() > maxConfigBytes {
			return nil, &configTooLargeError{File: managedName}
		}
	}
	return b.Bytes(), nil
}

// encodeIdentity is path as one IdentityFile word: double-quoted, with '\\' and '"' escaped for argvSplit and '%'
// doubled for ssh's use-time token expansion. path holds no control character: dirRE and the key ref rules
// exclude them.
func encodeIdentity(path string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(path) + `"`
}

// hasTopInclude reports whether config's first option is an Include whose first argument is marotte's directory.
// ssh keeps the first value it reads for each option (ssh_config(5)), so any option or other file read before
// marotte.conf would override a managed host's own User, Port or IdentityFile.
func hasTopInclude(data []byte, dir string) bool {
	targets := []string{"config.d/*.conf", "~/.ssh/config.d/*.conf", dir + "/config.d/*.conf"}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxConfigBytes)
	for sc.Scan() {
		kw, args, ok := splitLine(sc.Text())
		if !ok || kw == "" {
			continue
		}
		return kw == kwInclude && len(args) > 0 && slices.Contains(targets, args[0])
	}
	return false
}

// readConfigFile reads name from root without following a final symlink. A missing file is (nil, nil, nil).
func readConfigFile(ctx context.Context, root *os.Root, name string) ([]byte, fs.FileInfo, error) {
	f, fi, err := filesafe.OpenRegularInRootNoFollow(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	data, err := filesafe.ReadBoundedFile(ctx, f, maxConfigBytes)
	if err != nil {
		return nil, nil, err
	}
	return data, fi, nil
}

// includeBlock is T: the Include line, then a blank line and data when data is not empty.
func includeBlock(data []byte) []byte {
	out := []byte(includeLine + "\n")
	if len(data) > 0 {
		out = append(append(out, '\n'), data...)
	}
	return out
}
