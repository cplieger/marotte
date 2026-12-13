package agent

import (
	"reflect"
	"slices"
	"sync"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/modeltext"
	"github.com/cplieger/marotte/internal/subject"
)

// catalog is the workspace's mode and model catalog as KAS reported it, held once rather than
// per chat; a chat owns only its choice. Mode shadowing arrives already resolved; a client
// must not re-derive it.
type catalog struct {
	// versions holds the `catalog` counter, bumped under mu on any change; nil defaults to a private registry.
	versions *subject.Versions
	modes    []marotte.SessionMode
	models   []marotte.SessionModel
	// template is the config template's list, the metadata lookups' source until a session reports a live list, so
	// they agree with what the picker serves before one does.
	template []marotte.SessionModel
	// advertised is every model the last session advertised, hidden ones included: an entitlement and a model's
	// metadata are read from it, never from models, which drops what the picker hides.
	advertised []marotte.SessionModel
	mu         sync.Mutex
}

// Callers hold mu.
func (c *catalog) registry() *subject.Versions {
	if c.versions == nil {
		c.versions = &subject.Versions{}
	}
	return c.versions
}

// setModes replaces the mode vocabulary, reporting whether it changed. An empty list is
// ignored: session/load routinely omits it, and modes have no repair channel. A Bot's role is dropped first, by id:
// it is one session's agent, not a workspace fact, and KAS reports its source as "bundled".
func (c *catalog) setModes(modes []marotte.SessionMode) bool {
	modes = slices.DeleteFunc(slices.Clone(modes), func(m marotte.SessionMode) bool { return m.ID == marotte.BotRoleID })
	if len(modes) == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Equal(c.modes, modes) {
		return false
	}
	c.modes = modes
	c.registry().BumpCounter(subject.KindCatalog, "")
	return true
}

// SetModels installs an advertised catalog, hidden models included, reporting whether it changed: the picker list
// (hidden ones dropped, modeltext.Hidden) and the served ids change together, so an entitlement is never judged on an
// older catalog than the picker shows. An advertisement whose every model is hidden is installed with an empty picker
// list, and a change to the hidden models alone moves the version too, since it moves the entitlement. Empty is
// ignored as in SetModes.
func (c *catalog) SetModels(advertised []marotte.SessionModel) bool {
	if len(advertised) == 0 {
		return false
	}
	models := slices.DeleteFunc(slices.Clone(advertised), func(m marotte.SessionModel) bool {
		return modeltext.Hidden(m.Description)
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	// DeepEqual: EffortTiers makes SessionModel incomparable.
	if reflect.DeepEqual(c.advertised, advertised) {
		return false
	}
	c.advertised = slices.Clone(advertised)
	c.models = models
	c.registry().BumpCounter(subject.KindCatalog, "")
	return true
}

// setTemplate holds the template's advertised models, hidden ones included, for the lookups and the served ids while
// no live list is known.
func (c *catalog) setTemplate(models []marotte.SessionModel) {
	c.mu.Lock()
	c.setTemplateLocked(models)
	c.mu.Unlock()
}

// setTemplateLocked is setTemplate's body. A changed template moves the `catalog` counter while no live list is
// known: it is then the entitlement Settings judges a saved model by, hidden models included. Caller holds mu.
func (c *catalog) setTemplateLocked(models []marotte.SessionModel) {
	// DeepEqual: EffortTiers makes SessionModel incomparable.
	if len(models) == 0 || reflect.DeepEqual(c.template, models) {
		return
	}
	c.template = slices.Clone(models)
	if len(c.advertised) == 0 {
		c.registry().BumpCounter(subject.KindCatalog, "")
	}
}

// templateStamped installs the template's models as setTemplate does and returns liveStamped's answer under the same
// lock, so a template-only answer carries the stamp of the list it installed, not a later reader's.
func (c *catalog) templateStamped(
	models []marotte.SessionModel,
) (modes []marotte.SessionMode, live []marotte.SessionModel, stamp *marotte.SubjectStamp, isLive bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setTemplateLocked(models)
	return c.liveStampedLocked()
}

// lookupLocked is the list a metadata lookup reads: the live one, else the template's. Caller holds mu.
func (c *catalog) lookupLocked() []marotte.SessionModel {
	if len(c.advertised) > 0 {
		return c.advertised
	}
	return c.template
}

// cold reports whether the catalog holds neither a live list nor the template's, so a metadata lookup knows nothing.
func (c *catalog) cold() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.lookupLocked()) == 0
}

