status: done

# PARITY — third_party/fetch-file

DSH: `vendor/fetch-file` (`@deepseek-ai/cordis-fetch-file` 1.0.4-alpha.2). Library, no Loader row.

| DSH file | Go file |
| --- | --- |
| `src/node.ts` | `node.go` (`FetchFile`, `Options`) |
| `src/browser.ts` | — (browser build) |
| `tests/node.spec.ts` | `node_test.go` |

## Deviations

1. Returns `*http.Response` (DSH: WHATWG `Response`); `signal` is a `context.Context`.
2. Content sniffing uses `http.DetectContentType` over the first 4100 bytes instead of `file-type`;
   textual results count as "no signature" (as `file-type` returns undefined for text), then the
   extension decides through `mime.TypeByExtension` (DSH: `mime-types` `contentType`). Some rare
   binary formats `file-type` knows are typed by extension instead.
3. One read stream serves both sniffing and the body (DSH opens the file twice). The vitest
   stream-mock case (abort during sniffing destroys the stream) has no Go counterpart; an abort
   after opening closes the file and fails with the cause.
