status: done

# PARITY — packages/feedback/command-feedback

DSH: `packages/feedback/command-feedback` (`@deepseek-ai/dsh-command-feedback` v0.2.3-alpha.3).
Loader row → `&Plugin{}` (name `command-feedback`, inject `commands`): registers `/feedback`
(`recordInput: false`) and mounts the child `SessionFeedbackService` (inject `sessions`) which
provides `sessionFeedback` (`Key`) and the Remote `sessionFeedback/record`. Event `feedback/record`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`FEEDBACK_CATEGORIES`, `RecordFeedback`, `SessionFeedbackService.Record`, `Plugin`) |
| `src/types.ts` | `types.go` |
| `tests/command-feedback.spec.ts` | `command_feedback_test.go` |
| `tests/loader-composition.spec.ts` | `command_feedback_test.go` (registration/dispose; the Loader `unwrapExports` check has no Go counterpart) |

## Deviations

1. `RecordFeedback` returns the append error (DSH throws).
2. `FeedbackCategory.UnmarshalJSON` enforces the strict codec's literal union, so a bad category
   on the wire fails the call before any write.
3. The anonymous user id is read through the package variable `anonymousUserID` (DSH's test
   mocks the module); it calls `anonymoususerid.GetOrCreateAnonymousUserID` with the process
   environment.
4. "records concurrent submissions in dispatch order" is not ported: Go goroutines have no
   dispatch order; sequential submissions are covered.
