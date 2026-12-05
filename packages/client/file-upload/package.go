// Package fileupload is the Go port of the Host half of DSH
// packages/client/file-upload (@deepseek-ai/dsh-client-file-upload):
// agent-scoped file upload (`fileUploads/upload` Remote), the streaming
// raw-byte route `/api/session/uploadFileBinary`, and staged receipts.
// The browser half (src/client) is not ported.
package fileupload

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-file-upload"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
