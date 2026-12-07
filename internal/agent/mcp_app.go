package agent

// The MCP App view route: the document a tool card frames for an MCP tool whose server ships an interactive view
// (the MCP Apps extension). The HTML comes from _kiro/mcp/getResource in the chat's session and is served with a CSP
// header of its own, because a srcdoc frame would inherit marotte's script-src 'self' and run none of its scripts.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// mcpAppMimeType is the MCP Apps extension's view type, the only content the route serves.
const mcpAppMimeType = "text/html;profile=mcp-app"

// mcpAppCallBudget bounds the getResource call, which reaches the MCP server.
const mcpAppCallBudget = 15 * time.Second

// maxMcpAppSources bounds each CSP list a server declares.
const maxMcpAppSources = 32

// mcpAppSource is a CSP host-source the view may name: a scheme, a host with an optional *. prefix, an optional port.
// Anything else (a keyword, a ; or a space) could add a directive, so it is dropped.
var mcpAppSource = regexp.MustCompile(`^(https|wss?|http)://(\*\.)?[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*(:([0-9]{1,5}|\*))?$`)

type mcpAppCSP struct {
	ConnectDomains  []string `json:"connectDomains"`
	ResourceDomains []string `json:"resourceDomains"`
	FrameDomains    []string `json:"frameDomains"`
	BaseURIDomains  []string `json:"baseUriDomains"`
}

type mcpAppResource struct {
	Contents []struct {
		Text     *string `json:"text"`
		Blob     *string `json:"blob"`
		MimeType string  `json:"mimeType"`
		Meta     struct {
			UI struct {
				CSP mcpAppCSP `json:"csp"`
			} `json:"ui"`
		} `json:"_meta"`
	} `json:"contents"`
}

func (rt *Runtime) registerMcpAppRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/chats/{id}/tools/{tool}/app", rt.handleMcpApp)
}

// handleMcpApp serves the view KAS announced for the chat's tool call. The path names only the call, so the route
// reads only a resource KAS attached to a call in this chat.
func (rt *Runtime) handleMcpApp(w http.ResponseWriter, r *http.Request) {
	id, tool := r.PathValue("id"), r.PathValue("tool")
	if !ids.ValidChatID(id) || !ids.ValidMessageID(tool) {
		httpreply.BadRequest(w, "The chat or tool call id is not valid.")
		return
	}
	chatID := marotte.ChatID(id)
	app, err := rt.mcpAppOf(r.Context(), chatID, tool)
	if err != nil {
		slog.Warn("mcp app: read the chat", "chat_id", chatID, "error", err)
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError, httpreply.ErrorJSON("The chat could not be read."))
		return
	}
	if app == nil {
		httpreply.NotFound(w, "This tool call has no app view.")
		return
	}
	sb := rt.coord.bridgeFor(chatID)
	if sb == nil || !sb.hasSession() {
		httpreply.Conflict(w, "The chat has no open session, so its app views cannot be read.")
		return
	}
	var res mcpAppResource
	ctx, cancel := context.WithTimeout(r.Context(), mcpAppCallBudget)
	defer cancel()
	err = sb.use(ctx, func(ctx context.Context, s engineSession) error {
		raw, callErr := observerCall(ctx, s, marotte.MethodMCPGetResource, marotte.MethodMCPGetResource,
			map[string]any{"serverName": app.Server, "uri": app.ResourceURI})
		if callErr != nil {
			return callErr
		}
		return json.Unmarshal(raw, &res)
	})
	if m, ok := rpcerr.MappedOf(err); ok {
		switch m.ErrorType {
		case rpcerr.McpServerNotDeclaredError:
			httpreply.NotFound(w, "This chat's agent does not use the MCP server "+app.Server+".")
			return
		case rpcerr.McpServerNotConnectedError:
			httpreply.Conflict(w, "The MCP server "+app.Server+" is not connected.")
			return
		}
	}
	if err != nil {
		if r.Context().Err() == nil {
			slog.Warn("mcp app: getResource", "chat_id", chatID, "server", app.Server, "error", err)
		}
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("The MCP server could not be read."))
		return
	}
	html, csp, ok := mcpAppView(&res)
	if !ok {
		httpreply.NotFound(w, "The MCP server sent no app view.")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", mcpAppPolicy(&csp))
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(html)
}

// mcpAppOf is the McpApp on the call's settled result, nil when it has none.
func (rt *Runtime) mcpAppOf(ctx context.Context, chatID marotte.ChatID, tool string) (*marotte.ToolMcpApp, error) {
	entries, err := rt.coord.chatStore.All(ctx, chatID)
	if err != nil {
		if errors.Is(err, chat.ErrChatNotFound) || errors.Is(err, chat.ErrTombstoned) {
			return nil, nil
		}
		return nil, err
	}
	resultID := marotte.ToolResultID(tool)
	for _, e := range slices.Backward(entries) {
		if e.Kind != marotte.EntryKindToolResult || e.ID != resultID {
			continue
		}
		var res marotte.EntryToolResult
		if json.Unmarshal(e.Payload, &res) != nil {
			return nil, nil
		}
		return res.McpApp, nil
	}
	return nil, nil
}

// mcpAppView is the first mcp-app content's HTML and its declared CSP.
func mcpAppView(res *mcpAppResource) ([]byte, mcpAppCSP, bool) {
	for i := range res.Contents {
		c := &res.Contents[i]
		if c.MimeType != mcpAppMimeType {
			continue
		}
		switch {
		case c.Text != nil:
			return []byte(*c.Text), c.Meta.UI.CSP, true
		case c.Blob != nil:
			b, err := base64.StdEncoding.DecodeString(*c.Blob)
			return b, c.Meta.UI.CSP, err == nil
		}
	}
	return nil, mcpAppCSP{}, false
}

// mcpAppPolicy is the view's CSP: the sandbox keeps its origin opaque, so it reaches none of marotte's cookies,
// storage or API, and each list holds only what the server declared, with the extension's defaults otherwise.
// connect-src bounds script connections only: a navigation of the frame or an open-link request reaches any host.
func mcpAppPolicy(csp *mcpAppCSP) string {
	res := strings.Join(mcpAppSources(csp.ResourceDomains), " ")
	declared := func(srcs []string, fallback string) string {
		if kept := mcpAppSources(srcs); len(kept) > 0 {
			return strings.Join(kept, " ")
		}
		return fallback
	}
	return strings.Join([]string{
		"sandbox allow-scripts",
		"default-src 'none'",
		strings.TrimSpace("script-src 'unsafe-inline' " + res),
		strings.TrimSpace("style-src 'unsafe-inline' " + res),
		strings.TrimSpace("img-src data: " + res),
		strings.TrimSpace("font-src data: " + res),
		strings.TrimSpace("media-src data: " + res),
		"connect-src " + declared(csp.ConnectDomains, "'none'"),
		"frame-src " + declared(csp.FrameDomains, "'none'"),
		"base-uri " + declared(csp.BaseURIDomains, "'self'"),
		"object-src 'none'",
		"form-action 'none'",
		"frame-ancestors 'self'",
	}, "; ")
}

// mcpAppSources keeps the declared sources that are plain host-sources, at most maxMcpAppSources.
func mcpAppSources(in []string) []string {
	var out []string
	for _, s := range in {
		if len(out) == maxMcpAppSources {
			break
		}
		if mcpAppSource.MatchString(s) {
			out = append(out, s)
		}
	}
	return out
}
