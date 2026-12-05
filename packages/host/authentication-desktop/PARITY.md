status: done

# PARITY — packages/host/authentication-desktop

DSH: `packages/host/authentication-desktop` (`@deepseek-ai/dsh-host-authentication-desktop` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`host-authentication-desktop` plugin, `Config`) |
| `tests/plugin.host.spec.ts` | `plugin_test.go` |

Loader row `@deepseek-ai/dsh-host-authentication-desktop` → `Plugin{}`, inject `connection`,
`connection.authentication`. Not part of the web profile (Desktop's owner mounts it with an
in-memory config), so it is not blank-imported in `apps/cli/plugins.go`.

Who mounts it: `apps/desktop-host` does, exactly as DSH's `apps/desktop-host/src/index.ts`
loads it with `ctx.plugin(DesktopAuthentication, { readSecret: () => secret })` after the
private credential arrived — `Host.installDesktopAuthentication` (`apps/desktop-host/host.go`) passes the received secret as `Config.ReadSecret`, then proves admission with
`dsh-desktop-session` before the Host reports ready. There is no separate Desktop profile in
ZeoKeel (HANDOFF D6), so this is an in-process plugin mount, not a profile row; see
`apps/desktop-host/PARITY.md` deviation 1 for the decision and the fallback to the launcher
token when no credential is supplied.

## Deviations

1. `Config.ReadSecret` is a Go func (`json:"-"`); `Activate` also accepts
   `map[string]any{"readSecret": func() string}`. A missing reader fails activation (DSH would
   throw a TypeError calling `undefined`).
2. Cookie headers: multiple `Cookie` header lines are joined with `; ` before parsing (Node's
   `IncomingHttpHeaders.cookie` joining). Comparison is constant time (`crypto/subtle`).
