// Package liveshare is the Go port of the Host half of DSH
// packages/experimental/liveshare
// (@deepseek-ai/dsh-experimental-liveshare): the opt-in LiveShare owner bundle
// that shares a Session through a separate Relay at the view or bounded-write
// tier.
//
// The whole host half is ported: the sharing core (owner state, credential
// file, host claim, owner authorization, the owner sign-in routes, the
// share-management Remote), the Relay transport and tunnel worker, the viewer
// read/dispatch/lifecycle plane, fork policy and enforcement, and the source
// Session's confined access layer.
package liveshare

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-liveshare"

// PackageVersion is the DSH package.json version this build corresponds to,
// reported to the Relay as the owner's display version.
const PackageVersion = "0.2.3-alpha.3"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
