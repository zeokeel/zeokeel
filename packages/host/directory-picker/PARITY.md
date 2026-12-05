status: done

# PARITY — packages/host/directory-picker

DSH: `packages/host/directory-picker` (`@deepseek-ai/dsh-host-directory-picker` v0.2.3-alpha.3). Seam only; no Loader row.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ServiceName`, `Key`, capabilities, `DirectoryPickerError`, `Provide`) |
| `src/types.ts` | `types.go` (`DirectoryEntry`, `DirectoryListing`; JSON tags match the wire) |
| `tests/seam.spec.ts` | `seam_test.go` |

## Deviations

1. The abstract Service class is the `DirectoryPicker` interface plus `Provide(ctx, picker)`; the
   capability union is the `Capability` interface (`Kind()`), with `NativeCapability` /
   `BrowseCapability` as its shapes. `AbortSignal` → `context.Context`; `string | null` → `*string`.
