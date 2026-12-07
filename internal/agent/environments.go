package agent

// The persistent Kiro sandboxes of the signed-in account: KAS pushes the list (_kiro/environment/changed), marotte
// holds the last one in memory and relays each lifecycle verb as one call on the default engine. KAS validates every
// field and re-reads the list after a verb, so the next changed frame shows its effect.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// environmentCallBudget bounds one sandbox verb, which reaches Kiro's remote-sessions service.
const environmentCallBudget = 30 * time.Second

// keyExecutionEnvironmentID is the param naming the sandbox on every verb.
const keyExecutionEnvironmentID = "executionEnvironmentId"

// maxEnvironmentIDBytes is KAS's bound on an executionEnvironmentId.
const maxEnvironmentIDBytes = 128

// environmentList is the last pushed view; before the first push it reads as loading.
type environmentList struct {
	view marotte.EnvironmentsView
	mu   sync.Mutex
	seen bool
}

func (l *environmentList) get() marotte.EnvironmentsView {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.seen {
		return marotte.EnvironmentsView{Availability: marotte.EnvironmentsUnavailable, Reason: "loading", Sandboxes: []marotte.EnvironmentSandbox{}}
	}
	return l.view
}

func (l *environmentList) set(v marotte.EnvironmentsView) {
	l.mu.Lock()
	l.view, l.seen = v, true
	l.mu.Unlock()
}

type kasSandbox struct {
	ExecutionEnvironmentID string `json:"executionEnvironmentId"`
	DisplayName            string `json:"displayName"`
	Status                 string `json:"status"`
	CreatedAt              string `json:"createdAt"`
	LifecycleType          string `json:"lifecycleType"`
	IdleTimeoutMinutes     int    `json:"idleTimeoutMinutes"`
}

func (s *kasSandbox) view() marotte.EnvironmentSandbox {
	return marotte.EnvironmentSandbox{
		ID: s.ExecutionEnvironmentID, DisplayName: s.DisplayName, Status: s.Status, CreatedAt: s.CreatedAt,
		LifecycleType: s.LifecycleType, IdleTimeoutMinutes: s.IdleTimeoutMinutes,
	}
}

// onEnvironmentChanged stores and broadcasts KAS's pushed list; a frame of another kind is dropped.
func (rt *Runtime) onEnvironmentChanged(ctx context.Context, _ marotte.ChatID, msg *marotte.RPCResponse) {
	var p struct {
		Kind         string       `json:"kind"`
		Availability string       `json:"availability"`
		Reason       string       `json:"reason"`
		Message      string       `json:"message"`
		Sandboxes    []kasSandbox `json:"sandboxes"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || p.Kind != "sandbox" {
		slog.Debug("environment change of an unknown kind dropped")
		return
	}
	v := marotte.EnvironmentsView{Availability: p.Availability, Sandboxes: []marotte.EnvironmentSandbox{}}
	if p.Availability == marotte.EnvironmentsAvailable {
		for i := range p.Sandboxes {
			if validEnvironmentID(p.Sandboxes[i].ExecutionEnvironmentID) {
				v.Sandboxes = append(v.Sandboxes, p.Sandboxes[i].view())
			}
		}
	} else {
		v.Availability, v.Reason, v.Message = marotte.EnvironmentsUnavailable, p.Reason, p.Message
	}
	rt.environments.set(v)
	rt.Broadcast(ctx, marotte.NewEvent(marotte.EventEnvironmentsChanged, "", v))
}

func (rt *Runtime) registerEnvironmentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/environments", rt.handleEnvironments)
	mux.HandleFunc("POST /api/environments", rt.handleEnvironmentCreate)
	mux.HandleFunc("PATCH /api/environments/{id}", rt.handleEnvironmentUpdate)
	mux.HandleFunc("DELETE /api/environments/{id}", rt.environmentVerb(methodKiroEnvironmentDelete))
	mux.HandleFunc("POST /api/environments/{id}/resume", rt.environmentVerb(methodKiroEnvironmentResume))
	mux.HandleFunc("POST /api/environments/{id}/stop", rt.environmentVerb(methodKiroEnvironmentStop))
	mux.HandleFunc("GET /api/environments/{id}/network", rt.handleEnvironmentNetwork)
	mux.HandleFunc("POST /api/environments/{id}/shell", rt.handleEnvironmentShell)
}

func (rt *Runtime) handleEnvironments(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, rt.environments.get())
}

func (rt *Runtime) handleEnvironmentCreate(w http.ResponseWriter, r *http.Request) {
	var body marotte.EnvironmentCreateRequest
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	params := map[string]any{"displayName": body.DisplayName}
	if body.IdleTimeoutMinutes != nil {
		params["idleTimeoutMinutes"] = *body.IdleTimeoutMinutes
	}
	if body.ExtraVolumeSizeGiB != nil {
		params["extraVolumeSizeGiB"] = *body.ExtraVolumeSizeGiB
	}
	rt.answerEnvironmentCall(w, r, methodKiroEnvironmentCreate, params)
}

func (rt *Runtime) handleEnvironmentUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := environmentID(w, r)
	if !ok {
		return
	}
	var body marotte.EnvironmentUpdateRequest
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	params := map[string]any{keyExecutionEnvironmentID: id}
	if body.DisplayName != nil {
		params["displayName"] = *body.DisplayName
	}
	if body.IdleTimeoutMinutes != nil {
		params["idleTimeoutMinutes"] = *body.IdleTimeoutMinutes
	}
	rt.answerEnvironmentCall(w, r, methodKiroEnvironmentUpdate, params)
}

// environmentVerb is a verb that takes the sandbox id alone.
func (rt *Runtime) environmentVerb(method string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := environmentID(w, r)
		if !ok {
			return
		}
		rt.answerEnvironmentCall(w, r, method, map[string]any{keyExecutionEnvironmentID: id})
	}
}

func (rt *Runtime) handleEnvironmentNetwork(w http.ResponseWriter, r *http.Request) {
	id, ok := environmentID(w, r)
	if !ok {
		return
	}
	raw, err := rt.environmentCall(r.Context(), methodKiroEnvironmentNetworkConfig, map[string]any{keyExecutionEnvironmentID: id})
	if err != nil {
		writeEnvironmentErr(w, r, err)
		return
	}
	var res struct {
		VPC *struct {
			Name         string `json:"name"`
			ConnectionID string `json:"connectionId"`
		} `json:"vpcConnection"`
		NetworkAccess string   `json:"networkAccess"`
		CustomDomains []string `json:"customDomains"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeEnvironmentErr(w, r, err)
		return
	}
	out := marotte.EnvironmentNetwork{NetworkAccess: res.NetworkAccess, CustomDomains: res.CustomDomains}
	if out.CustomDomains == nil {
		out.CustomDomains = []string{}
	}
	if res.VPC != nil {
		out.VPC = cmp.Or(res.VPC.Name, res.VPC.ConnectionID)
	}
	httpserver.WriteJSON(w, out)
}

