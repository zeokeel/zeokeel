status: done

# PARITY — packages/api/remote-access

DSH: `packages/api/remote-access` (`@deepseek-ai/dsh-api-remote-access`), Host half. Loader row
`@deepseek-ai/dsh-api-remote-access`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`RemoteAccessService`, `remoteAccess/follow`, index injection) |
| `src/types.ts` | `types.go` |
| `src/snapshot.ts` | `snapshot.go` |
| `tests/remote-access.host.spec.ts` | `remote_access_test.go` (selected cases + e2e follow) |

Not ported: `src/client/**`, `tests/client-access.client.spec.ts`.

## Deviations

1. The service is provided under `remoteAccess` with Go type `*RemoteAccessService`; the Gateway
   resolves the same entry through `gateway.RemoteAccessKey` (interface `gateway.RemoteAccess`).
2. Policies return errors (`Bindings`, `Explain`, conditions) instead of throwing; panics are also
   contained as `policy-failed`. `explain()` is the optional `RemoteAccessExplainer` interface; ""
   means `no-allow`.
3. `allows()` takes the invocation explicitly (DSH reads `this.ctx.invocation`).
4. Principals compare by Go value equality (the Go `Principal` carries only `kind`), standing in
   for DSH's canonical JSON.
5. Follower wake-ups coalesce through a 1-slot channel (DSH: dirty flag + resolver).
6. **The index baseline row is ordered last.** DSH appends
   `globalThis["__DSH_REMOTE_ACCESS__"] = {"type":"baseline",…}` after the client module registry's
   boot rows because its `webserver/index-inject` listener runs later; this port's entry activates
   earlier (D26 entry order), so the row is pushed as
   `webserver.OrderedGlobalRow(…, 1)` — `webserver.IndexInjection.Order` is the Go seam that
   reproduces DSH's row position without reordering entries. The served head then matches the DSH
   reference trace (`testdata/dsh/boot-empty-home.ndjson`: the baseline script follows
   `__DSH_BOOT__`; pinned by `TestE2EFollowOwnerBaseline` and apps/cli's
   `TestWebProfileServesTheClientGraph`).
