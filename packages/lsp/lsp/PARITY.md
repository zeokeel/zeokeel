status: done

# PARITY — packages/lsp/lsp

DSH: `packages/lsp/lsp` (`@deepseek-ai/dsh-lsp` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Lsp`, `LspError`, `FinalExtension`, `Plugin`) |
| `src/types.ts` | `types.go` |
| `src/brand.ts` | `brand.go` |
| `tests/lsp.spec.ts` | `lsp_test.go` (every case) |

Loader row `@deepseek-ai/dsh-lsp` → `Plugin{}` (no Config/inject), service `lsp` (`Key`, `*Lsp`).
`LspProvider` is a Go interface (`ID`, `ExtensionToLanguage`, `Query(signal, request)`).

## Deviations

1. `RegisterProvider(ctx, provider)` takes the calling fiber's context (DSH: Service caller
   `this.ctx`) and returns `(dispose, error)`; errors are `*LspError` with DSH codes and messages.
2. `extensionToLanguage` is a Go map, so validation walks its keys in sorted order (DSH: object
   insertion order); with several invalid keys the reported one may differ.
3. `Query(signal, request)` — `signal` is a `context.Context` (nil allowed), forwarded verbatim.
4. `LspQueryResult` is a struct with `Kind` plus arm fields; JSON (un)marshals to the DSH union
   (`{kind:'locations',locations,resolvedWorkspaceUri}` / `{kind:'hover',hover|null}`).
