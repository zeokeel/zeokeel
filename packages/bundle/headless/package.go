// Package headless is the Go port of DSH packages/bundle/headless
// (@deepseek-ai/dsh-headless): the one-shot direct Agent driver. The bundle patch
// rides over dsh-base without Host, HTTP, or browser plugins; the runner creates
// one Agent through the core registry (or adopts the exact Session a
// `--session-id` names), drives the task to quiescence, streams provider
// reasoning to stderr, flushes its Session, prints the final assistant text to
// stdout, and exits. With `--json` it projects the run as newline-delimited
// events instead of the final text.
package headless

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports (the runner
// row).
const PackageName = "@deepseek-ai/dsh-headless"

// StartupRow is the startup provider's Loader row name.
const StartupRow = "@deepseek-ai/dsh-headless/startup"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
	registry.Register(StartupRow, func() cordis.Plugin { return &StartupPlugin{} })
}
