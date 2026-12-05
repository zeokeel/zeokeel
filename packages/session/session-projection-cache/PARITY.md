status: done

# PARITY — packages/session/session-projection-cache

DSH: `packages/session/session-projection-cache` (`@deepseek-ai/dsh-session-projection-cache`
v0.2.3-alpha.3). Loader row → `&Plugin{}` (inject `storageDomain`, `sessionProjections`, `sessions`);
service `sessionProjectionCache` (`Key`, `*SessionProjectionCache`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/spec.ts` | `spec.go` (`ProjectionCacheDomainSpec`: `session_projcache` v7, compatible 3–6, per-record, backup-and-skip) |
| `tests/cache.spec.ts`, `tests/fixtures.spec.ts` | `cache_test.go` (selected cases; `testdata/` holds the published v5 and synthetic v7 documents) |

## Deviations

1. Durable work (`sessions.flush` + table put) runs on one serial background worker per cache
   (DSH: fire-and-forget promises); the checkpoint cut and dirty reset stay synchronous in the listener.
   Disposal stops timers, drains the worker, then closes the domain.
2. `Write(ctx, session)` / `ColdSnapshot` / `HydratePrepared` / `CachedSnapshot` /
   `CachedPredecessorTitle` return errors and `ok` flags instead of throwing / `undefined`.
3. `CheckpointRecord` carries the row member order next to its `Rows` map. Written records use
   registration order (`SessionProjectionRegistry.Keys()`), and decoded records keep their document's
   order, so on-disk bytes match DSH. `TestRowsKeepRegistrationOrderOnDisk` pins this against
   `testdata/v7-row-order-session-doc.json`.
4. Not ported: the v3 whole-unit and v4/lineage-less fixture cases and the backup-and-skip case
   (covered by storage-domain's own tests).
