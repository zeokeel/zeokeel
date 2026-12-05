status: done

# PARITY — packages/context/file-reference

DSH: `packages/context/file-reference` (`@deepseek-ai/dsh-file-reference` v0.2.3-alpha.3). Library
package: no Loader row; exports the `fileReferences` service contract and the `@`-mention grammar.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`FileReferenceService`, `ServiceName`, `Key`, `FileReferencePrompt`) |
| `src/grammar.ts` | `grammar.go` (`ActiveAtTokenAt`, `FormatFileMention`) |
| `src/types.ts` | `types.go` |
| `tests/grammar.spec.ts` | `grammar_test.go` |

## Deviations

1. `activeAtToken` is exported as `ActiveAtTokenAt` (the type `ActiveAtToken` takes the name).
   Cursor columns are UTF-16 code units and whitespace is the JS `\s` class, as in DSH.
2. `FormatFileMention` returns `(string, bool)` for DSH's `string | undefined`.
