package sshhosts

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/httpreply"
)

var (
	errOverridden = errors.New("another ssh config line overrides this host")
	// errThirdMapping is an intermediate tree mapping the alias to values neither the row nor the current tree has.
	errThirdMapping = errors.New("until the Include line is on top of ~/.ssh/config, ssh would map this host to values marotte never checked")
)

// overriddenError is a Save whose proposed tree maps the alias to other values than the row; Fields names each.
type overriddenError struct {
	Fields []httpreply.FieldError
}

func (e *overriddenError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Field+": "+f.Error)
	}
	return errOverridden.Error() + ": " + strings.Join(parts, "; ")
}

func (e *overriddenError) Unwrap() error { return errOverridden }

// walkInput is the walk of this Service's tree with overlay standing in for files not yet published.
func (s *Service) walkInput(overlay map[string][]byte) *walkInput {
	return &walkInput{
		Overlay: overlay, NSS: s.nss, Home: filepath.Dir(s.dir), Dir: s.dir, System: s.system,
		SystemDir: filepath.Dir(s.system), UID: s.uid,
	}
}

// evalTree walks the tree with overlay and evaluates alias over its copies.
func (s *Service) evalTree(ctx context.Context, overlay map[string][]byte, alias string) (*snapshot, gValues, error) {
	snap, g, _, err := s.evalTreeChain(ctx, overlay, alias)
	return snap, g, err
}

// evalTreeChain is evalTree with alias's effective jump chain in the same tree.
func (s *Service) evalTreeChain(ctx context.Context, overlay map[string][]byte, alias string) (*snapshot, gValues, []string, error) {
	snap, err := walkSnapshot(ctx, s.walkInput(overlay))
	if err != nil {
		return nil, gValues{}, nil, s.relativeFile(err)
	}
	c, err := snap.copies()
	if err != nil {
		return nil, gValues{}, nil, err
	}
	defer c.Close()
	g, err := c.evalAlias(ctx, s.runner, alias)
	if err != nil {
		return nil, gValues{}, nil, err
	}
	return snap, g, jumpChain(ctx, g.values[kwProxyJump], s.copiesEval(c)), nil
}

// checkProposed is Save step 2: the tree as it will be, with managed at marotte.conf and t at config when the
// Include is missing (t nil when it is present), must map h's alias to h. With t set, the intermediate tree that
// exists between the two publications (the original config with only managed overlaid) must map it to h or to what
// the current tree already gives, else the Save stops before either publication.
// It returns the proposed tree's snapshot, which the re-check before each publication compares against.
func (s *Service) checkProposed(ctx context.Context, h *Host, overlay map[string][]byte) (*snapshot, error) {
	managedPath := s.dir + "/" + managedName
	snap, g, chain, err := s.evalTreeChain(ctx, overlay, h.Alias)
	if err != nil {
		return nil, err
	}
	home := filepath.Dir(s.dir)
	winner := func(kw string) string { return snap.winnerFile(h.Alias, kw, s.dir) }
	if fields := mappingMismatches(h, g, home, winner); len(fields) > 0 {
		return nil, &overriddenError{Fields: fields}
	}
	if slices.Contains(chain, h.Alias) {
		return nil, &invalidError{Fields: []httpreply.FieldError{{Field: "proxy_jump", Error: "jumps back to " + h.Alias}}}
	}
	if len(overlay) == 1 {
		return snap, nil
	}
	_, mid, err := s.evalTree(ctx, map[string][]byte{managedPath: overlay[managedPath]}, h.Alias)
	if err != nil {
		return nil, err
	}
	if len(mappingMismatches(h, mid, home, func(string) string { return "" })) == 0 {
		return snap, nil
	}
	_, cur, err := s.evalTree(ctx, nil, h.Alias)
	if err != nil {
		return nil, err
	}
	if sameMapping(mid, cur) {
		return snap, nil
	}
	return nil, &includeError{Err: errIncludeMissing, Cause: errThirdMapping, Step: stepNone}
}

// proposedOverlay is the proposed bytes by path: managed at marotte.conf, and t at config when the Include is
// missing (t nil when it is present).
func (s *Service) proposedOverlay(managed, t []byte) map[string][]byte {
	overlay := map[string][]byte{s.dir + "/" + managedName: managed}
	if t != nil {
		overlay[s.dir+"/"+configName] = t
	}
	return overlay
}

// walkProposed is Remove step 3: the tree with managed at marotte.conf must walk as a Save's does; no row remains
// to evaluate.
func (s *Service) walkProposed(ctx context.Context, overlay map[string][]byte) (*snapshot, error) {
	snap, err := walkSnapshot(ctx, s.walkInput(overlay))
	return snap, s.relativeFile(err)
}

