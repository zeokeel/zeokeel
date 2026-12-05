// Package jobcontroller is the Go port of the Host half of DSH
// packages/api/job-controller (@deepseek-ai/dsh-api-job-controller): the
// `job` Remote namespace streaming the background-job roster one session can
// see and one job's retained output, and the human kill. Browser code under
// src/client/** is not ported.
package jobcontroller

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-job-controller"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
