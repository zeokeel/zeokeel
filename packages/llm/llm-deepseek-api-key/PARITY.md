status: done

# PARITY — packages/llm/llm-deepseek-api-key

DSH: `packages/llm/llm-deepseek-api-key` (`@deepseek-ai/dsh-llm-deepseek-api-key` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-llm-deepseek-api-key` (DSH `name` `llm-deepseek-api-key`). It
injects `llm` and `deepseekAuth` and owns the route `deepseek-official`.

| DSH file | Go file |
| --- | --- |
| `src/config.ts` | `config.go` |
| `src/index.ts` | `index.go`, `package.go` |
| `tests/config.spec.ts` | `config_test.go` |
| `tests/discovery.spec.ts` | `index_test.go` (+ an end-to-end turn through an httptest SSE server) |
| `tests/listing.spec.ts` | not ported (needs a `/models` loopback with the official origin) |

## Deviations

- `settingsNs` is the owning entry's own `options.id`
  (`loader.LocateLocalID(ctx.Fiber())`), falling back to `name` — DSH's
  `ctx.fiber.entry?.options.id ?? name`. 运行时对照（`docs/REMOTE-MATRIX.md`）发现早先用的
  `loader.Locate`（uid）在 `include` 里会带出 `include:` 前缀，于是
  `llm/listConfigurableProviders` 的 `settingsNs` 是 `include:llm-deepseek` 而不是
  `llm-deepseek`，连带 `session/initializeDefaultModel` 在「有环境凭据」时误判为没有 key
  而报 `session/provider-models-unavailable`（DSH 成功）。
- `deepseekAuth.connect` is called with the plugin context as owner. Go has no implicit current
  fiber, so the call does not go through a labeled effect.
- The kernel validates the config against `Config` before `Activate`, so `Activate` reads the
  validated map with its volatile cells.
- Package-level `HTTPClient`/`listingLoader` seams exist for tests. Tests never contact the real
  API.
