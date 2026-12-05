status: done

# PARITY — packages/web/web-fetch-http

DSH: `packages/web/web-fetch-http` (`@deepseek-ai/dsh-web-fetch-http` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-web-fetch-http` (base profile `web-fetch-http`); plugin name `web-fetch-http`,
inject `['web']`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Config`, `Plugin`, `DefaultUserAgent`, limit assertions) |
| `src/provider.ts` | `provider.go` (`HttpFetchProvider`, `LocalFetchProviderID`), `description.go` |
| `src/policy.ts` | `policy.go`, `decoder.go` (Go-only TextDecoder over x/text), `decoder_test.go` |
| `src/transport-failure.ts` | `transport_failure.go` |
| `tests/fetch-http.spec.ts` | `fetch_http_test.go` (+ e2e `web/listProviders` vs the reference trace) |
| `tests/proxy.spec.ts` | `proxy_test.go` |
| `tests/network-error.spec.ts` | `network_error_test.go` |

## Deviations

1. **Charsets.** DSH decodes with Node's `TextDecoder`. `decoder.go` resolves labels with
   `golang.org/x/text/encoding/htmlindex` (the WHATWG label table; ASCII-whitespace trim only, the
   `replacement` labels throw as in Node) — identical to Node for all 228 WHATWG labels. UTF-8
   (fatal/replacement, streaming tail) and UTF-16LE/BE stay hand-written; windows-1252 and the other
   single-byte encodings decode through x/text charmaps with WHATWG's C1 mapping for 0x80–0x9F
   (x/text leaves those undefined), byte-identical to Node for all 256 bytes of all 29 single-byte
   encodings; multi-byte encodings use x/text's WHATWG decoders. Node uses ICU converters for the
   CJK encodings, which differ from the WHATWG indexes x/text implements on some inputs: a lone
   0x80 in big5/euc-jp/euc-kr (ICU U+0080, x/text U+FFFD) and 0x80 in shift_jis (the reverse), GBK
   user-defined areas (ICU PUA, x/text U+FFFD), Big5-HKSCS and euc-kr `€`/`®` codes (ICU PUA/U+FFFD,
   x/text the WHATWG characters), and iso-2022-jp 0x0E/0x0F and back-to-back escapes (ICU U+FFFD,
   x/text passes through). Ordinary GBK/GB18030/Shift_JIS/EUC-JP text decodes identically
   (`testdata/textdecoder_node.json`). The DSH case "keeps single-label GBK decoding" is ported as is.
   A UTF-16 lead surrogate pending at EOF together with an odd final byte now yields one U+FFFD,
   as in Node.
2. **Transport errors.** undici's `TypeError: fetch failed` is net/http's `*url.Error`; Node system
   codes come from Go's typed errors: `*net.DNSError` (ENOTFOUND / EAI_AGAIN / EAI_FAIL),
   `syscall.Errno` inside `*net.OpError`, dial timeout → `UND_ERR_CONNECT_TIMEOUT`, other I/O
   timeouts → `ETIMEDOUT`, x509 hostname/unknown-authority/expired errors → OpenSSL codes,
   `io.EOF`/`io.ErrUnexpectedEOF` → `UND_ERR_SOCKET` with detail "other side closed" (so the
   closed-connection messages match DSH verbatim). Any error exposing `ErrorCode() string` carries
   its own code. Cause-following stops at the first coded error (Go chains continue below the
   point Node reports); a Go aggregate is `Unwrap() []error`. Detail text is Go's error text
   (e.g. `dial tcp …: connect: connection refused`), and the 500-char cut counts runes.
3. **Proxy.** Requests use `http.DefaultTransport` read per request, which
   `packages/util/http-proxy` replaces on install (DSH: undici's global dispatcher). Go's default
   transport also negotiates gzip transparently, as undici fetch does.
4. **URL parsing.** `net/url` plus a WHATWG-style normalization (lower-case host, default port
   elided, `/` for an empty path) stands in for `new URL`; exotic inputs WHATWG would repair
   (e.g. `http:host`) are rejected as `WEB_INVALID_URL`.
5. **Character cap.** `maxBodyChars` counts UTF-16 code units like JS `length`; a surrogate pair
   straddling the cut is dropped whole instead of leaving a lone high surrogate.
6. Body cancellation is `Body.Close()` (net/http closes an unread connection).
