status: done

# PARITY — packages/host/directory-picker-browse

DSH: `packages/host/directory-picker-browse` (`@deepseek-ai/dsh-host-directory-picker-browse` v0.2.3-alpha.3).
Loader row: `@deepseek-ai/dsh-host-directory-picker-browse` (mounted by directory-picker-auto). Config: `maxEntries: natural().min(1).default(1000)`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `collate.go`, `package.go` |
| `tests/service.spec.ts` | `service_test.go` |
| `locale/*.json` | — (served from the npm artifact) |

## Deviations

1. Name ordering (`localeCompare` with no locale) uses `golang.org/x/text/collate` for the process
   default locale, resolved like ICU: POSIX `LC_ALL` → `LC_MESSAGES` → `LANG` (set-but-empty = root,
   unset/`C`/`POSIX` = en-US) on Linux/macOS, `GetUserDefaultLocaleName` on Windows
   (`collate*.go`). x/text does not apply CLDR script reordering, so `collate.go` adds it for zh
   (Han; zh-Hant also Bopomofo), ja (Latin, Kana, Han) and ko (Hangul, Han) by grouping each code
   point's primary. Verified pairwise against Node 24 / ICU 78 for en-US, de-DE, sv-SE, zh-CN, zh-TW
   (`testdata/collation_node.json`, 115 names; one known pair differs: a compatibility character
   expanding to several letters, e.g. `Ⅻ`, is grouped by its first letter). Not matched: ja kanji
   (ICU uses JIS order) and ko hanja-by-reading tailoring, which x/text lacks; Windows/macOS locale
   resolution is untested against Node.
2. Filesystem error text in `directory-unreadable` / `directory-create-failed` messages is Go's
   (`open /x: no such file or directory`) instead of Node's (`ENOENT: no such file or directory, opendir '/x'`).
3. `raceAbort` is `RaceAbort(ctx, func() (T, error))`: the abandoned read keeps running in a goroutine;
   directory streaming uses `(*os.File).ReadDir(64)` batches instead of `opendir().read()`.
