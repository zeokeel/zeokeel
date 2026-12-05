status: done

# PARITY — packages/client/ui-plugin-manager (Host half)

DSH: `packages/client/ui-plugin-manager` (`@deepseek-ai/dsh-client-ui-plugin-manager` v0.2.3-alpha.3).
Only the Host half is ported; `src/client/**` ships as the embedded DSH build.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (`PluginRegistryProbe`, `Config`) | `index.go` |
| `tests/registry-probe.host.spec.ts` | `index_test.go` (+ `pluginRegistryProbe/fastest` through the Gateway) |

Not ported: every `*.client.spec.ts(x)` (browser).

## Go API

Loader row `@deepseek-ai/dsh-client-ui-plugin-manager` (`Plugin{Transport}`), service `pluginRegistryProbe`
(`Key`, `*PluginRegistryProbe`, `Fastest() (*string, error)`), Remote `pluginRegistryProbe/fastest`
(result `string | null`), `Config` (schemastery, same shape/defaults as DSH: `registryProbeEnabled`
true, `registryProbeTimeoutMs` natural 1..2147483647 default 1500, `registryProbeCacheTtlMs` natural
default 300000).

## Deviations

1. `fetch` → `net/http` with the process default transport (installed by `packages/util/http-proxy`,
   the Host's proxy policy) unless `Plugin.Transport` is set; `redirect: 'error'` is a `CheckRedirect`
   that fails. Response bodies are released with `Close()` before the probe settles.
2. A call after unload fails with `This operation was aborted` (DSH AbortError) instead of
   `signal.throwIfAborted()`'s DOMException.