func (rt *Runtime) environmentCall(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := rt.engine.stallAware(ctx, environmentCallBudget)
	defer cancel()
	return rt.engine.rawCall(ctx, "environment call "+method, method, params)
}

// answerEnvironmentCall makes one lifecycle call and answers its outcome (environmentOutcomeStatus) with KAS's
// result as the body.
func (rt *Runtime) answerEnvironmentCall(w http.ResponseWriter, r *http.Request, method string, params map[string]any) {
	raw, err := rt.environmentCall(r.Context(), method, params)
	if err != nil {
		writeEnvironmentErr(w, r, err)
		return
	}
	var res struct {
		Outcome string `json:"outcome"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeEnvironmentErr(w, r, err)
		return
	}
	status := environmentOutcomeStatus(res.Outcome)
	if status >= http.StatusBadRequest {
		httpserver.WriteJSONStatus(w, status, httpreply.ErrorJSON(cmp.Or(res.Message, "Kiro refused the change.")))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// environmentOutcomes maps KAS's verb outcome to the HTTP answer; an outcome KAS adds later is a bad gateway.
var environmentOutcomes = map[string]int{
	"created":                       http.StatusCreated,
	"accepted":                      http.StatusOK,
	"ready":                         http.StatusOK,
	"notFound":                      http.StatusNotFound,
	"conflict":                      http.StatusConflict,
	"environmentNotReady":           http.StatusConflict,
	"quotaExceeded":                 http.StatusTooManyRequests,
	"forbidden":                     http.StatusForbidden,
	marotte.EnvironmentsUnavailable: http.StatusServiceUnavailable,
}

func environmentOutcomeStatus(outcome string) int {
	if status, ok := environmentOutcomes[outcome]; ok {
		return status
	}
	return http.StatusBadGateway
}

// writeEnvironmentErr answers a failed call: KAS's invalid-params refusal as 400 with its text, an engine with no
// remote-sessions endpoint as 503, anything else as 502.
func writeEnvironmentErr(w http.ResponseWriter, r *http.Request, err error) {
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok && !marotte.ReplyUnread(err) {
		if rpc.Code == rpcInvalidParams {
			httpreply.BadRequest(w, rpc.Message)
			return
		}
		if m, ok := rpcerr.MappedOf(err); ok &&
			(m.ErrorType == "PersistentSandboxesUnavailableError" || m.ErrorType == "SshSessionUnavailableError") {
			httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSON(rpc.Message))
			return
		}
	}
	if r.Context().Err() == nil {
		slog.Warn("environment call failed", "error", err)
	}
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("Kiro could not reach the sandbox service."))
}

// environmentID validates the path's sandbox id as KAS bounds it; false once it answered.
func environmentID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !validEnvironmentID(id) {
		httpreply.BadRequest(w, "The sandbox id is not valid.")
		return "", false
	}
	return id, true
}

// validEnvironmentID is also the shell target key, so "local" is refused.
func validEnvironmentID(id string) bool {
	return id != "" && len(id) <= maxEnvironmentIDBytes && id != localShellTarget &&
		!strings.ContainsFunc(id, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}
