status: done

# PARITY — @deepseek-ai/cordis-plugin-include (DSH `vendor/include`)

| DSH file | Go file | Status |
| --- | --- | --- |
| `src/patch.ts` | `patch.go` | `applyPatches` (`ApplyPatches`), `ensureIds`, `ensureInsertIds`, `PatchIndex`, `routeJournal` (`RouteJournal`) ported |
| `src/index.ts` | `index.go` | YAML dialect reader, `ConfigFileError`, Include read path, journal, write-back (`commit`/`flush`/`read`/`write`) ported; `stringifyEntryYaml` → `stringify.go`; `parseSyntax`/`seek`/`findEntry`/`getLocation` → `syntax.go` |
| `src/journal.ts` | `journal.go` | ported (`JournalRecord`, `diffOptions`, `mergeRecords`, `record`, `flatten`, `applyChanges`, `detach`, `place`, `applyJournal`, `reconcile`) |
| — | `compose.go` | Go-only: app-boot's `composeEntries` / `parsePatchList` / `loadOverlayPatches` / `loadOptionalPatches` |
| — | `stringify.go` | Go-only: `StringifyEntryYAML` (eemeli stringifier port) and `JSON.stringify(data, null, 2)` |

## 未移植

（无。`getLocation` 与校验问题的文件位置已移植，见偏差 1 与 6a。）

## Deviations

1. **YAML library.** DSH uses the `yaml` package (YAML 1.2 core schema +
   `!!js`). Go uses `gopkg.in/yaml.v3` nodes with our own core-schema scalar
   resolution (`0o17`→15, `0x1F`→31, `0b101`/`yes`/dates stay strings, `~`→null),
   `!!js` → `loader.JsExpr`, unknown tags → `Unresolved tag: …`, alias errors
   `Unresolved alias: *x` / `Alias *x must follow its anchor`. Error positions
   come from yaml.v3 and are line-only (column 1) and may differ by one line
   from DSH; alias errors carry no position.
2. **Numbers decode as `float64`** (also written as `1`, not `1.0`).
3. **Config member order is a JavaScript object's own-key order (D12, done 2026-12-05).**
   `ParseEntryYAML` reads every mapping as an ordered `sessionformat.Object`, so a
   plugin's `config` keeps the order the file declares (array-index keys ascending
   first, as JS requires), exactly like `document.toJS()`. `NormalizeEntryRows`
   converts only the *entry and patch rows* to the Go map carrier the Loader mutates
   in place; every value under a leaf entry's `config` stays ordered, and
   `stringify.go` writes an ordered object in its own member order. The plugin-config
   half of the old deviation is therefore gone: a `b, a, c` table reaches the plugin
   as `b, a, c` (`TestConfigKeepsItsYAMLMemberOrderThroughTheLoader`) and the shipped
   preset table keeps its bundle order (`TestGoldenBaseWebApp` asserts
   `read-only, workspace-write, danger-full-access`).
   **Remaining deviation:** an entry row's own option keys (`id`, `name`, …) are
   still written in the Loader's `sortKeys` order — `id`, `name`, the rest sorted,
   `config` last — because rows are Go maps by construction. Reading, writing and
   re-reading stay idempotent and DSH reads the result; only that byte layout
   differs.
