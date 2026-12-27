package agent

// The persistent Kiro sandboxes of the signed-in account: KAS pushes the list (_kiro/environment/changed), marotte
// holds the last one in memory and relays each lifecycle verb as one call on the engine. KAS validates every field and
// re-reads the list after a verb, so the next changed frame shows its effect.

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/wirenum"
)

// environmentCallBudget bounds one sandbox verb, which reaches Kiro's remote-sessions service.
const environmentCallBudget = 30 * time.Second

// keyExecutionEnvironmentID is the param naming the sandbox on every verb.
const keyExecutionEnvironmentID = "executionEnvironmentId"

// maxEnvironmentIDBytes is KAS's bound on an executionEnvironmentId.
const maxEnvironmentIDBytes = 128

// The refusal codes of every environment route, the house {error, code} envelope's code.
const (
	codeEnvironmentNotReady    = "environment_not_ready"
	codeEnvironmentConflict    = "environment_conflict"
	codeEnvironmentNotFound    = "environment_not_found"
	codeQuotaExceeded          = "quota_exceeded"
	codeForbidden              = "forbidden"
	codeEnvironmentUnavailable = "environments_unavailable"
	codeSSHUnavailable         = "ssh_unavailable"
	codeSignedOut              = "signed_out"
	codePluginMissing          = "plugin_missing"
	codeInvalidRequest         = "invalid_request"
	codeEngineFailed           = "engine_failed"
)

// environmentList is the last pushed view, stamped with this process's boot and a per-push seq; before the first push
// it reads as loading with seq 0.
type environmentList struct {
	boot string
	view marotte.EnvironmentsView
	mu   sync.Mutex
	seq  uint64
}

// newEnvironmentList mints the boot as random text rather than a clock reading, which a JS number cannot hold exactly.
func newEnvironmentList() *environmentList {
	return &environmentList{boot: rand.Text(), view: marotte.EnvironmentsView{
		Availability: marotte.EnvironmentsUnavailable, Reason: "loading", Sandboxes: []marotte.EnvironmentSandbox{},
	}}
}

func (l *environmentList) get() marotte.EnvironmentsView {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := l.view
	v.Boot, v.Seq = l.boot, wirenum.CounterOf(l.seq)
	return v
}

// set stores v as the next push and returns it stamped.
func (l *environmentList) set(v *marotte.EnvironmentsView) marotte.EnvironmentsView {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	l.view = *v
	out := *v
	out.Boot, out.Seq = l.boot, wirenum.CounterOf(l.seq)
	return out
}

// restartable reports whether id is in the latest list and that list is available.
func (l *environmentList) restartable(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.view.Availability != marotte.EnvironmentsAvailable {
		return false
	}
	for i := range l.view.Sandboxes {
		if l.view.Sandboxes[i].ID == id {
			return true
		}
	}
	return false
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
		LifecycleType: s.LifecycleType, IdleTimeoutMinutes: wirenum.Int(s.IdleTimeoutMinutes),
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
	rt.retainListedShells(&v)
	rt.Broadcast(ctx, marotte.NewEvent(marotte.EventEnvironmentsChanged, "", rt.environments.set(&v)))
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

// answerEnvironmentCall makes one lifecycle call and answers its outcome (environmentOutcome), with no body on success:
// the verb's effect arrives as the next environments_changed push.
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
	status, code := environmentOutcome(res.Outcome)
	if code != "" {
		refuseEnvironment(w, status, refusalText(code, res.Message), code)
		return
	}
	w.WriteHeader(status)
}

type environmentAnswer struct {
	code   string
	status int
}

// environmentOutcomes maps KAS's verb outcome to the HTTP answer; a success has no code.
var environmentOutcomes = map[string]environmentAnswer{
	"created":                       {"", http.StatusNoContent},
	"accepted":                      {"", http.StatusNoContent},
	"ready":                         {"", http.StatusNoContent},
	"notFound":                      {codeEnvironmentNotFound, http.StatusNotFound},
	"conflict":                      {codeEnvironmentConflict, http.StatusConflict},
	"environmentNotReady":           {codeEnvironmentNotReady, http.StatusConflict},
	"quotaExceeded":                 {codeQuotaExceeded, http.StatusTooManyRequests},
	"forbidden":                     {codeForbidden, http.StatusForbidden},
	marotte.EnvironmentsUnavailable: {codeEnvironmentUnavailable, http.StatusServiceUnavailable},
}

// environmentOutcome is outcome's status and refusal code; an outcome KAS adds later is a bad gateway.
func environmentOutcome(outcome string) (status int, code string) {
	if a, ok := environmentOutcomes[outcome]; ok {
		return a.status, a.code
	}
	return http.StatusBadGateway, codeEngineFailed
}

// refusalText is KAS's message, or a fixed sentence for an outcome marotte does not know.
func refusalText(code, kasMessage string) string {
	if code == codeEngineFailed {
		return "Kiro answered in a way marotte does not understand."
	}
	return cmp.Or(kasMessage, "Kiro refused the change.")
}

func refuseEnvironment(w http.ResponseWriter, status int, msg, code string) {
	httpserver.WriteJSONStatus(w, status, httpreply.ErrorJSONWithCode(msg, code))
}

// writeEnvironmentErr answers a failed call: KAS's invalid-params refusal as 400 with its text, an engine with no
// remote-sessions endpoint as 503, anything else as 502.
func writeEnvironmentErr(w http.ResponseWriter, r *http.Request, err error) {
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok && !marotte.ReplyUnread(err) {
		if rpc.Code == rpcInvalidParams {
			refuseEnvironment(w, http.StatusBadRequest, rpc.Message, codeInvalidRequest)
			return
		}
		if m, ok := rpcerr.MappedOf(err); ok {
			switch m.ErrorType {
			case "PersistentSandboxesUnavailableError":
				refuseEnvironment(w, http.StatusServiceUnavailable, rpc.Message, codeEnvironmentUnavailable)
				return
			case "SshSessionUnavailableError":
				refuseEnvironment(w, http.StatusServiceUnavailable, rpc.Message, codeSSHUnavailable)
				return
			}
		}
	}
	if r.Context().Err() == nil {
		slog.Warn("environment call failed", "error", err)
	}
	refuseEnvironment(w, http.StatusBadGateway, "Kiro could not reach the sandbox service.", codeEngineFailed)
}

// environmentID validates the path's sandbox id as KAS bounds it; false once it answered.
func environmentID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !validEnvironmentID(id) {
		refuseEnvironment(w, http.StatusBadRequest, "The sandbox id is not valid.", codeInvalidRequest)
		return "", false
	}
	return id, true
}

// validEnvironmentID is also the shell target key, so "local" is refused.
func validEnvironmentID(id string) bool {
	return id != "" && len(id) <= maxEnvironmentIDBytes && id != localShellTarget &&
		!strings.ContainsFunc(id, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}
