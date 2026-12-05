status: done

# PARITY — packages/connector/notion

DSH: `packages/connector/notion` (`@deepseek-ai/dsh-notion` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-notion` (the package's own `cordis.patch.yml`, id `notion`) → `Plugin{}` (name
`notion`, inject `mcpManager`, `systemPrompt`; Config `{url: string = 'https://mcp.notion.com/mcp',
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
text and order, the Plugins page account (`mcp:notion`, package name, copy, display phase) and its
withdrawal, and both duplicate refusals (server name, `mcp-client/notion` credential key).
The spec's OAuth authorize, tool-loading (`on-demand` / `eager`) and `mcp__notion__*` tool-call cases
need the loopback OAuth MCP world and belong to `dsh-mcp-client` / `dsh-mcp-manager`, whose Go
tests cover them; here the endpoint is a loopback HTTP server that answers nothing, so the test
asserts the manager's settled (failed) status instead of `waiting-authorization`.

## Deviations

- Registrations take the plugin context explicitly (`Register(ctx, …)`, `Section(ctx, …)`) and the
  registration is bound to the row's lifetime with `ctx.Effect`; DSH's `ctx.mcpManager.register`
  and `ctx.systemPrompt.section` are caller-bound.
- `toolLoading` and the entry map are passed as the JSON-shaped `map[string]any` the manager's
  schema parses, as in DSH's object literal.
