status: done

# PARITY — packages/deliverables/deliverable-file-references

DSH: `packages/deliverables/deliverable-file-references` (`@deepseek-ai/dsh-deliverable-file-references`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-deliverable-file-references` → `Plugin{}` (name
`deliverable-file-references`, inject `systemPrompt`). Registers section
`ui:deliverable-file-references` at order `DELIVERABLE_FILE_REFERENCES` with the verbatim text and
retirement notice.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `tests/prompt.spec.ts` | `prompt_test.go` (sidecars copied from DSH `snapshots/{web,sdk}/*/system-prompt.expected.md` into `testdata/`) |

No deviations.
