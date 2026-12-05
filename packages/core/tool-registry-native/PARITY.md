status: done

# PARITY — packages/core/tool-registry-native

DSH: `packages/core/tool-registry-native` (`@deepseek-ai/dsh-tool-registry-native` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-tool-registry-native` → `Plugin{}` (name `native-tool-registry`,
inject `tools`). No service, events or Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (`NativeToolRegistry` re-export, `NewNativeToolRegistry`) |
| — | `native_test.go` |

## Deviations

None beyond dsh-tools (`SetRoot` returns an error instead of throwing, which fails the activation).
