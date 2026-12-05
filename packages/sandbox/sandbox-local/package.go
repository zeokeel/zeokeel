// Package sandboxlocal is the Go port of DSH packages/sandbox/sandbox-local
// (@deepseek-ai/dsh-sandbox-local): the local process-sandbox backends for
// the `ctx.sandbox` seam — bwrap, the Landlock launcher, macOS Seatbelt, or
// the Windows ACL restricted-token runner — functionally probed, fail-closed.
//
// It also hosts the Go port of DSH's `landlock-run` launcher
// (native/system/packages/entry/src/main.c), which runs as the hidden
// `__dsh-landlock-run` subcommand of the zeokeel binary (see HiddenCommand).
package sandboxlocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-sandbox-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
