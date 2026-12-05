status: done

# PARITY — packages/util/launch-environment

DSH: `packages/util/launch-environment` (`@deepseek-ai/dsh-launch-environment` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/launch-environment.spec.ts` | `index_test.go` |

Service: `launchEnvironment` → `LaunchEnvironmentKey` (`cordis.ServiceKey[LaunchEnvironmentSnapshot]`).

## Deviations

1. `get`/`getFrom` return `(entry, ok)`; `path` absent → empty string (`json:"path,omitempty"`).
2. `ProcessEnvironment()` is exported (DSH reads `process.env` inline) so launchers can build the
   `process` layer the same way.
3. `credentials-local` currently carries a stand-in copy (`launch_environment.go`) with its own
   `LaunchEnvironmentKey` of an identical-but-distinct Go interface type; it should switch to this
   package (coordinator follow-up — outside this package's scope). The stand-in reads the process
   environment live in its fallback; DSH (and this port) snapshot it per `LaunchEnvironmentOf` call.
