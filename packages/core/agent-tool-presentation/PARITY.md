status: done

# PARITY — packages/core/agent-tool-presentation

DSH: `packages/core/agent-tool-presentation` (`@deepseek-ai/dsh-agent-tool-presentation` v0.2.3-alpha.3,
deprecated upstream). Loader row `@deepseek-ai/dsh-agent-tool-presentation` → `Plugin{}` (name
`tool-presentation`, inject `tools`, config `{mode: 'native' | 'ptc'}` required). No service, events
or Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` |
| — | `presentation_test.go`, `ptc_mode_test.go` |

## Deviations / gaps

1. `mode: 'ptc'` plugs the `@deepseek-ai/dsh-tool-registry-ptc` Loader row looked up through
   `internal/registry` at activation (DSH imports it statically), so this package does not import the
   PTC registry; a build without that row fails PTC activation with "… is not available in this build".
   `ptc_mode_test.go` links the row and verifies the PTC root (`run_code` only).
