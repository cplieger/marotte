package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/cplieger/marotte/internal/htmlinject"
	"github.com/cplieger/marotte/internal/httpreply"
)

// mcpAppBootstrap runs before any view script. It hands the host one private port with the nonce, then makes that
// port the view's window.parent ([Replaceable], so plain assignment replaces it) and re-dispatches each port message
// on window with the port as source, so the MCP Apps SDK's event.source === window.parent check holds. The own
// postMessage drops the target origin the SDK passes, which MessagePort.postMessage would read as its transfer list.
const mcpAppBootstrap = `<script>(()=>{const n=%s,c=new MessageChannel(),p=c.port1,host=window.parent,send=p.postMessage.bind(p);` +
	`Object.defineProperty(p,"postMessage",{value:m=>send(m)});` +
	`p.onmessage=e=>window.dispatchEvent(new MessageEvent("message",{data:e.data,source:p}));` +
	`window.parent=p;` +
	`host.postMessage({jsonrpc:"2.0",method:"ui/marotte-hello",params:{nonce:n}},"*",[c.port2]);})();</script>`

// handleMcpAppDocument serves a mount's view document to the frame once. A HEAD reads the headers without
// spending the token.
func (rt *Runtime) handleMcpAppDocument(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodHead)
		return
	}
	m, html, ok := rt.mcpApps.document(r.PathValue("token"), r.Method == http.MethodGet)
	if !ok {
		httpreply.NotFound(w, "This app view link has expired.")
		return
	}
	nonce, _ := json.Marshal(m.nonce)
	body := htmlinject.Insert(html, fmt.Sprintf(mcpAppBootstrap, nonce))
	h := w.Header()
	h.Set("Content-Security-Policy", m.policy)
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}
