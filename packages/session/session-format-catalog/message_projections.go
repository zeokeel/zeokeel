// Port of DSH packages/session/session-format-catalog/src/message-projections.ts.

package sessionformatcatalog

import (
	imageoffload "github.com/zeokeel/zeokeel/packages/compaction/compaction-image-offload"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// SessionMessageProjection is @deepseek-ai/dsh-session/surface SessionMessageProjection.
type SessionMessageProjection = *session.SessionMessageProjection

// CurrentSessionMessageProjections lists the installed interpretation
// definitions (DSH: [imageOffloadProjection]); recovery listeners are mounted
// separately by their owning plugins. DSH imports the projection through the
// @deepseek-ai/dsh-compaction-image-offload/projection subpath; Go has one
// package per DSH package, so the import names the whole owner and pulls no
// plugin code.
var CurrentSessionMessageProjections = []SessionMessageProjection{
	imageoffload.ImageOffloadProjection,
}
