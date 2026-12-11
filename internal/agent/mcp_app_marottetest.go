//go:build marotte_test

package agent

import (
	"github.com/cplieger/marotte/internal/marotte"
)

// MintMcpApp mounts html as an MCP App view of chat chatID at the default policy, bound to no call, with payload
// as the call it shows, and answers the reply the mount route gives. Test builds only: the e2e-sse suite has no
// engine or MCP server to read a view from.
func (rt *Runtime) MintMcpApp(chatID marotte.ChatID, html string, payload marotte.McpAppData) marotte.McpAppMount {
	policy, _ := mcpAppPolicy(&mcpAppCSP{})
	m := &mcpAppMount{
		payload: payload, policy: policy, html: []byte(html), chat: chatID,
		id: mcpAppSecret(), token: mcpAppSecret(), nonce: mcpAppSecret(),
		turn: "t-e2e-mcp-app", callID: "c-e2e-mcp-app", server: "e2e", tool: "view",
	}
	rt.mcpApps.add(m, 0)
	return marotte.McpAppMount{
		Mount: m.id, Token: m.token, Nonce: m.nonce, Payload: &m.payload, Tool: m.tool, Server: m.server,
	}
}
