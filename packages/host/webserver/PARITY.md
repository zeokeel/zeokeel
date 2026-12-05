status: done

# PARITY — packages/host/webserver

DSH: `packages/host/webserver` (`@deepseek-ai/dsh-host-webserver` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `index_gzip.go` (the `compression` middleware it mounts), `events.go` (typed `ctx.on` helpers) |
| `src/injections.ts` | `injections.go` |
| `tests/webserver.spec.ts`, `tests/event-isolation.host.spec.ts`, `tests/tls-fixture.ts` | `webserver_test.go` |
| — | `peer.go` (aliases of `packages/typert/protocol`), `launch.go` (Go glue) |

## 未移植（非宿主行为）

- `locale/*.json`、READMEs、`tsconfig.json`。

## Deviations

1. **Peer types.** `PeerID`, `Principal`, `PeerScope` and `OwnerPrincipal()` are aliases of
   `packages/typert/protocol` (DSH `@deepseek-ai/dsh-typert-protocol`), kept for existing imports.
2. **Route shapes.** DSH's `handler | resource` union becomes one `WebRoute`/`WebFallback` struct
   with `Handler` or `Resource` set; `auth` is either the `Auth` policy or an `AuthSelector`
   function. Handlers/resources return `error` (DSH: rejected promise); errors and panics are logged
   with DSH's text and answered with 400, as before. Resources return `*Response{Status, Header,
   Body}` instead of a WHATWG `Response`. The zero `WebAuthPolicy` means `required`.
3. **Events.** Same names (`webserver/entry-url|authorize|request|upgrade|index-inject`), emitted on
   the WebServer's plugin context; the typed `On*` helpers wrap `ctx.on`. `authorize` is a bail;
   kernel bail listeners that panic are swallowed, so a listener signals failure by returning an
   error (which fails the request with 400, like DSH's thrown listener). `index-inject` passes an
   `*IndexInjectionTable` (rows appended with `Push`) and the Peer.
   **Row order (Go-only `IndexInjection.Order`).** DSH's row order is exactly the listener order,
   which is its plugin *import arrival* order; this port's loader activates entries in tree order
   (D26), so one plugin's row would land in another position. A row may therefore carry an `Order`
   and is then stably moved behind every row with a lower order at collection time
   (`CollectIndexInjections` → `orderInjections`); rows of the same order keep the listener order,
   which is DSH's rule for the whole table. `Order` is a Go seam only: the row's JSON form is
   unchanged (`jsonMarshal` still emits exactly DSH's fields), and `RenderIndexInjections` keeps the
   order it is given. `api/remote-access` uses it for the `__DSH_REMOTE_ACCESS__` baseline so the
   served head matches the DSH reference byte for byte
   (`TestRowsWithAnOrderLandAfterTheListenerOrder`).
4. **Upgrades.** Go's net/http has no `upgrade` event: a request with `Connection: upgrade` is
   detected in the handler and served on an `UpgradeSocket` (ResponseWriter + Hijacker, `Destroy`,
   `End(raw)`). The upgrade handler owns the connection until it returns; the socket is then
   closed. Head bytes are not passed separately (they stay in the hijacked bufio reader). Denials
   write DSH's raw `HTTP/1.1 <status>` text responses.
5. **Compression.** `compression`'s decision order (threshold, `no-transform`, existing encoding,
   `Accept-Encoding` negotiation, `Vary`) is reproduced for gzip only; the compressible-type list is
   an approximation of `compressible`/mime-db.
6. **Host/Port.** IP literals use `net/netip` (mapped IPv4 unmapped, zones stripped); config errors
   keep DSH's texts. TLS loads PEM files via `tls.X509KeyPair`; tests generate a self-signed
   certificate at run time instead of DSH's checked-in fixture. The `http.Server` error log is
   discarded (Node prints nothing for handshake failures).
7. **`Config.host` transform is declared, not executed.** DSH's `host` member is
   `z.transform(z.string(), …)`: it validates and throws. The Go schema declares the same transform
   node (so `--dump-config-schema` carries DSH's `transform` marker and limitation), but its callback
   is a pass-through: this kernel replaces any schema rejection with the bare `invalid config`
   (HANDOFF §5, kernel item), so a throwing callback would lose DSH's message. `ParseConfig` runs the
   same checks — and `TestDeniesTheIPv4MappedWildcardThroughTheRealPluginLoad` asserts the message
   through a real plugin load.
8. **Launch helper (Go-only).** `Launch(ctx)` / `(*WebServer).Launch()` return the bound address,
   origin, `webserver/entry-url` entries and the login URL (first `Open` entry, else the base URL)
   — DSH's CLI does this inline.
