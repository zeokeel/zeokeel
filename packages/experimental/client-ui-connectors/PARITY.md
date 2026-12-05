status: done

# PARITY — packages/experimental/client-ui-connectors

DSH: `packages/experimental/client-ui-connectors`
(`@deepseek-ai/dsh-client-ui-connectors` v0.2.3-alpha.3, optional bundle).
Loader row `@deepseek-ai/dsh-client-ui-connectors` → `&Plugin{}`; the bundle's
`cordis.patch.yml` inserts it as `client-ui-connectors`. Provides the
`connectors` service and its Remote methods `connectors/watchServers`
(stream), `connectors/saveServer(draft, revision, id?)`,
`connectors/removeServer(id, revision)`, and
`connectors/setServerEnabled(id, enabled, revision)`, with the error codes
`connectors/conflict` and `connectors/refused`, matching
`lib/typert.remote-client.js`. Reuses `configEditor`, `pluginManager`,
`credentials`, `mcpManager`, and (optionally) `mcpAccounts`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/server-form.ts` | `server_form.go` |
| `src/server-copy.ts` | `server_copy.go` (all eight languages, verbatim) |
| `src/types.ts` | `types.go` |
| `tests/custom-servers.spec.ts` | `custom_servers_test.go` (every case, over the spec's doubles) |
| `tests/server-form.client.spec.ts` | `server_form_test.go` (every case: the module is shared with the host, which validates and writes drafts with it) |
| — | `e2e_test.go` (Go-only: every Remote method through the real gateway, HTTP and `/api/remote.mux`, wire names/shapes/error envelopes) |
| — | `composition_test.go` (Go-only: the bundle patch row verbatim in a real profile with the real config-editor, plugin-manager, mcp-manager, credentials-local, and HMR rows; list, save, switch, conflict, remove) |

## 已移植的行为

- Listing: every `@deepseek-ai/dsh-mcp-manager/server` row with a string
  `serverName`, its state (`on` / `off` / `failed` with the row's error,
  including a `disabled` expression that throws), its editable raw config,
  whether it is inherited from a bundle layer, and a revision over the rows;
  `{"available":false}` when one of the required services is missing.
- `watchServers` yields the current listing, then a new one after app boot,
  config reload, every plugin-manager change, and every settled change of this
  service (refused ones included); streams end with the plugin.
- `saveServer`: draft validation (DSH problems and messages), name collision,
  stale revision (`connectors/conflict` with `details.server`), secrets written
  to `credentials` as `${credential:…}` refs before the row, the row inserted
  or edited through `configEditor`, credentials no longer referenced released,
  refusal of rows holding `!!js` expressions; changes are serialised FIFO.
- `removeServer` / `setServerEnabled`: revision checks, inherited rows
  refused, plugin-manager refusals mapped to `connectors/refused` with the
  manager's diagnostic, owned credentials released on remove.
- Account rows: with `mcpAccounts`, each listed server registers its account
  copy (`server-copy.ts`), following list changes; read failures are logged
  with DSH's warning text.

## 偏离

1. **Services are resolved by name and asserted to narrow interfaces**
   (`Editor`, `PluginSwitch`, `CredentialStore`, `ServerManager`,
   `AccountRegistry`), with adapters over the real `configeditor` and
   `loader.Entry`. DSH's spec swaps fakes in with `ctx.provide`; the kernel's
   typed service store cannot hold a different concrete type, so the doubles
   are provided under the DSH names (same precedent as tool-session-control).
2. **Map key order.** Go maps are unordered: rows are read from the entry and
   `DraftFromEntry` lists headers/env rows by sorted key; configEditor writes
   config objects with sorted keys (its accepted deviation). DSH keeps
   insertion order. Content is identical. Row and nested configs are read
   through `sf.Members`, so the ordered `*sf.Object` a YAML/JSON patch produces
   (D12) and a plain Go map read the same way — the Connectors form sees the
   same members either way, and the member order itself is not carried into the
   form (the same accepted deviation as above).
3. **Row state is read concurrently** (`readRows` waits for every row's
   settle in parallel), as DSH's `Promise.all` does; order of the result is
   the row order.
4. Minimal shared additions, each a thin exposure of existing behaviour:
   - `third_party/loader` `(*Entry).DisabledState()` — DSH's `entry.disabled`
     getter throws for a failing expression and the listing reports that
     message as `failed`; Go's `Disabled()` swallowed the error.
   - `packages/boot/config-editor` `EditRowChecked` — DSH's `editRow` callback
     may throw (stale-row conflict) on an inactive row; only the
     active-only `EditChecked` existed.
   - `packages/util/plugin-market-index` `URLProtocol` — DSH validates URLs
     with `URL.canParse` + `protocol`; reuses the existing WHATWG parser.

## 未移植（非宿主行为）

- `src/client/**` (ConnectorsTab, CustomServersSection, ServerDetail,
  AddServerAction, stores, locales, mount, CSS, assets): browser UI, served
  from the npm build.
- `tests/browser-plugin.client.spec.ts`, `tests/connectors-store.client.spec.ts`,
  `tests/connectors-tab.client.spec.tsx`, `tests/custom-servers.client.spec.tsx`,
  `tests/custom-servers-store.client.spec.ts`: client UI/store behaviour.
- `tests/generated-remote-stub.ts`: the client's Remote stub (the Remote
  surface is covered by `e2e_test.go`).
- `locale/*`, `README*`, `docs/*`, `icon.svg`: documentation and assets.
