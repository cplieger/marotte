package sshhosts

import (
	"context"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/cplieger/marotte/internal/httpreply"
	"golang.org/x/sys/unix"
)

// snapCopies is a snapshot's memfd copy set: one copy per walked file, each Include line pointing at the copies of
// the files it matched, and eval.conf, the one file every -G of the operation reads.
type snapCopies struct {
	fds  []int
	eval int
}

// copies writes the memfd copy set of s. Every copy is 0600 and owned by marotte, so ssh's mode check passes on it;
// the walk already applied that rule to the originals.
func (s *snapshot) copies() (*snapCopies, error) {
	c := &snapCopies{fds: make([]int, 0, len(s.files)), eval: -1}
	byLine := map[[2]int][]int{}
	for i := range s.includes {
		inc := &s.includes[i]
		key := [2]int{inc.File, inc.Line}
		byLine[key] = append(byLine[key], inc.Matches...)
	}
	for i := range s.files {
		// An empty copy first, so every file's descriptor is known before any Include line names it.
		fd, err := memfdCopy("marotte-snap-"+strconv.Itoa(i)+".conf", nil)
		if err != nil {
			c.Close()
			return nil, err
		}
		c.fds = append(c.fds, fd)
	}
	texts := make([][]byte, len(s.files))
	for i := range s.files {
		texts[i] = c.rewrite(i, s.files[i].Data, byLine)
		if err := writeAll(c.fds[i], texts[i]); err != nil {
			c.Close()
			return nil, err
		}
	}
	// Match all restores the active state a fresh file starts with, so a trailing Host block of the user file does
	// not capture the system lines, and both tops sit at depth 0 as they do natively.
	var eval []byte
	if s.userTop >= 0 {
		eval = append(eval, texts[s.userTop]...)
	}
	eval = append(eval, "\nMatch all\n"...)
	if s.systemTop >= 0 {
		eval = append(eval, texts[s.systemTop]...)
	}
	fd, err := memfdCopy("marotte-eval.conf", eval)
	if err != nil {
		c.Close()
		return nil, err
	}
	c.eval = fd
	return c, nil
}

// rewrite is file i's bytes with each Include line replaced, at its position, by one Include per matched file's
// copy, in glob order. An Include that matched nothing becomes an empty line, so line numbers stay the same.
func (c *snapCopies) rewrite(i int, data []byte, byLine map[[2]int][]int) []byte {
	lines := strings.Split(string(data), "\n")
	for n := range lines {
		matches, ok := byLine[[2]int{i, n + 1}]
		if !ok {
			continue
		}
		parts := make([]string, 0, len(matches))
		for _, m := range matches {
			parts = append(parts, `Include "`+procFdPath(c.fds[m])+`"`)
		}
		lines[n] = strings.Join(parts, "\n")
	}
	return []byte(strings.Join(lines, "\n"))
}

// evalPath is eval.conf's name to a child of this process.
func (c *snapCopies) evalPath() string { return procFdPath(c.eval) }

// Close closes every copy.
func (c *snapCopies) Close() {
	for _, fd := range c.fds {
		_ = unix.Close(fd)
	}
	c.fds = nil
	if c.eval >= 0 {
		_ = unix.Close(c.eval)
		c.eval = -1
	}
}

// evalAlias is ssh -G for alias over the copies, in dir (nil: the server's directory): ssh's keyword lines, the
// first value of each and every identityfile in order.
func (c *snapCopies) evalAlias(ctx context.Context, runner Runner, dir *os.File, alias string) (gValues, error) {
	rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	out, err := runner.Run(rctx, &Cmd{Bin: binSSH, Args: []string{"-F", c.evalPath(), "-G", "--", alias}, Dir: dir})
	if err != nil {
		if timedOut, ferr := runFailure(ctx, err); !timedOut {
			return gValues{}, ferr
		}
		return gValues{}, fmt.Errorf("%w: ssh -G timed out", errResolveFailed)
	}
	if out.Exit != 0 || out.Truncated {
		return gValues{}, fmt.Errorf("%w: ssh -G exited %d: %s", errResolveFailed, out.Exit, lastLine(out.Stderr))
	}
	return parseGValues(out.Stdout), nil
}

// gValues is ssh -G's output: the first value of each keyword and the whole identityfile list.
type gValues struct {
	values     map[string]string
	identities []string
}

func parseGValues(stdout []byte) gValues {
	g := gValues{values: map[string]string{}}
	for line := range strings.SplitSeq(string(stdout), "\n") {
		kw, v, ok := strings.Cut(strings.TrimRight(line, "\r"), " ")
		if !ok {
			continue
		}
		if kw == kwIdentityFile {
			g.identities = append(g.identities, v)
		}
		if _, dup := g.values[kw]; !dup {
			g.values[kw] = v
		}
	}
	return g
}

