// The production MCP App card and host, as the browser suite loads them into a page on marotte's origin.

import { mcpAppCard } from "../mcp-app-card.js";
import { mountMcpApp } from "../mcp-app-host.js";

(window as unknown as { mcpAppPage: unknown }).mcpAppPage = { mcpAppCard, mountMcpApp };
