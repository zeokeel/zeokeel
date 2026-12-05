status: done

# PARITY — packages/host/directory-picker-native

DSH: `packages/host/directory-picker-native` (`@deepseek-ai/dsh-host-directory-picker-native` v0.2.3-alpha.3).
Loader row: `@deepseek-ai/dsh-host-directory-picker-native` (mounted by directory-picker-auto).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/native-picker.ts` | `native_picker.go` (JXA panel source and error texts verbatim) |
| `src/win32-dialog-logic.ts` | `win32_dialog_logic.go` |
| `src/win32-dialog.ts`, `src/win32-dialog-worker.ts` | `win32_dialog.go` |
| `src/win32-dialog-bindings.ts`, `src/win32-dialog-host.ts` | `win32_dialog_windows.go`, `win32_dialog_other.go` |
| `tests/native-picker.spec.ts`, `win32-dialog.spec.ts`, `win32-dialog-logic.spec.ts`, `service.spec.ts` | `native_test.go` (every case) |

Coverage of the spec cases, including the "native picker missing" degradation:

- macOS: Edit-menu panel via `osascript -l JavaScript`, empty answer → nil, panel failure surfaces,
  cancel with a highlighted directory → nil, OK without a URL → nil.
- Linux: Zenity, KDialog only when Zenity is `ENOENT`; exit code 1 → nil; both missing →
  `no supported native directory picker found (install zenity or kdialog)`; other failures and
  non-numeric codes surface unchanged; caller aborts are never read as cancels; the host platform is
  used without an override; empty output is a cancel; the default command adapter never uses a shell
  (`TestMissingDesktopPickerDegradesToTheInstallationHint` runs it for real and accepts either a
  present picker or the DSH installation hint).
- Win32: the dialog tier answers and no command spawns; its failure surfaces with no fallback tier
  (`TestWin32TierHasNoFallbackWhenTheSurfaceIsMissing` asserts the non-Windows build reports
  `the Win32 folder dialog is only available on Windows`); already-aborted contexts throw without
  spawning; abort closes the dialog thread windows, including on a late showing notice; a worker that
  never reports showing or never answers is killed after the close budget; a settled call ignores a
  late exit.
- COM conversation: DPI, STA, options, title, showing notice, Alt press, Show, result extraction,
  release on every path, `S_FALSE` re-entry, `CoInitializeEx` failure, and each failing step.

## Deviations

1. **No dialog child process.** DSH runs the koffi COM conversation in a spawned Node child; Go runs
   it on an OS-locked goroutine with `x/sys/windows` syscalls. Abort still posts `WM_CLOSE` to the
   dialog thread's windows on the same 150 ms × 20 budget, but `Kill()` cannot terminate a
   goroutine: an unresponsive dialog is abandoned (its thread stays until the modal loop returns).
2. The Windows COM path is `GOOS=windows go vet` clean but untested on a Windows host (the close
   service and conversation are covered through the injectable bindings above).
3. Worker events (`message`/`error`/`exit`) are one `Win32DialogEvent` channel.

## 未移植（非宿主行为）

- `tests/win32-dialog-bindings.spec.ts`：验证 koffi 的 FFI 绑定（`koffi.load`/`func` 原型、指针
  取址），Go 侧用 `x/sys/windows` 系统调用重写了同一对话（偏差 1），没有可对照的绑定层。
- `tests/built-worker.e2e.ts`：构建并加载 Node worker 产物；Go 没有 Node worker（偏差 1）。
- 两者验证的都是 DSH 的 Node/koffi 实现机制，不是宿主可观察行为。