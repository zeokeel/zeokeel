// Package sessionpersistencejsonl ports DSH
// packages/session/session-persistence-jsonl
// (@deepseek-ai/dsh-session-persistence-jsonl): the JSONL durable
// `sessionPersistence` backend (v4 generation files, optional checksummed
// Zstandard frames, cross-process write leases interoperable with DSH,
// torn-tail recovery and historical generation migration).
package sessionpersistencejsonl

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH npm package and Loader row name.
const PackageName = "@deepseek-ai/dsh-session-persistence-jsonl"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
