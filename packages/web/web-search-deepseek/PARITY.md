status: done

# PARITY — packages/web/web-search-deepseek

DSH: `packages/web/web-search-deepseek` (`@deepseek-ai/dsh-web-search-deepseek` v0.2.3-alpha.3).
Loader row → `&Plugin{}` (inject `web`, `deepseekAuth`; volatile Config `apiKey`, `apiKeyEnv`,
`baseURL`, `model`, `apiVersion`, `maxTokens`, `maxUses`). Registers search provider
`deepseek-official`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (Plugin, Config, auth routing through the initiator's route, request recording) |
| `src/provider.ts` | `provider.go` (`NewDeepSeekSearchProvider`, `MapAnthropicResponse`, `CitationSnippets`) |
| `src/types.ts` | `types.go` |
| `tests/*.spec.ts` | `deepseek_test.go` (httptest only; never real endpoints) |

## Deviations

1. `RecordRequest`/`resolveOptions` take a `context.Context`: the initiator Agent (DSH:
   AsyncLocalStorage) is read from it to append `web/search-llm-request` to its Session.
2. `Available()`/ready checks resolve options without a request signal (nil context → no initiator).
3. JS error texts are reproduced verbatim where the wire shows them (transport failures render as
   `DeepSeek search request failed: TypeError: fetch failed`; JSON failures as `SyntaxError: …`);
   Go's own decode/transport messages are not identical to V8's beyond that prefix.
4. Redirects are refused through `CheckRedirect` (DSH `redirect: 'error'`); the client uses
   `http.DefaultTransport` per request so the proxy seam stays effective.
5. Env-var credentials: `credentials`' no-store fallback reads `os.LookupEnv`, not the launch
   environment snapshot (pre-existing in `packages/credentials`), so tests mount a store.
