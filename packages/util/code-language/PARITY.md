status: done

# PARITY — packages/util/code-language

DSH: `packages/util/code-language` (`@deepseek-ai/dsh-util-code-language` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/code-language.spec.ts` | `index_test.go` |

## API

- `LanguageForPath(path) (string, bool)` — DSH `languageForPath` (`undefined` → `ok=false`).
- `ReadLangHintForPath(path) (string, bool)` — DSH `readLangHintForPath`.
- `CodeHighlightExtensions []string` — DSH `CODE_HIGHLIGHT_EXTENSIONS`, same order.

## Deviations

None in behavior. The `Object.prototype` key concern does not exist in Go maps; the spec
cases (`foo.constructor`, …) are still ported.
