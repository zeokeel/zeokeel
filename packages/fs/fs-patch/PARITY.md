status: done

# PARITY — packages/fs/fs-patch

DSH: `packages/fs/fs-patch` (`@deepseek-ai/dsh-fs-patch` v0.2.3-alpha.3). Pure library (no Loader row).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/types.ts` | `types.go` |
| `src/parse.ts` | `parse.go` |
| `src/apply.ts` | `apply.go` |
| `tests/*.spec.ts` | `parse_test.go`, `apply_test.go` (full) |

## Deviations

- `ParsePatch` returns `([]*PatchOperation, error)`; the thrown `PatchParseError` is `*PatchParseError{LineNumber, Reason}` with the same message.
- Union types become structs with a `Kind` field; `MarshalJSON` emits DSH's per-kind JSON shape and key order.