// servedIDs is every model id the last session advertised, nil before one has.
func (c *catalog) servedIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sessionModelIDs(c.advertised)
}

// liveStamped returns both lists with the `catalog` stamp (counter read first) under one lock, and whether a session
// has advertised models: then the picker list is the catalog's answer even when empty, every advertised model hidden.
func (c *catalog) liveStamped() (modes []marotte.SessionMode, models []marotte.SessionModel, stamp *marotte.SubjectStamp, live bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.liveStampedLocked()
}

// liveStampedLocked is liveStamped's body. Caller holds mu.
func (c *catalog) liveStampedLocked() (modes []marotte.SessionMode, models []marotte.SessionModel, stamp *marotte.SubjectStamp, live bool) {
	version, _ := c.registry().Current(subject.KindCatalog, "")
	return slices.Clone(c.modes), slices.Clone(c.models), marotte.NewSubjectStamp(string(subject.KindCatalog), "", version),
		len(c.advertised) > 0
}

// tierKnowledge is how much the catalog knows of a model's effort tiers.
type tierKnowledge int

const (
	// tiersUnknown: the catalog does not list the model, as before any session reports it.
	tiersUnknown tierKnowledge = iota
	// tiersNone: the catalog lists the model with no tiers; KAS drops any effort sent for it.
	tiersNone
	tiersListed
)

// modelTiers is the catalog's account of one model's effort tiers; levels and def are set only
// when known is tiersListed.
type modelTiers struct {
	def    string
	levels []string
	known  tierKnowledge
}

// tiersOf returns the catalog's account of model's effort tiers.
func (c *catalog) tiersOf(model string) modelTiers {
	c.mu.Lock()
	defer c.mu.Unlock()
	return tiersIn(c.lookupLocked(), model)
}

// nameOf is model's display name in the catalog, else its id.
func (c *catalog) nameOf(model string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	models := c.lookupLocked()
	if i := slices.IndexFunc(models, func(m marotte.SessionModel) bool { return m.ID == model }); i >= 0 && models[i].Name != "" {
		return models[i].Name
	}
	return model
}

// tiersIn is models' account of model's effort tiers.
func tiersIn(models []marotte.SessionModel, model string) modelTiers {
	for i := range models {
		m := &models[i]
		switch {
		case m.ID != model:
			continue
		case len(m.EffortTiers) == 0:
			return modelTiers{known: tiersNone}
		}
		return modelTiers{known: tiersListed, levels: slices.Clone(m.EffortTiers), def: m.DefaultEffortLevel}
	}
	return modelTiers{}
}

// thinkingToggleable reports whether the catalog knows the model and lets thinking be turned off.
func (c *catalog) thinkingToggleable(model string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	models := c.lookupLocked()
	for i := range models {
		if models[i].ID == model {
			return models[i].ThinkingToggleable
		}
	}
	return false
}

// thinkingOffCap is the tier list marotte.CapEffortForThinkingOff caps model's xhigh and max
// against; nil (no cap) for an unknown model or one with no lower tier.
func (c *catalog) thinkingOffCap(model string) []marotte.SessionEffortLevel {
	c.mu.Lock()
	defer c.mu.Unlock()
	models := c.lookupLocked()
	for i := range models {
		if models[i].ID == model && models[i].ThinkingOffEffortCap != "" {
			return []marotte.SessionEffortLevel{{ID: models[i].ThinkingOffEffortCap}}
		}
	}
	return nil
}

// effortSchemaPathOf is the path kiro-cli saves model's effort default under, "" when unknown.
func (c *catalog) effortSchemaPathOf(model string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	models := c.lookupLocked()
	for i := range models {
		if models[i].ID == model {
			return models[i].EffortSchemaPath
		}
	}
	return ""
}

// thinkingDefaultOff reports whether the catalog knows the model and defaults its thinking off.
func (c *catalog) thinkingDefaultOff(model string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	models := c.lookupLocked()
	for i := range models {
		if models[i].ID == model {
			return models[i].ThinkingDefaultOff
		}
	}
	return false
}
