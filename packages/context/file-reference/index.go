// Port of DSH packages/context/file-reference/src/index.ts.
//
// File-reference discovery seam shared by host-backed user interfaces.

package filereference

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// FileReferencePrompt is the model guidance for path-only references
// selected by a user interface.
const FileReferencePrompt = "Tokens prefixed with @ are paths the user explicitly referenced. Relative paths resolve from the workspace root; absolute paths identify files or directories on the host. A trailing slash marks a directory: list it when its contents matter. Anything else is a file: use the read tool when its contents are needed, and do not claim to have inspected it before reading. @\"...\" quotes a path containing spaces."

// ServiceName is the Cordis service name (`ctx.fileReferences`).
const ServiceName = "fileReferences"

// FileReferenceService is the host capability for cancellable
// file-reference discovery (DSH abstract class FileReferenceService).
type FileReferenceService interface {
	// List lists file and directory candidates for one agent's working
	// directory: agent's session cwd bounds discovery, query is the path text
	// following `@` or `@"`, signal is the caller cancellation. Candidates
	// are deterministic and path-only.
	List(signal context.Context, agent coreagent.Agent, query string) ([]FileReferenceCandidate, error)
}

// Key resolves `ctx.fileReferences`.
var Key = cordis.NewServiceKey[FileReferenceService](ServiceName)
