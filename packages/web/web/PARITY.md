status: done

# PARITY — packages/web/web

DSH: `packages/web/web` (`@deepseek-ai/dsh-web` v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-web`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`WebRuntime`, `Config`, selection, `web/listProviders`) |
| `src/types.ts` | `types.go` |
| `tests/web.spec.ts` | `web_test.go` (selected cases + e2e `web/listProviders`) |

## Deviations

1. Providers are Go interfaces (`WebSearchProvider` / `WebFetchProvider`); optional DSH members are
   optional interfaces (`Titled`, `Described`, `Readier`). `AbortSignal` is `context.Context`.
2. `registerSearchProvider`/`registerFetchProvider` take the owning Context explicitly (DSH binds
   `this.ctx` to the caller's Context) and return `(dispose, error)` instead of throwing.
3. `web/providers-changed` listener failures are contained by the kernel's emit.
4. The reference trace's four providers come from the `web-search-deepseek`, `web-deepseek-api` and
   `web-fetch-http` rows (asserted by `apps/cli/web_providers_test.go`).
5. **Environment variable names** (HANDOFF D15): the env-fed provider pins are read as
   `$ZEOKEEL_WEB_SEARCH_PROVIDER` / `$ZEOKEEL_WEB_FETCH_PROVIDER`; DSH's `$DSH_WEB_*` spellings are
   no longer read (non-home `DSH_*` names are renamed by decision D15).