// expandIdentityPath is an identityfile value as ssh opens it for this account: a leading ~/ is the home and %% a
// percent. Any other token depends on the connection, so ok is false and the value never equals a managed path.
func expandIdentityPath(v, home string) (string, bool) {
	if strings.HasPrefix(v, "~/") {
		v = home + v[1:]
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] != '%' {
			b.WriteByte(v[i])
			continue
		}
		if i+1 < len(v) && v[i+1] == '%' {
			b.WriteByte('%')
			i++
			continue
		}
		return "", false
	}
	if strings.Contains(v, "${") {
		return "", false
	}
	return b.String(), true
}

// mappingField is one field of the mapping rule: the row's field name, ssh's keyword and the value the row needs.
type mappingField struct {
	field, keyword, want string
}

// mappingMismatches compares ssh's evaluation of h's alias with h by the mapping rule. Each differing field names
// the value ssh uses and the file that set it, found by winner.
func mappingMismatches(h *Host, g gValues, home string, winner func(keyword string) string) []httpreply.FieldError {
	var out []httpreply.FieldError
	add := func(field, keyword, got string) {
		msg := "ssh uses " + got
		if got == "" {
			msg = "ssh sets no " + keyword
		}
		if f := winner(keyword); f != "" {
			msg += " from " + f
		}
		out = append(out, httpreply.FieldError{Field: field, Error: msg})
	}
	if got := g.values[kwHostName]; !strings.EqualFold(got, h.HostName) {
		add("hostname", kwHostName, got)
	}
	for _, f := range []mappingField{
		{kwUser, kwUser, h.User},
		{kwPort, kwPort, strconv.Itoa(h.Port)},
		{"key", "identitiesonly", "yes"},
		{"key", "identityagent", sshNone},
	} {
		if got := g.values[f.keyword]; got != f.want {
			add(f.field, f.keyword, f.keyword+" "+got)
		}
	}
	if !identityListIs(g.identities, h.IdentityFile, home) {
		add("key", kwIdentityFile, kwIdentityFile+" "+strings.Join(g.identities, ", "))
	}
	if got := g.values["proxyjump"]; got != h.ProxyJump {
		if got == "" {
			add("proxy_jump", "proxyjump", "")
		} else {
			add("proxy_jump", "proxyjump", "proxyjump "+got)
		}
	}
	return out
}

func identityListIs(list []string, want, home string) bool {
	if len(list) != 1 {
		return false
	}
	got, ok := expandIdentityPath(list[0], home)
	return ok && got == want
}

// winnerFile is the path, relative to dir when under it, of the first line in ssh's reading order that sets keyword
// for alias, or "" when no file does. ssh keeps the first value it reads; a Match line counts as active, since the
// -G that found the difference already decided which block applied.
func (s *snapshot) winnerFile(alias, keyword, dir string) string {
	w := winnerSearch{snap: s, alias: alias, keyword: keyword, includes: map[[2]int][]int{}}
	for i := range s.includes {
		inc := &s.includes[i]
		key := [2]int{inc.File, inc.Line}
		w.includes[key] = append(w.includes[key], inc.Matches...)
	}
	found := ""
	for _, top := range []int{s.userTop, s.systemTop} {
		if top < 0 {
			continue
		}
		if found = w.file(top, 0, true); found != "" {
			break
		}
	}
	if rel, ok := strings.CutPrefix(found, dir+"/"); ok {
		return rel
	}
	return found
}

// winnerSearch is one winnerFile search; includes maps a (file, line) to the files its Include matched.
type winnerSearch struct {
	snap           *snapshot
	includes       map[[2]int][]int
	alias, keyword string
}

// file is the path of the first line of file i, or of a file it includes, that sets the keyword for the alias. An
// included file starts in its Include line's state, as readconf.c passes activep down.
func (w *winnerSearch) file(i, depth int, active bool) string {
	if depth > maxIncludeDepth {
		return ""
	}
	for n, line := range strings.Split(string(w.snap.files[i].Data), "\n") {
		kw, args, ok := splitLine(line)
		switch {
		case !ok || kw == "":
		case kw == kwHost:
			active = hostLineMatches(args, w.alias)
		case kw == kwMatch:
			active = true
		case kw == kwInclude:
			for _, m := range w.includes[[2]int{i, n + 1}] {
				if p := w.file(m, depth+1, active); p != "" {
					return p
				}
			}
		case active && kw == w.keyword:
			return w.snap.files[i].Path
		}
	}
	return ""
}

// hostLineMatches is ssh's Host line rule: any pattern matching alias, none negated.
func hostLineMatches(patterns []string, alias string) bool {
	matched := false
	for _, p := range patterns {
		neg := strings.HasPrefix(p, "!")
		p = strings.TrimPrefix(p, "!")
		if ok, _ := path.Match(strings.ToLower(p), strings.ToLower(alias)); ok || p == "*" {
			if neg {
				return false
			}
			matched = true
		}
	}
	return matched
}
