status: done

# PARITY — packages/util/output-retention

DSH: `packages/util/output-retention` (`@deepseek-ai/dsh-output-retention` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/output-retention.spec.ts` | `output_retention_test.go` |

## API

`Omitted` (+ `OmittedNone|Exact|Unknown`), `PushDecision`, `RetainedItems[T]`, `RetainedText`,
`ItemRetentionStrategy`, `TextRetentionStrategy` (`TextHead|TextTail|TextHeadTail`),
`RetentionNotice`, `RetentionLimit`/`HeadTailLimit`, `NoticeUnit` (`UnitItems|Bytes|Chars|Lines`),
`NewItemRetainer[T]` → `Push`/`Finish`, `NewTextRetainer` → `Push([]byte)`/`PushString`/`Finish`,
`DescribeOmitted`, `FormatRetentionNotice`, `TruncateWithoutSplittingSurrogatePair`.
All result types marshal to DSH's JSON shapes (`{kind}` / `{kind:'exact',count}`, limit as number
or `{head,tail}`).

## Deviations

1. **Constructors return errors** instead of throwing; messages are DSH's
   (`maxItems must be a non-negative integer`, …). Budgets are `int`, so the "non-integer" arm
   cannot occur. An unknown text strategy kind is an error (DSH's switch has no default).
2. **`push(Uint8Array | string)` split** into `Push([]byte)` and `PushString(string)`. `Push`
   keeps references to the chunk (as DSH keeps subarrays); callers must not mutate it.
3. **Decoding** reproduces WHATWG `new TextDecoder().decode()` exactly (non-fatal, one U+FFFD per
   maximal ill-formed subpart, leading UTF-8 BOM stripped) rather than Go's per-byte replacement;
   verified against Node 24 in `TestDecodeUTF8MatchesTextDecoder`.
4. **`truncateWithoutSplittingSurrogatePair`** still measures UTF-16 code units. Go strings cannot
   carry lone surrogates, so the cut always lands on a rune boundary; an astral character that
   would be split is dropped whole — identical output to DSH for well-formed text.
5. `RetentionNotice.limit` (`number | {head, tail}`) is `RetentionLimit{Count, HeadTail *HeadTailLimit}`.
6. Not a plugin: no registry row.
