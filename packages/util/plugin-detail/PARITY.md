status: done

# PARITY — packages/util/plugin-detail

DSH: `packages/util/plugin-detail` (`@deepseek-ai/dsh-plugin-detail` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (re-exports only) |
| `src/types.ts` (also the `./types` subpath) | `types.go` |
| `src/files.ts` | `files.go` |
| `src/document.ts` | `document.go` |
| `src/response.ts` | `response.go` |
| `tests/document.spec.ts` | `document_test.go` (+ `DecodeURIComponent`, response tests) |
| `tests/files.spec.ts` | `files_test.go` |

## Deviations

1. **Async + AbortSignal → `context.Context`.** `DetailFiles` is an interface: `Key()`,
   `Read(ctx, path, maxBytes) (bytes, ok, err)` (ok=false is DSH `undefined`), and
   `Readme(ctx, dir, maxBytes) (*FoundFile, error)` (nil is `undefined`). `ReadFile` is the same
   signature as a func type. `ReadmeByName(ctx, read, dir, max, names)` takes nil for the default
   `README_NAMES`.
2. **`DetailFailure`** is `*DetailFailure{Reason, Message, Cause}` implementing `error`
   (`AsDetailFailure` unwraps). Messages are DSH's verbatim. A malformed locale JSON reports Go's
   `encoding/json` message after `<path>: ` instead of V8's `SyntaxError` text.
3. **`detailImage` → `ResolveDetailImage`** (Go cannot have the function and the `DetailImage` type
   under one name); it returns `*DetailImagePath` (nil = `undefined`). `detailImageResponse` →
   `DetailImageResponse(image *DetailImage, failure DetailFailureReason, cacheControl)` returning a
   `*Response{Status, Header, Body}` with `WriteTo(http.ResponseWriter)` instead of a fetch
   `Response`; same statuses, bodies, and headers.
4. **`fetchBody`** uses `net/http` with redirects disabled and followed by hand within the origin,
   exactly as DSH (max 3). `RemoteFileOptions` is `{Timeout time.Duration, Lifetime context.Context,
   Transport http.RoundTripper}`; `Transport` is Go-only (tests inject it where DSH stubs the global
   `fetch`). A cancelled caller ctx / lifetime returns `context.Cause` (DSH: the abort reason); a
   timeout is a `network` failure, as in DSH. Network messages use the transport's underlying error
   text (`*url.Error` unwrapped). Origins are compared as scheme + lowercase host + non-default port
   (`net/url` resolution instead of WHATWG `URL`).
5. `decodeURIComponent` / `encodeURIComponent` / `posix.normalize` / `posix.extname` /
   `TextDecoder` are re-implemented (`DecodeURIComponent`, `EncodeURIComponent` exported; the rest
   unexported) with JS semantics. `TextDecoder` replaces each invalid byte with U+FFFD (WHATWG
   replaces each maximal invalid subsequence) — only visible on malformed UTF-8.
6a. **`EmbeddedFiles`** is Go-only: the `DetailFiles` source of a package this build ships inside
   `embed.FS` (`frontend.FS`), offered beside `LocalFiles` so a bundle detail document, its images
   and its README read from a package that has no directory on the machine. Paths are package
   relative like every other source (the caller supplies the package's prefix); the byte limits, the
   `tooLarge` failure and the README name order are the shared ones. An absent file or directory is
   `ok=false`, as for a local read.
6. The DSH spec's non-`Error` rejection cases (`controller.error('reset')`, `reject('plain')`) have
   no Go analogue and are not ported.
