status: done

# PARITY — packages/bundle/acp-app

DSH: `packages/bundle/acp-app` (`@deepseek-ai/dsh-acp-app` v0.2.3-alpha.3). The ACP profile bundle:
automation-only JSON-RPC stdio and process lifecycle over dsh-base.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `ACPAppStartupKey`, the zero-option program) |
| `cordis.patch.yml` | `rows.go` (`Rows`: `acp-app-startup`, `acp`) |
| `tests/acp-app.spec.ts`, `tests/startup.spec.ts` | `startup_test.go` (readiness, help without transport, unknown option) |
| — | `rows_test.go` (table pinned to the published patch) |

## Deviations

1. **No commander.** Same approach as `bundle/sdk-app`: the zero-option program accepts only
   `-h/--help` and reports help/rejections through `CommanderError`.
2. **Readiness service name** is `acpAppStartup` (DSH `ACP_APP_STARTUP_SERVICE`); the ACP bridge row
   waits for it before claiming stdio.

## 未移植（非宿主行为）

- Nothing host-behavioural.
