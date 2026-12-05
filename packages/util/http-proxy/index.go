// Port of DSH packages/util/http-proxy/src/index.ts.
//
// Outbound HTTP proxy support for DeepSeek Harness. The launcher resolves one
// policy from the launch environment and installs it as the process default
// transport (net/http's DefaultTransport; DSH: undici's global dispatcher,
// which `fetch` resolves), so LLM adapters, web search, MCP over HTTP, and
// telemetry are covered without touching their code.
//
// Five functions, one per way a caller needs the policy — install it
// (InstallProxyFromEnvironment), build a transport with its own choices
// (CreateRouteDispatcher), ask how to send one request (ProxyRouteFor), build a
// child's environment (ProxyEnvironmentForChild), and strip the ambient one for
// a replay (ClearedProxyEnv). The pure policy half (policy.go) is exported too,
// as DSH exports it through `@deepseek-ai/dsh-http-proxy/src/policy.ts`.

package httpproxy
