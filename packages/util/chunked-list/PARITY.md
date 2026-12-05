status: done

# PARITY — packages/util/chunked-list

DSH: `packages/util/chunked-list` (`@deepseek-ai/dsh-chunked-list` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/chunked-list.spec.ts` | `index_test.go` |

## Deviations

1. The empty list is `nil` (DSH `undefined`); `iterateChunkedList` returns an `iter.Seq[T]`.
2. `chunkedListSchema(valueSchema)` (zod) → `ParseChunkedList(data, decodeValue)`: the same rules
   (1..64 values per chunk, recursive `previous`, unknown fields rejected), with the per-value
   schema as a caller `ValueDecoder`. `StrictJSON[T]` is the plain encoding/json decoder.
   `"previous": null` is treated as absent (zod would reject it; DSH never writes it).
3. Checkpoint JSON is identical (`values` then `previous`, `previous` omitted at the oldest chunk).
