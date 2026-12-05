// Port of DSH packages/experimental/hook-protocol/src/errors.ts.
//
// Structured error identity that hook-backed tool policies record on denied
// and blocked calls.

package hookprotocol

// HookErrorName is the error name shared by every hook policy failure
// (DSH `HOOK_ERROR_NAME`).
const HookErrorName = "HookError"

// HookDenied is the code for a call a PreToolUse hook denied before dispatch;
// the model should not retry the call unchanged.
const HookDenied = "HOOK_DENIED"

// HookBlocked is the code for a result a PostToolUse hook blocked after
// dispatch; the hook's feedback replaces the result.
const HookBlocked = "HOOK_BLOCKED"
