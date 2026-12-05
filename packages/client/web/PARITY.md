status: skip

# PARITY — packages/client/web

DSH: `packages/client/web` (`@deepseek-ai/dsh-client-web` v0.2.3-alpha.3).

Browser-only: every source file (`boot.ts`, `boot-client.ts`, `boot-page.ts`, `seed.ts`,
`platform.ts`, `mount.ts`, `loader-status.ts`, `apply-injections.ts`, `window-drag/**`, CSS) runs in
the page, and every spec is a `*.client.spec.ts`. It is not a Loader row. The served-HTML form of the
index injection table that `apply-injections.ts` interprets in the page is the Host webserver's
(`packages/host/webserver`). Nothing to port; the embedded DSH build (`dsh-web-frontend`) carries it.