// verifySaved is Save step 5: the published tree, walked again, must map h's alias to h.
func (s *Service) verifySaved(ctx context.Context, h *Host) Verification {
	snap, g, err := s.evalTree(ctx, nil, h.Alias)
	if ur, ok := errors.AsType[*unreadableFileError](err); ok {
		return Verification{State: VerificationUnverified, File: ur.File, Reason: VerificationUnreadable}
	}
	if un, ok := errors.AsType[*unsupportedError](err); ok {
		return Verification{State: VerificationUnverified, File: un.File, Reason: VerificationUnreadable}
	}
	if err != nil {
		s.logger.Warn("ssh: could not evaluate the saved host", "alias", h.Alias, "error", err)
		return Verification{State: VerificationUnverified, Reason: VerificationUnevaluated}
	}
	var file string
	winner := func(kw string) string {
		f := snap.winnerFile(h.Alias, kw, s.dir)
		if file == "" {
			file = f
		}
		return f
	}
	if len(mappingMismatches(h, g, filepath.Dir(s.dir), winner)) > 0 {
		return Verification{State: VerificationUnverified, File: file, Reason: VerificationInterference}
	}
	return Verification{State: VerificationVerified}
}

// setMappings fills Mapping on every managed host from one walk of the current tree, the walk Save step 5 does,
// so a mapping Save could not confirm, or a file added since, shows after a reload.
func (s *Service) setMappings(ctx context.Context, hosts []Host) {
	if !slices.ContainsFunc(hosts, func(h Host) bool { return !h.HandWritten }) {
		return
	}
	snap, c, detail := s.currentCopies(ctx)
	if c == nil {
		for i := range hosts {
			if !hosts[i].HandWritten {
				hosts[i].Mapping, hosts[i].MappingDetail = MappingUnverified, detail
			}
		}
		return
	}
	defer c.Close()
	for i := range hosts {
		if !hosts[i].HandWritten {
			s.setMapping(ctx, snap, c, &hosts[i])
		}
	}
}

// currentCopies walks the current tree and copies it, or says why it could not, for a reader.
func (s *Service) currentCopies(ctx context.Context) (*snapshot, *snapCopies, string) {
	const failed = "marotte could not read ssh's config"
	snap, err := walkSnapshot(ctx, s.walkInput(nil))
	if err != nil {
		err = s.relativeFile(err)
		if ur, ok := errors.AsType[*unreadableFileError](err); ok {
			return nil, nil, "marotte cannot read " + ur.File
		}
		if un, ok := errors.AsType[*unsupportedError](err); ok {
			return nil, nil, "marotte cannot evaluate " + un.File
		}
		s.logger.Warn("ssh: could not walk the config", "error", err)
		return nil, nil, failed
	}
	c, err := snap.copies()
	if err != nil {
		s.logger.Warn("ssh: could not copy the config", "error", err)
		return nil, nil, failed
	}
	return snap, c, ""
}

// raceMapping fills a race_stopped error with h's mapping in the tree the editor left, so the answer says whether
// ssh uses the published marotte.conf.
func (s *Service) raceMapping(ctx context.Context, h *Host, err error) {
	ie, ok := errors.AsType[*includeError](err)
	if !ok || ie.Step != stepRaceStopped {
		return
	}
	observed := []Host{*h}
	s.setMappings(ctx, observed)
	ie.Mapping, ie.MappingDetail = observed[0].Mapping, observed[0].MappingDetail
}

// setMapping evaluates h's alias over c and compares it with h's row.
func (s *Service) setMapping(ctx context.Context, snap *snapshot, c *snapCopies, h *Host) {
	g, err := c.evalAlias(ctx, s.runner, h.Alias)
	if err != nil {
		s.logger.Warn("ssh: could not evaluate a managed host", "alias", h.Alias, "error", err)
		h.Mapping, h.MappingDetail = MappingUnverified, "ssh -G failed"
		return
	}
	winner := func(kw string) string { return snap.winnerFile(h.Alias, kw, s.dir) }
	fields := mappingMismatches(h, g, filepath.Dir(s.dir), winner)
	if len(fields) == 0 {
		h.Mapping = MappingVerified
		return
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, f.Field+": "+f.Error)
	}
	h.Mapping, h.MappingDetail = MappingOverridden, strings.Join(parts, "; ")
}

// mappingKeywords are the -G keywords the mapping rule compares, besides the identityfile list.
var mappingKeywords = []string{kwHostName, kwUser, kwPort, "identitiesonly", "identityagent", "proxyjump"}

// sameMapping reports whether a and b give the alias the same mapping-rule values.
func sameMapping(a, b gValues) bool {
	for _, kw := range mappingKeywords {
		if a.values[kw] != b.values[kw] {
			return false
		}
	}
	return slices.Equal(a.identities, b.identities)
}

// relativeFile rewrites the file a walk refusal names to its path relative to ~/.ssh when it lies there, the form
// every answer uses; a file elsewhere, such as the system ssh_config, keeps its absolute path.
func (s *Service) relativeFile(err error) error {
	if un, ok := errors.AsType[*unsupportedError](err); ok {
		un.File = s.rel(un.File)
	}
	if ur, ok := errors.AsType[*unreadableFileError](err); ok {
		ur.File = s.rel(ur.File)
	}
	return err
}

// rel is p relative to ~/.ssh when it lies there, else p.
func (s *Service) rel(p string) string {
	if r, ok := strings.CutPrefix(p, s.dir+"/"); ok {
		return r
	}
	return p
}
