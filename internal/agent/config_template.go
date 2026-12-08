package agent

// GET /api/config-template serves the mode, model and output style catalog from kiro-cli's
// session-less _kiro/config/template, with an engine call.

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/go/httpserver/v2"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/modeltext"
	"github.com/cplieger/marotte/internal/translate"
)

// The client's CATALOG_REQUEST_TIMEOUT_MS (static-src/model-catalog.ts) must stay longer: move them
// together.
const configTemplateTimeout = 45 * time.Second

// workspaceAgentsTimeout bounds the custom-agent read, which has a fallback (the base modes), so an unreadable
// getState never holds the catalog to configTemplateTimeout: KAS waits up to 10 s on the identity per getState,
// and this covers one unreadable answer, the 1 s retry delay and a second attempt.
const workspaceAgentsTimeout = 25 * time.Second

// The model catalog is the "model" entry.
type kasConfigTemplate struct {
	Modes struct {
		AvailableModes []kasModeInfo `json:"availableModes"`
	} `json:"modes"`
	ConfigOptions []kasConfigOption `json:"configOptions"`
}

type kasModeInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Meta        struct {
		Kiro struct {
			Source string `json:"source"`
		} `json:"kiro"`
	} `json:"_meta"`
}

type kasConfigOption struct {
	ID           string            `json:"id"`
	CurrentValue json.RawMessage   `json:"currentValue"`
	Options      []kasConfigChoice `json:"options"`
}