4. **Journal and write-back.** Every `EntryTree` mutation (`Create`, `Remove`,
   `UpdateAt`, cross-tree moves) is journaled with the delta it carried, merged
   per id (create+remove cancels, moves and changes fold), routed back into the
   file or into the patch that owns the key (`RouteJournal`), and written
   through a temp file plus a rename. A re-read reconciles the journal
   three-way against the file (the file wins, conflicts are logged), a missing
   or unparsable file keeps the change in memory, `Flush` retries and reports
   `config file %s has N unsaved change(s)` while a change is still pending, and
   `stop` drains what the user last did. Patch-owned changes are persisted
   through the parent entry (`Entry.SaveConfig`, DSH's `fiber.update` +
   `internal/commit`).
   4a. **Read-only probe.** DSH checks `access(path, W_OK)`, which always
   succeeds for root; Go checks the file's mode bits (`own-write` absent is
   read-only), which is what "read-only" means for the product and keeps the
   behavior deterministic under any user.
   4b. **Rename retries.** A transient `EACCES`/`EPERM`/`EBUSY` (Windows lock) is
   retried up to 10 times with the same backoff as DSH.
   4c. **Anonymous ids** are reused across re-reads for identical anonymous rows
   in the same group, so editing a neighbor does not restart them; assigned ids
   are written on the next write.
   4d. **Serialization.** A tree mutation and the reconcile cannot interleave
   (`loader.EntryTree.Mutation`); DSH gets this from the microtask queue. Tests
   that mutate a file-backed tree twice rely on `Flush` between the mutations,
   as DSH's awaits do.
   4e. **Reconcile echoes are ordered by sequence, not by content.** DSH
   reconciles in the microtask queue, so a composition computed before a nested
   Include routed its patches can never be delivered after it. The port
   reconciles on a worker goroutine while the nested Include routes through
   `Entry.SaveConfig` on its own, so an older composition can still reach the
   child after the child replaced its config. Every delivery therefore carries
   the parent tree sequence it was computed from (`loader.EntryTree.Seq`,
   threaded through `loader.TreeCarrier.UpdateConfig`) and every route records
   the sequence it advanced that same tree to (`Entry.SaveConfig` returns it);
   a delivery older than the last local write is dropped
   (`staleConfigLocked`), because taking it would roll the patches back and the
   next route would persist the rollback. The tree writes its journal in the
   same round and mounts the merged result again with a newer sequence, so
   nothing is lost. Comparing sequences instead of contents is what keeps an
   A → B → A rollback working: the delivery that restores A is newer than the
   last write, so it wins, while a config that merely repeats an earlier one is
   no longer mistaken for an echo. A write requested in the same worker round
   as a read is retained, so an unchanged file cannot swallow a pending write
   (the read has nothing to merge).
5. **`ApplyPatches` keeps non-mapping rows in a separate field.** `PatchResult.Data` holds the
   composed list as entries (rows that are not mappings are left out, which is what the
   config-editor and app-boot callers want), while `PatchResult.Rows` holds the list exactly as it
   is mounted, non-mapping rows included, so the group that receives them rejects them with
   "entry must be an object" as in DSH (they can only arrive through a patch `insert`; a file is
   rejected earlier by `ReadEntryFile`). The tree reconcile uses `Rows`.
   Residual: `ComposeEntries` (the `composeEntries` port that app-boot and the config-editor
   use) still returns the entry-only view with a `[]loader.EntryOptions` signature, so a
   non-mapping row in a bundle/profile patch layer is still dropped on that path instead of
   being rejected by the profile reconcile; it would need the same `[]any` signature change in
   `packages/boot/app-boot`.
6. **Warn format.** `Warn` receives DSH's format strings verbatim (`%C`);
   `FormatWarn` renders `%C` JSON-quoted as app-boot's `composeEntries` does.
6a. **Source positions.** `syntax.go` keeps the parsed YAML document of the file that was read
   (a `.json` file is read as YAML for this purpose, as DSH's `parseSyntax` does, since JSON is a
   YAML subset) and `Include.GetLocation` answers from it: a value a patch overrides points at
   that patch's key, a value a patch `insert`ed points inside the insert, and everything else
   points at the file — resolved through the parent entry when the patch lives in a parent file,
   so a nested include's diagnostic names the outer file. A path whose first key is pending in
   the journal, an entry pending removal, and a tree that has not read its file yet have no
   position, exactly as in DSH. A collection is represented by the key that holds it; a path
   that leaves the file falls back to its deepest written ancestor. Columns are yaml.v3's
   (runes, not UTF-16 code units — an astral character shifts later columns by one).
7. **Test/spec note.** `scripts/cordis-include-journal.spec.ts` is translated in
   `journal_test.go` (merge orderings, file wins a conflict, unsaved edits over
   a missing/invalid file, patch-owned routing into the parent file, read-only
   retry, file-driven removal keeps the text, config change keeps persisted
   edits, anonymous id/fiber stability, cross-tree moves, member transfer). The
   conflict *log line* is asserted through `journal.go`'s `Reconcile` unit
   coverage instead of a logger spy (the port has no logger exporter seam).
   The position cases of `scripts/cordis-loader-rc9.spec.ts` (a file value, a
   patch override and an insert resolved into the parent file, a non-mapping
   entry's position, a runtime change losing its position, a changed path
   restarting the entry) are in `location_test.go`; the non-mapping `insert` row
   is in `patch_test.go`.