status: done

# PARITY — packages/host/frontend-static

DSH: `packages/host/frontend-static` (`@deepseek-ai/dsh-host-frontend-static` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/frontend-static.spec.ts` | `frontend_static_test.go` |

## 未移植（非宿主行为）

- `locale/*.json`、READMEs、`tsconfig.json`。

## Deviations

1. **Dist is an `fs.FS`.** `Plugin{FS}` serves from the given FS, defaulting to the embedded
   `github.com/zeokeel/zeokeel/frontend.FS`; `distIndex` is a slash path inside it and defaults to
   `dist/web/index.html` (DSH requires it, supplied by the web-app bundle via `!!js`). An absolute
   OS path still serves that directory from disk (`os.DirFS`).
2. **Traversal.** Paths are percent-decoded and cleaned (`path.Clean`) rather than
   `path.resolve`d; escaping the root is still 403, malformed escapes / NUL still error (400 via
   the webserver).
3. **Tests.** Use `fstest.MapFS` and a stand-in `connection` plugin (`packages/client/connection`
   is ported, but importing it here would drag the whole HTTP stack into this package's tests),
   reproducing the admission behaviour the spec relies on.
4. Caching, ETag (`W/"<b64url sha1>"`), `no-cache`, 304, MIME table, `<base href="./">`
   insertion and index-without-cache-headers match DSH.
