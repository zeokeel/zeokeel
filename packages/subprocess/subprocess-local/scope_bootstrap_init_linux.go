//go:build linux

package subprocesslocal

import "os"

// init makes every binary that links this package able to act as the Linux
// scope bootstrap (`systemd-run --user --scope … -- <this exe>
// __subprocess-scope-bootstrap <request.json> -- <argv>`).
//
// DSH's bootstrap is a standalone Node runner, so a scope launch works from
// any host process. The Go port re-executes the current binary instead; when
// only some entry points dispatched the reserved subcommand (apps/cli,
// apps/desktop, this package's TestMain), any other binary that spawned a
// process — e.g. the test-support/m2-journey test binary — ran its whole test
// suite again as the "bootstrap" and the target never started. Dispatching at
// package init restores DSH's property: wherever the runtime can spawn, the
// bootstrap is available. The explicit dispatch sites remain and are no-ops
// once this has run.
func init() {
	if len(os.Args) > 1 && os.Args[1] == ScopeBootstrapSubcommand {
		os.Exit(ScopeBootstrapMain(os.Args[2:], os.Stderr))
	}
}
