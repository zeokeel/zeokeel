// Port of DSH packages/experimental/inspector/src/worker/bridge/session.ts.
//
// Shared cleanup delivery for Worker-owned Client sessions.

package inspector

import (
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ClientSessionClosedFrame is the union of the Runtime and source catalog
// cleanup frames.
type ClientSessionClosedFrame interface {
	// Object renders the frame in DSH field order.
	Object() *sessionformat.Object
}

// SendClientSessionClosed sends cleanup to an active Client generation when its
// transport is still usable.
func SendClientSessionClosed(sources *SourceRegistry, source SourceDescriptor, frame ClientSessionClosedFrame) {
	// Source removal already invalidates every session owned by this
	// generation, so a failed send is deliberately ignored (DSH
	// bridge/session.ts catches the same error).
	_, _ = sources.Send(source, WorkerToSourceFrame{
		Type: "client-session-closed", ClientFrame: frame.Object(),
	})
}
