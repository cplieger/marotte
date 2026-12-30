package sshhosts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
)

// errConfigMismatch is a host ssh would not reach as marotte lists it, so a scan, pin or check would test another
// host or a file the agent's ssh never reads.
var errConfigMismatch = errors.New("ssh would not use this host as marotte lists it")

// maxHops bounds a jump chain; a longer one is cut there.
const maxHops = 8

// configMismatchError names each field ssh resolves differently.
type configMismatchError struct {
	Fields []httpreply.FieldError
}

func (e *configMismatchError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Field+": "+f.Error)
	}
	return errConfigMismatch.Error() + ": " + strings.Join(parts, "; ")
}

func (*configMismatchError) Unwrap() error { return errConfigMismatch }

// requireAlias is the gate before any network operation: both config files are regular, alias is listed, and a
// managed alias is read through the top Include with an effective mapping equal to its row. It answers
// errUnknownAlias, errConfigUnreadable, a *configMismatchError or a walk refusal.
func (s *Service) requireAlias(ctx context.Context, alias string) error {
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	if root == nil {
		return errUnknownAlias
	}
	defer root.Close()
	st := s.load(ctx, root)
	if err := st.unreadable(); err != nil {
		return err
	}
	i, managed := findAlias(st.managed, alias)
	if !managed {
		if _, ok := findAlias(st.hand, alias); ok {
			return nil
		}
		return errUnknownAlias
	}
	return s.activeMapping(ctx, root, &st.managed[i])
}

// activeMapping refuses a managed host ssh does not resolve to its row in the current tree.
func (s *Service) activeMapping(ctx context.Context, root *os.Root, h *Host) error {
	data, _, err := readConfigFile(ctx, root, configName)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", errConfigUnreadable, configName, err)
	}
	if !hasTopInclude(data, s.dir) {
		return &configMismatchError{Fields: []httpreply.FieldError{{Field: "include", Error: "~/.ssh/config does not start with " + includeLine}}}
	}
	snap, g, err := s.evalTree(ctx, nil, h.Alias)
	if err != nil {
		return err
	}
	winner := func(kw string) string { return snap.winnerFile(h.Alias, kw, s.dir) }
	if fields := mappingMismatches(h, g, filepath.Dir(s.dir), winner); len(fields) > 0 {
		return &configMismatchError{Fields: fields}
	}
	return nil
}

// resolveGated resolves alias and refuses a destination or jump host whose user known-hosts list leaves out
// ~/.ssh/known_hosts: a pin Trust appends there would never be read by the agent's ssh.
func (s *Service) resolveGated(ctx context.Context, alias string) (resolved, error) {
	r, err := s.resolve(ctx, alias)
	if err != nil {
		return resolved{}, err
	}
	personal := s.dir + "/" + knownHostsName
	if !slices.Contains(r.userKH, personal) {
		return resolved{}, foreignKnownHosts(alias, r.userKH)
	}
	hops := map[string]gValues{}
	eval := func(ctx context.Context, host string) (gValues, bool) {
		if g, ok := hops[host]; ok {
			return g, true
		}
		rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
		defer cancel()
		out, err := s.runner.Run(rctx, &Cmd{Bin: binSSH, Args: []string{"-F", s.configPath(), "-G", "--", host}})
		if err != nil || out.Exit != 0 || out.Truncated {
			return gValues{}, false
		}
		hops[host] = parseGValues(out.Stdout)
		return hops[host], true
	}
	for _, hop := range jumpChain(ctx, r.jump, eval) {
		g, ok := eval(ctx, hop)
		if !ok {
			continue
		}
		if list := strings.Fields(g.values[kwUserKH]); !slices.Contains(list, personal) {
			return resolved{}, foreignKnownHosts(hop, list)
		}
	}
	return r, nil
}

func foreignKnownHosts(host string, list []string) error {
	msg := textsafe.SanitizeSingleLineBounded("ssh reads "+strings.Join(list, " ")+" for "+host+", not ~/.ssh/known_hosts", maxDetailBytes)
	return &configMismatchError{Fields: []httpreply.FieldError{{Field: kwUserKH, Error: msg}}}
}

// jumpChain is every host a connection whose effective proxyjump is spec passes through. Of a list h1,…,hn only
// h1's own ProxyJump continues the chain: native ssh starts the child for hn with -J h1,…,h(n−1), and that
// command-line jump overrides every other hop's setting. A host eval cannot resolve ends the chain, since ssh
// cannot connect through it either.
func jumpChain(ctx context.Context, spec string, eval func(context.Context, string) (gValues, bool)) []string {
	var chain []string
	for spec != "" && spec != sshNone && len(chain) < maxHops {
		hops := strings.Split(spec, ",")
		first := hopHost(hops[0])
		seen := slices.Contains(chain, first)
		for _, h := range hops {
			chain = append(chain, hopHost(h))
		}
		if seen {
			break
		}
		g, ok := eval(ctx, first)
		if !ok {
			break
		}
		spec = g.values[kwProxyJump]
	}
	return chain
}

// hopHost is the host of one ProxyJump element, [ssh://][user@]host[:port] with host bracketed when it is IPv6.
func hopHost(spec string) string {
	spec = strings.TrimPrefix(spec, "ssh://")
	if i := strings.LastIndexByte(spec, '@'); i >= 0 {
		spec = spec[i+1:]
	}
	if rest, ok := strings.CutPrefix(spec, "["); ok {
		host, _, _ := strings.Cut(rest, "]")
		return host
	}
	host, _, _ := strings.Cut(spec, ":")
	return host
}

// copiesEval resolves a host over c, the proposed or current tree.
func (s *Service) copiesEval(c *snapCopies) func(context.Context, string) (gValues, bool) {
	return func(ctx context.Context, host string) (gValues, bool) {
		g, err := c.evalAlias(ctx, s.runner, host)
		return g, err == nil
	}
}

// jumpUsers are the listed hosts other than alias whose effective jump chain in the current tree reaches alias,
// directly or through hosts marotte does not list.
func (s *Service) jumpUsers(ctx context.Context, alias string, st *state) ([]string, error) {
	snap, err := walkSnapshot(ctx, s.walkInput(nil))
	if err != nil {
		return nil, s.relativeFile(err)
	}
	c, err := snap.copies()
	if err != nil {
		return nil, err
	}
	defer c.close()
	eval := s.copiesEval(c)
	var users []string
	listed := slices.Concat(st.managed, st.hand)
	for i := range listed {
		name := listed[i].Alias
		if name == alias {
			continue
		}
		if g, ok := eval(ctx, name); ok && slices.Contains(jumpChain(ctx, g.values[kwProxyJump], eval), alias) {
			users = append(users, name)
		}
	}
	return users, nil
}
