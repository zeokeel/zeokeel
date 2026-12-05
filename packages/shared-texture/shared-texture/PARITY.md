status: done

# PARITY — packages/shared-texture/shared-texture

DSH: `packages/shared-texture/shared-texture` (`@deepseek-ai/dsh-shared-texture` v0.2.3-alpha.3). Row registered.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service `sharedTexture`, `Provide`, desktop frame receiver key) |
| `src/types.ts` | `types.go` |
| `tests/shared-texture.spec.ts` | `shared_texture_test.go` (both cases: a subclass registering `ctx.sharedTexture` and withdrawn with its fiber; the Loader entry providing nothing) |

## Deviations

- The Host plugin is a no-op seam, as in DSH: a desktop shell provides the implementation.
- `AbortSignal`/timeout arguments become `(context.Context, timeout)`.
- `SharedTextureNativeSink` is an opaque `unsafe.Pointer` (the `dsh_shared_texture_sink_v2`
  function table); Go only passes it to the native addon, exactly as DSH's unique-symbol object.
- `AdapterLUID` returns `(string, bool, error)`: DSH's `null` (outside Windows, or unreadable) is
  `ok == false`.

## 未移植（非宿主行为）

- `src/client/index.ts`（浏览器半边：`VideoFrame` 租约、`dshDesktop.textures` 全局）由已发布的
  DSH 前端产物提供，按 CONVENTIONS §3 不移植；本包没有 `*.client.spec.ts`。