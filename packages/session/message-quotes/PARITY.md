status: done

# PARITY — packages/session/message-quotes

DSH: `packages/session/message-quotes` (`@deepseek-ai/dsh-message-quotes` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-message-quotes` (web-app bundle) → `Plugin{}`.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` (registry row) |
| `src/index.ts` | `index.go` (empty Host `apply`) |
| `tests/host-entry.client.spec.ts` | `index_test.go` |

## Not ported (not host behavior)

`src/client/**` (QuoteSelection, QuotedUserText, quote rule/text, locales, CSS) and the `*.client.spec.*`
tests: browser code; the front end uses the published `@deepseek-ai/dsh-message-quotes` artifact
(`dsh.client` manifest, injects dsh-api-session-controller / client-locale / ui-chat / ui-conversation /
ui-renderer).
