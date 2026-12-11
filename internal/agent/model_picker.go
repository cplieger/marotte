package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// modelPickerKRNs is each picker list's setting, by list name.
var modelPickerKRNs = map[string]string{
	marotte.ModelPickerHidden: "krn:::setting/modelPickerHidden",
	marotte.ModelPickerOrder:  "krn:::setting/modelPickerOrder",
}

// modelPickerUpdateReq carries exactly one of the account's picker lists, whole.
type modelPickerUpdateReq struct {
	Hidden *[]string `json:"hidden"`
	Order  *[]string `json:"order"`
}

// handleModelPicker serves PUT /api/model-picker {hidden} or {order}: it writes that list at the account's layer
// and answers the row KAS composes from it. KAS refuses the write while it does not hold the account's picker.
func (st *Settings) handleModelPicker(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		httpreply.MethodNotAllowed(w, http.MethodPut)
		return
	}
	var body modelPickerUpdateReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if (body.Hidden == nil) == (body.Order == nil) {
		httpreply.BadRequest(w, "exactly one of hidden or order required")
		return
	}
	list, ids := marotte.ModelPickerHidden, body.Hidden
	if body.Order != nil {
		list, ids = marotte.ModelPickerOrder, body.Order
	}
	if slices.ContainsFunc(*ids, func(id string) bool { return strings.TrimSpace(id) == "" }) {
		httpreply.BadRequest(w, "model ids must not be empty")
		return
	}
	krn := modelPickerKRNs[list]
	st.lifecycle.answerEngineMutation(w, r, engineMutation{
		verb: "model picker", changed: st.announceSettings,
		call: func(ctx context.Context) engineReply { return st.setModelPicker(ctx, krn, *ids) },
	})
}

func (st *Settings) setModelPicker(ctx context.Context, krn string, ids []string) engineReply {
	cctx, cancel := st.engine.stallAware(ctx, memoryCallTimeout)
	defer cancel()
	raw, err := st.engine.configurationSetRaw(cctx, krn, ids, configurationAccountLayer)
	if err != nil {
		return engineReply{err: err, write: func(w http.ResponseWriter) { writeConfigurationSetErr(w, err, "the model list") }}
	}
	var res struct {
		Setting json.RawMessage `json:"setting"`
	}
	_ = json.Unmarshal(raw, &res)
	list, stored, ok := translate.DecodeModelPickerSetting(res.Setting)
	if !ok {
		err := marotte.ErrReplyUndecoded
		return engineReply{err: err, write: func(w http.ResponseWriter) { writeConfigurationSetErr(w, err, "the model list") }, applied: true}
	}
	picker := st.storeModelPicker(list, stored)
	return engineReply{write: func(w http.ResponseWriter) { httpserver.WriteJSON(w, picker) }, applied: true}
}

// storeModelPicker puts a written list in the cached picker, so GET /api/settings answers it before KAS pushes the
// next view, and answers a copy of the whole picker.
func (st *Settings) storeModelPicker(list string, ids []string) *marotte.ModelPicker {
	st.kiroDefaults.mu.Lock()
	if st.kiroDefaults.picker == nil {
		st.kiroDefaults.picker = &marotte.ModelPicker{Hidden: []string{}, Order: []string{}}
	}
	st.kiroDefaults.picker.Set(list, ids)
	st.kiroDefaults.mu.Unlock()
	return st.ModelPicker()
}