type kasConfigChoice struct {
	Value       string            `json:"value"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Options     []kasConfigChoice `json:"options"` // grouped selects nest
	// Meta is the shared model-choice block, which carries each model's own effort tiers.
	Meta marotte.ModelChoiceMeta `json:"_meta"`
}

type configTemplateAssembly struct {
	// advertised is every model the template offers, hidden ones included, which Models drops.
	advertised         []marotte.SessionModel
	response           marotte.ConfigTemplateResponse
	modelOptionPresent bool
}

// handleConfigTemplate serves GET /api/config-template: always 200 with non-null lists, and
// ConfigTemplateResponse.catalog says which outcome produced them. A live session's lists win
// over the template, and the custom agents KAS would load for the workspace are merged over
// either, so the picker lists them before any session has run.
func (rt *Runtime) handleConfigTemplate(w http.ResponseWriter, r *http.Request) {
	u := rt.engine
	cctx, cancel := context.WithTimeout(r.Context(), configTemplateTimeout)
	defer cancel()
	// No early return: a template outage still serves the live catalog.
	out := readTemplate(cctx, u)
	modes, models, stamp, live := rt.catalog.templateStamped(out.advertised)
	if len(modes) > 0 {
		out.response.Modes = modes
	}
	out.response.Modes = mergeCustomAgents(out.response.Modes, workspaceAgents(cctx, u, rt.lifecycle.workDir))
	if live {
		out.response.Models, out.modelOptionPresent = models, true
		out.response.ModelsAllHidden = len(models) == 0
		if models == nil {
			out.response.Models = []marotte.SessionModel{}
		}
	}
	// One read for both lists and their version.
	stamp.Epoch = rt.Epoch()
	out.response.Subject = stamp
	httpserver.WriteJSON(w, withCatalogVerdict(out))
}

// readTemplate reads and decodes `_kiro/config/template`; a failed read or decode is an
// unavailable catalog with its reason.
func readTemplate(ctx context.Context, o *engineOwner) *configTemplateAssembly {
	raw, err := o.configTemplateRaw(ctx)
	if err != nil {
		slog.Warn("config template failed", rpcFailureAttrs(err)...)
		return unavailableTemplate(marotte.CatalogReasonRPC)
	}
	var tpl kasConfigTemplate
	if uErr := json.Unmarshal(raw, &tpl); uErr != nil {
		slog.Warn("config template decode failed", "error", uErr)
		return unavailableTemplate(marotte.CatalogReasonDecode)
	}
	return templateToResponse(&tpl)
}

// servedModels is the model list GET /api/config-template serves, and false when that read
// has no catalog to serve (CatalogReady unmet). The template is read only when no session has
// reported a live list, since the live one wins.
func (rt *Runtime) servedModels(ctx context.Context) ([]marotte.SessionModel, bool) {
	if _, models, _, live := rt.catalog.liveStamped(); live {
		return models, true
	}
	cctx, cancel := context.WithTimeout(ctx, configTemplateTimeout)
	defer cancel()
	read := readTemplate(cctx, rt.engine)
	rt.catalog.setTemplate(read.advertised)
	// A session can have advertised its list during the read; the live one wins.
	if _, models, _, live := rt.catalog.liveStamped(); live {
		return models, true
	}
	out := withCatalogVerdict(read)
	return out.Models, out.Catalog == marotte.CatalogReady
}

// ServedModelIDs is every model id the account is advertised, the ones the picker hides included, from the live
// catalog, else the template read within doorCatalogWait; false when neither answers. The session door and
// Settings both judge a saved model by it, so they agree, and neither waits on a slow template.
func (rt *Runtime) ServedModelIDs(ctx context.Context) ([]string, bool) {
	if ids := rt.catalog.servedIDs(); len(ids) > 0 {
		return ids, true
	}
	cctx, cancel := context.WithTimeout(ctx, doorCatalogWait)
	defer cancel()
	out := readTemplate(cctx, rt.engine)
	rt.catalog.setTemplate(out.advertised)
	if ids := rt.catalog.servedIDs(); len(ids) > 0 {
		return ids, true
	}
	if withCatalogVerdict(out).Catalog != marotte.CatalogReady {
		return nil, false
	}
	return sessionModelIDs(out.advertised), true
}

// sessionModelIDs is the non-empty ids of models, in order.
func sessionModelIDs(models []marotte.SessionModel) []string {
	out := make([]string, 0, len(models))
	for i := range models {
		if id := models[i].ID; id != "" {
			out = append(out, id)
		}
	}
	return out
}

// workspaceAgents is KAS's custom-agent list for workDir, or nil when getState fails within
// workspaceAgentsTimeout: the catalog then serves its base modes alone, under the same verdict.
func workspaceAgents(ctx context.Context, o *engineOwner, workDir string) []marotte.SessionMode {
	ctx, cancel := context.WithTimeout(ctx, workspaceAgentsTimeout)
	defer cancel()
	raw, err := o.workspaceConfigurationRaw(ctx, []string{workDir})
	if err != nil {
		slog.Warn("workspace configuration failed", rpcFailureAttrs(err)...)
		return nil
	}
	agents, ok := translate.DecodeCustomAgents(raw)
	if !ok {
		slog.Warn("workspace configuration decode failed")
	}
	return agents
}

// mergeCustomAgents lays agents over base: an agent replaces the base mode of its id in place and
// names that mode's source in Shadows when it differs from its own, and a new id is appended.
// A base mode with no source is bundled, as the template reports the built-in ones.
func mergeCustomAgents(base, agents []marotte.SessionMode) []marotte.SessionMode {
	out := slices.Clone(base)
	for _, a := range agents {
		i := slices.IndexFunc(out, func(m marotte.SessionMode) bool { return m.ID == a.ID })
		if i < 0 {
			out = append(out, a)
			continue
		}
		replaced := cmp.Or(out[i].Source, "bundled")
		if replaced != a.Source {
			a.Shadows = replaced
		}
		out[i] = a
	}
	return out
}

// withCatalogVerdict is the only conversion from an assembled catalog to its response. A live
// model list is ready without template defaults; when the list is empty, the model option's
// presence separates filtered entries from an omitted catalog.
func withCatalogVerdict(out *configTemplateAssembly) marotte.ConfigTemplateResponse {
	response := out.response
	switch {
	case len(response.Models) > 0 || out.modelOptionPresent:
		response.Catalog = marotte.CatalogReady
	case response.CatalogReason != "":
		response.Catalog = marotte.CatalogUnavailable
	default:
		response.Catalog = marotte.CatalogEmpty
	}
	return response
}

// unavailableTemplate is the one body for a read that produced no catalog, arrays non-null.
func unavailableTemplate(reason marotte.CatalogReason) *configTemplateAssembly {
	return &configTemplateAssembly{response: marotte.ConfigTemplateResponse{
		CatalogReason: reason,
		Modes:         []marotte.SessionMode{},
		Models:        []marotte.SessionModel{},
		OutputStyles:  []marotte.OutputStyle{},
	}}
}

// templateToResponse flattens the template into the client catalog: modes with their source tag,
// models with the per-session [Deprecated]/[Legacy] filtering, and the output styles. No live
// session reports output styles, so the template is their only source.
func templateToResponse(tpl *kasConfigTemplate) *configTemplateAssembly {
	modes := make([]marotte.SessionMode, 0, len(tpl.Modes.AvailableModes))
	for i := range tpl.Modes.AvailableModes {
		m := &tpl.Modes.AvailableModes[i]
		if m.ID == "" {
			continue
		}
		modes = append(modes, marotte.SessionMode{
			ID:          m.ID,
			Name:        m.Name,
			Description: m.Description,
			Source:      m.Meta.Kiro.Source,
		})
	}
	out := &configTemplateAssembly{response: marotte.ConfigTemplateResponse{
		Modes:        modes,
		Models:       []marotte.SessionModel{},
		OutputStyles: []marotte.OutputStyle{},
	}}
	for i := range tpl.ConfigOptions {
		opt := &tpl.ConfigOptions[i]
		switch opt.ID {
		case marotte.ConfigOptionModel:
			out.modelOptionPresent = true
			_ = json.Unmarshal(opt.CurrentValue, &out.response.DefaultModel) // string; ignore non-string
			out.advertised = flattenTemplateModels(opt.Options)
			out.response.Models = slices.DeleteFunc(slices.Clone(out.advertised), func(m marotte.SessionModel) bool {
				return modeltext.Hidden(m.Description)
			})
			out.response.ModelsAllHidden = len(out.advertised) > 0 && len(out.response.Models) == 0
		case marotte.ConfigOptionOutputStyle:
			out.response.OutputStyles = templateOutputStyles(opt.Options)
		}
	}
	return out
}

func templateOutputStyles(choices []kasConfigChoice) []marotte.OutputStyle {
	out := make([]marotte.OutputStyle, 0, len(choices))
	for i := range choices {
		c := &choices[i]
		if c.Value == "" {
			continue
		}
		out = append(out, marotte.OutputStyle{ID: c.Value, Name: c.Name, Description: c.Description})
	}
	return out
}

// flattenTemplateModels converts the model select's choices (flat or grouped) into the domain catalog, hidden-tagged
// entries included.
func flattenTemplateModels(choices []kasConfigChoice) []marotte.SessionModel {
	out := make([]marotte.SessionModel, 0, len(choices))
	for i := range choices {
		c := &choices[i]
		if len(c.Options) > 0 {
			out = append(out, flattenTemplateModels(c.Options)...)
			continue
		}
		if c.Value == "" {
			continue
		}
		out = append(out, c.Meta.SessionModel(c.Value, c.Name, c.Description))
	}
	return out
}
