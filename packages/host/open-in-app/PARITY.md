status: done

# PARITY — packages/host/open-in-app

DSH: `packages/host/open-in-app` (`@deepseek-ai/dsh-host-open-in-app` v0.2.3-alpha.3).
Loader row: profile `bundle/web-app` entry `open-in-app` (config `probeTimeoutMs`, `iconTimeoutMs`,
`launchWatchMs`: number step 1, min 1, max 600000, required). Injects `webServer`, `subprocess`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/shared.ts` | `shared.go` |
| `src/catalog.ts` | `catalog.go` (catalog verbatim, flattened locator struct) |
| `src/resolver.ts`, `src/internals.ts` | `resolver.go`, `launch_env.go`, `launch_unix.go`, `launch_windows.go` |
| `src/icons.ts` | `icons.go` |
| `tests/host-routes.spec.ts` | `routes_test.go` (through the real webserver + subprocess-local) |
| `tests/resolver.spec.ts`, `tests/launch-detached.spec.ts` | `resolver_test.go` (subset) |
| `tests/icons.spec.ts` | — (Linux SVG path covered by `routes_test.go`; macOS/Windows extraction untested) |

Routes (owner-only; 403 `{"code":"forbidden","message":"owner access required"}`):
`GET /open-in-app/apps` → `{"apps":[...]}` (`no-store`); `GET /open-in-app/icon/<id>` (prefix);
`POST /open-in-app/open` → `{"ok":true}` / 400 / 404 / 405 (`Allow`) / 413 / 415 / 502 JSON as in DSH.

## Deviations

1. Numeric `localeCompare(…, {numeric:true})` for versioned install directories is approximated
   (digit runs by value, other runs case-insensitive).
2. `internals.catalog` is the package variable `Internals.Catalog`; non-zero fields override (`SSH`
   is `*bool` so a test can force false).
3. Launch watch: a child alive at the window's end is left running and reaped by a goroutine
   (Node `unref`). Windows detach uses `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`.
4. The icon id is taken from the escaped path (WHATWG `pathname` keeps percent-encoding).
