status: done

# PARITY — third_party/http

DSH: `vendor/http` (`@deepseek-ai/cordis-plugin-http` 1.6.1-alpha.2). Loader row
`@deepseek-ai/cordis-plugin-http` → `Plugin{}` (name `http`, no inject, Config
`{ timeout: natural role ms, keepAlive: boolean, proxyAgent: string }` with DSH's descriptions).
Service `http` (`Key`, `*Http`). Events `http/fetch`, `http/websocket` (async waterfalls).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Http`, `HttpError`, `Config`/`Intercept`/`RequestConfig`/`RequestInit`, `Plugin`), `package.go` |

DSH has no spec; `http_test.go` covers JSON get/post, params, baseUrl, intercepts, timeout,
status errors, fetch failure wrapping, `data:`/`file:` URLs (405 for non-GET), waterfall
interception, response decoders, HEAD, and a WebSocket echo.

## Deviations

1. undici is replaced by net/http: no `--expose-internals` / internal-undici setup, no
   `Http.undici`; responses are `*net/http.Response`, a dispatcher is a `net/http.RoundTripper`
   (default http/https proxy factory: a cloned `DefaultTransport` with `Proxy`). The response
   body releases the request context on `Close`.
2. Callable service → `Request(url, config)` / `RequestMethod(method, url, config)`. Go services
   are not per-caller views: `For(ctx)` binds the service to a caller Context (intercepts via
   `ctx.ResolveConfig("http")`, timer/decoder/proxy/WebSocket effects in that fiber); `Extend`
   is DSH `extend`.
3. Waterfall values: a listener returns `*net/http.Response` (or `*WebSocket`) or an `error`.
   Kernel waterfalls have no `prepend`; the built-in `file:`/`data:` listeners are registered
   first, so they still run before later listeners.
4. Fetch-spec implicit content types (string → `text/plain;charset=UTF-8`, `url.Values` →
   urlencoded, `*FormData` → multipart boundary) are set on `RequestInit.Headers` before the
   waterfall instead of inside fetch. JSON bodies do not HTML-escape (as `JSON.stringify`).
   Request methods are normalized like fetch (`get` → `GET` on the wire), but the
   waterfall still sees the raw method, so — as in DSH — `Get`/helpers on `file:`/`data:`
   URLs answer 405 (the built-in handlers compare `init.method !== 'GET'`).
5. `Params` are appended in sorted key order (JS: insertion order) without re-serializing the
   existing query. URL parsing is `net/url` (not WHATWG).
6. Decoders: `blob`/`arraybuffer` → `[]byte`; `formdata` → `url.Values` (multipart or
   urlencoded); `stream` → the body `io.ReadCloser`; `headers` → `http.Header`.
   `keepAlive` (fetch `keepalive`) is carried but has no net/http effect.
7. `WS(signal, url, config)` dials synchronously (DSH returns a connecting socket); the
   returned `*WebSocket` releases its effect on `Close`; a peer-initiated close is not observed
   until the caller reads. Fiber disposal closes with 1000 `context disposed`.
8. Debug logs are plain `METHOD url` lines (DSH `%C` colouring).
