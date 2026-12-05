status: done

# PARITY — packages/connector/tencent-docs

DSH: `packages/connector/tencent-docs` (`@deepseek-ai/dsh-tencent-docs` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-tencent-docs` (the package's own `cordis.patch.yml`, id `tencent-docs`) → `Plugin{}` (name
`tencent-docs`, inject `mcpManager`, `systemPrompt`; Config `{url: string = 'https://docs.qq.com/openapi/mcp',
toolLoading: 'eager'|'on-demand' = 'on-demand'}`).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` |
| `src/locales.ts` | `locales.go` (generated verbatim from the TS dictionary) |
| `tests/plugin.spec.ts` | `plugin_test.go` |

## Wiring

The plugin consumes the ports of the packages it names, under their DSH service names:
`mcpmanager.Register(ctx, name, entry)` (registration for the plugin's lifetime, name and
`oauth.credentialKey` uniqueness), `systemprompt.Section(ctx, PromptSection)` /
`GetSectionOrder("MCP_SERVERS")`, and `mcpaccount.Register` inside `ctx.Inject(['mcpAccounts'])`.
The earlier Go-only `seams.go` is gone; `apps/cli/plugins.go` now blank-imports the row.

## Test coverage

`plugin_test.go` mounts the real `mcpManager` (over the real session, projection, tools,
tool-registry and `mcp-client`) and the real `systemPrompt`, and covers the spec's cases:
the config defaults, registration for the plugin lifetime with its withdrawal, the guidance section
text and order, the Plugins page account (`mcp:tencent-docs`, package name, copy, display phase) and its
withdrawal, and both duplicate refusals (server name, `mcp-client/tencent-docs` credential key).
The spec's OAuth authorize, tool-loading (`on-demand` / `eager`) and `mcp__tencent-docs__*` tool-call cases
need the loopback OAuth MCP world and belong to `dsh-mcp-client` / `dsh-mcp-manager`, whose Go
tests cover them; here the endpoint is a loopback HTTP server that answers nothing, so the test
asserts the manager's settled (failed) status instead of `waiting-authorization`.

## Deviations

- Registrations take the plugin context explicitly (`Register(ctx, …)`, `Section(ctx, …)`) and the
  registration is bound to the row's lifetime with `ctx.Effect`; DSH's `ctx.mcpManager.register`
  and `ctx.systemPrompt.section` are caller-bound.
- `toolLoading` and the entry map are passed as the JSON-shaped `map[string]any` the manager's
  schema parses, as in DSH's object literal.
