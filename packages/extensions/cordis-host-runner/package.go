// Package cordishostrunner is the Go port of the **host face** of DSH
// packages/extensions/cordis-host-runner (@deepseek-ai/dsh-cordis-host-runner).
//
// Decision D5 (docs/HANDOFF.md §7): ZeoKeel ships source plugins only, so the
// dynamic Cordis runtime — immutable package definitions, host-half sandbox,
// client activation approval, invocation — is not ported. What is not runner
// machinery is ported: the row with DSH's names and Config schema, the Remote
// methods a page uses with no dynamic Plugin in existence (empty inventory,
// Client inspect manifest mirror, Client inspect query answers), the
// `cordisInspect` registry with its full cross-page query path, and the
// first-party Host inspect providers this build can answer.
package cordishostrunner

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-cordis-host-runner"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
