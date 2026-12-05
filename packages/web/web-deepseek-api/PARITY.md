status: done

# PARITY — packages/web/web-deepseek-api

DSH: `packages/web/web-deepseek-api` (`@deepseek-ai/dsh-web-deepseek-api` v0.2.3-alpha.3). Loader
row → `&Plugin{}` (inject `web`, `deepseekAuth`; Config `count`, `searchRequestsPerSecond`,
`sendOriginalQuestion`, `searchBilling`/`fetchBilling`, own `baseURL`/`apiKeyEnv`). Registers search
provider `deepseek-search-api` and fetch provider `deepseek-fetch-api`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/transport.ts` | `transport.go` (auth sources, dispatch, guidance) |
| `src/search.ts` | `search.go` (rate limiter, `MapSearchResponse`, bounded original question) |
| `src/fetch.ts` | `fetch.go` |
| `tests/*.spec.ts` | `deepseek_api_test.go` (httptest only); `e2e_test.go` (gateway `web/listProviders` equals the reference trace) |

## Deviations

1. Registration order: DSH's Loader applies rows as their dynamic imports resolve, and this row
   resolves late (it imports `dsh-llm/message`), so the trace lists fetch `http` before
   `deepseek-fetch-api`. Go links rows statically; to reproduce the order the plugin defers its
   registrations to `cmdline.AppReadyKey`'s `OnReady` when that service is present (immediate
   otherwise). Coordinator decision item: emulate import timing in the loader instead.
2. Resolution helpers take a `context.Context` (initiator lookup, abort); `Available()` passes nil.
3. JS error wording (`TypeError: fetch failed`, `SyntaxError …`) is reproduced at the wire prefix only.
4. Redirects are refused via `CheckRedirect`; transport is `http.DefaultTransport` per request.
5. Same `os.LookupEnv` credentials fallback note as web-search-deepseek.
