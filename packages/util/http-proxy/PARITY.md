status: done

# PARITY — packages/util/http-proxy

DSH: `packages/util/http-proxy` (`@deepseek-ai/dsh-http-proxy` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/policy.ts` | `policy.go` |
| `src/install.ts` | `install.go` |
| `tests/policy.spec.ts` | `policy_test.go` |
| `tests/install.spec.ts` | `install_test.go` |
| `tests/install-http1.spec.ts` | `install_test.go` (transport fields instead of mocked undici) |
| `tests/matcher-parity.spec.ts` | `install_test.go` (`TestMatcherParity`, real requests) |

## API

- Policy: `EnvLookup func(name) (string, bool)`, `EnvFromMap`, `LoopbackNoProxy`, `PolicyEnvNames`,
  `ProxyEnvNames`, `ProxyPolicy{HTTPProxy, HTTPSProxy, NoProxy, Source}` (json tags = DSH fields),
  `DirectPolicy`, `ProxyDiagnostic`, `ProxyResolution`, `ResolveProxyPolicy`, `ProxyForURL`,
  `BypassesProxy`, `IsLoopbackHost`, `IsSupportedProxyURL`.
- Install: `InstallProxyFromEnvironment(env, report, DispatcherOptions) (dispose func())`,
  `CreateRouteDispatcher(env, options) *http.Transport`, `ProxyRouteFor(*url.URL) ProxyRoute`,
  `ProxyEnvironmentForChild() map[string]*string`, `ClearedProxyEnv() map[string]*string`,
  `DispatcherOptions{AllowH2 *bool}`. Go glue: `ApplyEnvOverlay(environ, overlay)` for `exec.Cmd.Env`.
- Diagnostic messages are DSH's text verbatim.

## Deviations

1. **Global dispatcher → `http.DefaultTransport`.** Installing replaces the `http.DefaultTransport`
   variable (what `http.DefaultClient` and any client with a nil `Transport` use) with an
   `*http.Transport` whose `Proxy` func calls `ProxyForURL`; disposal restores the previous value and
   `CloseIdleConnections()` on ours (DSH `close()`: in-flight requests finish). Code that cloned or
   captured `DefaultTransport` before the install is not covered — the same as a Node caller that
   captured a dispatcher. Install at launch before requests start (the write is not synchronized
   with net/http's reads).
2. **A direct policy always installs a direct transport.** Node's `fetch` is direct by default, so DSH
   installs nothing when no policy is active; net/http's default transport instead proxies from the
   environment (including SOCKS values DSH refuses), so Go swaps in a direct transport for a direct
   policy too, keeping the diagnostic ("connecting directly") and the route in agreement. The
   environment is still untouched, and `ProxyRouteFor` still answers direct.
3. **No per-origin agents.** undici builds a `ProxyAgent`/`Pool` per origin; one `http.Transport` with
   a per-request `Proxy` func gives the same routing. `AllowH2=false` sets `ForceAttemptHTTP2=false`
   and an empty `TLSNextProto` (HTTP/1.1 only); `true` forces HTTP/2 attempts; nil keeps the net/http
   default.
4. **Synchronous API.** Disposers are `func()`; no promises.
5. **URL parsing.** WHATWG `URL.parse` is approximated: a value must start with a valid scheme, and a
   special scheme (`http`, `https`, `ws`, `wss`, `ftp`) must carry a host. `ProxyForURL` reads
   `url.URL.Hostname()`; WHATWG host normalization (e.g. `0x7f.1` → `127.0.0.1`) is not applied.
6. **Child overlay values** use `*string` (nil = remove, DSH `undefined`).
7. The DSH spec that spawns a real Node child to prove the withheld `NODE_USE_ENV_PROXY` is reduced to
   the overlay assertion (no Node runtime in tests).
