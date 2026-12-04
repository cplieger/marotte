package sshhosts

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/textsafe"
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
)

// splitLine returns a config line's lowercased keyword and its argument tokens, both empty for a blank or comment
// line. It accepts both "Keyword value" and "Keyword=value", as ssh_config(5) does.
func splitLine(line string) (keyword string, args []string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", nil
	}
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return strings.ToLower(line), nil
	}
	keyword = strings.ToLower(line[:i])
	rest := strings.TrimLeft(line[i:], " \t")
	rest = strings.TrimLeft(strings.TrimPrefix(rest, "="), " \t")
	for f := range strings.FieldsSeq(rest) {
		if f[0] == '#' {
			break
		}
		args = append(args, f)
	}
	return keyword, args
}

// plainHostToken reports whether a Host line token names one alias rather than a pattern or a quoted string.
func plainHostToken(s string) bool {
	return !strings.ContainsAny(s, "*?!\"")
}

// parseHandWritten lists each plain alias of the top-level config. Within a block the first value of a keyword
// wins and a repeated alias keeps its first block, as ssh resolves them.
func parseHandWritten(data []byte) []Host {
	p := handWrittenParser{seen: map[string]bool{}}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxConfigBytes)
	for sc.Scan() {
		p.line(splitLine(sc.Text()))
	}
	for i := range p.out {
		if p.out[i].HostName == "" {
			p.out[i].HostName = p.out[i].Alias
		}
	}
	return p.out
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
			}
		}
	case kwMatch:
		p.block = nil
	case "hostname", "user", "port", "identityfile":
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
	case "hostname":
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
	}
}

// managedBlock is one Host block of marotte.conf as read, before validation.
type managedBlock struct {
	values  map[string]string
	note    string
	aliases []string
	hasNote bool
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
		hosts = append(hosts, h)
	}
	return hosts, skipped
}

func scanManagedBlocks(data []byte) []*managedBlock {
	var blocks []*managedBlock
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxConfigBytes)
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if trimmed := strings.TrimLeft(line, " \t"); strings.HasPrefix(trimmed, notePrefix) {
			if n := len(blocks); n > 0 && !blocks[n-1].hasNote {
				blocks[n-1].note, blocks[n-1].hasNote = strings.TrimPrefix(trimmed, notePrefix), true
			}
			continue
		}
		kw, args := splitLine(line)
		switch {
		case kw == kwHost:
			blocks = append(blocks, &managedBlock{aliases: args, values: map[string]string{}})
		case len(blocks) == 0 || len(args) != 1:
		default:
			b := blocks[len(blocks)-1]
			if _, dup := b.values[kw]; !dup {
				b.values[kw] = args[0]
			}
		}
	}
	return blocks
}

func (b *managedBlock) host(dir string) (Host, bool) {
	if len(b.aliases) != 1 || validAlias(b.aliases[0]) != nil {
		return Host{}, false
	}
	hostname, err := parseHostName(b.values["hostname"])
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
	if validUser(h.User) != nil || validNote(h.Note) != nil || (h.ProxyJump != "" && !plainTokenRE.MatchString(h.ProxyJump)) {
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

func (e *configTooLargeError) Unwrap() error { return errConfigTooLarge }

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
		fmt.Fprintf(&b, "  HostName %s\n  User %s\n  Port %d\n  IdentityFile %s\n  IdentitiesOnly yes\n",
			h.HostName, h.User, h.Port, h.IdentityFile)
		if h.ProxyJump != "" {
			fmt.Fprintf(&b, "  ProxyJump %s\n", h.ProxyJump)
		}
		if b.Len() > maxConfigBytes {
			return nil, &configTooLargeError{File: managedName}
		}
	}
	return b.Bytes(), nil
}

// hasTopInclude reports whether config's first option is an Include whose first argument is marotte's directory.
// ssh keeps the first value it reads for each option (ssh_config(5)), so any option or other file read before
// marotte.conf would override a managed host's own User, Port or IdentityFile.
func hasTopInclude(data []byte, dir string) bool {
	targets := []string{"config.d/*.conf", "~/.ssh/config.d/*.conf", dir + "/config.d/*.conf"}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxConfigBytes)
	for sc.Scan() {
		kw, args := splitLine(sc.Text())
		if kw == "" {
			continue
		}
		return kw == "include" && len(args) > 0 && slices.Contains(targets, args[0])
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
