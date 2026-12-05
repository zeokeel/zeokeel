// Package sessionlogexport is the Go port of DSH
// packages/session-query/session-log-export
// (@deepseek-ai/dsh-session-log-export), Host half: the `/export` command and
// the authenticated `GET|HEAD /api/session.export` ZIP download and
// `GET|HEAD /api/session.markdown` Markdown copy routes.
package sessionlogexport

import (
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-log-export"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

var jsonUnmarshal = json.Unmarshal
