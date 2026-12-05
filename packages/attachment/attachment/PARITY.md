status: done

# PARITY — packages/attachment/attachment

DSH: `packages/attachment/attachment` (`@deepseek-ai/dsh-attachment` v0.2.3-alpha.3). Pure seam; DSH has no Loader row for it.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service `attachments`, `AttachmentStore` interface, `Unsupported`, `ValidateImageBatch`, `SaveImagesDefault`, `AdmitPromptContent`) |
| `src/types.ts` | `types.go` |
| `src/brand.ts` | `brand.go` |
| `src/error.ts` | `error.go` |
| `src/admission.ts` | `admission.go` |
| `src/request-projection.ts` | `request_projection.go` |
| `tests/*.spec.ts` | `attachment_test.go` (projection tables, admission, prompt admission) |

## Deviations

- The abstract class becomes an interface. Its concrete base methods are package functions. `Unsupported` supplies the default rejections.
- `isAttachmentError` is `IsAttachmentError(err)`, which matches on the code set.
- Async iterables become `io.Reader`/`io.ReadCloser`. A file stream reports integrity failures as the read error at EOF.
