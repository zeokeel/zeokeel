status: done

# PARITY — packages/api/workspace-controller

DSH: `packages/api/workspace-controller` (`@deepseek-ai/dsh-api-workspace-controller`
v0.2.3-alpha.3), Host half. Loader row `@deepseek-ai/dsh-api-workspace-controller` (web-app bundle).
Services `workspaceController` (`Key`) and `directoryPickerController` (`DirectoryPickerKey`, child
plugin pending until `directoryPicker` exists). Registers the typert resource `workspace`
(field `workspaceId`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (Config, `Plugin`, `WorkspaceController.InitializeDefault/Follow`) |
| `src/commands.ts` | `commands.go` |
| `src/feed.ts` | `feed.go` |
| `src/directory-picker.ts` | `directory_picker.go` |
| `src/default-directory.ts`, `src/default-workspace.ts` | `default_directory.go` |
| `src/types.ts` | `types.go` |
| `tests/workspace-controller.host.spec.ts` | `e2e_test.go` (through the real gateway, incl. the empty-home trace responses) |
| `tests/directory-picker.host.spec.ts`, `tests/default-directory.host.spec.ts` | `directory_picker_test.go` (selected cases) |

Remote methods: `workspace/{create, initializeDefault, rename, delete, insertBefore,
insertSessionBefore, archiveSession, unarchiveSession, pinSession, unpinSession}` (unary,
parameter `request`; `initializeDefault` takes only the signal) and `workspace/follow` (stream);
`directoryPicker/{pick, list(path?), createDirectory(path, name)}`.

Empty home (`testdata/dsh/boot-empty-home.ndjson`): `workspace/follow` opens with
`{"type":"baseline","value":{"items":[],"archivedSessionIds":[],"pinnedSessionIds":[]}}`, and
`workspace/initializeDefault` answers DSH's `gateway/internal` `spawn xdg-user-dir ENOENT` when
`xdg-user-dir` is missing (reproduced, not fixed).

## Deviations

1. Streams: the feed's follower is a mutex-guarded queue; the baseline and the follower's
   registration happen under one lock.
2. `createDirectory` validation issues are a hand-built zod-like issue list (`code: custom`).
3. `ValidateDocumentsDirectory`/`DefaultWorkspaceDirectoryPath` take an explicit platform
   (`DocumentsDirectoryInternals`) instead of `process.platform`; `Plugin.Internals` injects them
   for tests. `win32.join`/`normalize` are a small port (fully qualified paths only).
4. Request payloads decode leniently with `encoding/json` (DSH's strict objects reject unknown keys).
