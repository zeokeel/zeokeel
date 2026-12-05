// Port of DSH packages/experimental/liveshare-protocol/src/viewer-states.ts.
//
// The conditions one viewer read can end in, and whether the page may ask
// again. HTTP statuses and error codes belong to the Relay and copy keys belong
// to the client: this is the whole vocabulary the protocol layer publishes.

package liveshareprotocol

// ViewerState is one condition a viewer read can end in.
type ViewerState string

// The conditions a viewer read can end in.
const (
	// ViewerStateShareNotFound: the link names no share.
	ViewerStateShareNotFound ViewerState = "share-not-found"
	// ViewerStateShareStopped: the owner stopped the share.
	ViewerStateShareStopped ViewerState = "share-stopped"
	// ViewerStateShareExpired: the share's own deadline passed.
	ViewerStateShareExpired ViewerState = "share-expired"
	// ViewerStateOwnerOffline: no live owner gateway holds the share's route.
	ViewerStateOwnerOffline ViewerState = "owner-offline"
	// ViewerStateSignInExpired: the reader's sign-in expired.
	ViewerStateSignInExpired ViewerState = "sign-in-expired"
	// ViewerStateAccessDenied: this share does not admit the reader.
	ViewerStateAccessDenied ViewerState = "access-denied"
	// ViewerStateRelayUnreachable: the viewer page could not reach the Relay.
	ViewerStateRelayUnreachable ViewerState = "relay-unreachable"
)

// ViewerStateReach is whether the page may ask again, or the answer is the
// peer's verdict.
type ViewerStateReach string

// The two reach decisions.
const (
	ReachRetryable ViewerStateReach = "retryable"
	ReachTerminal  ViewerStateReach = "terminal"
)

// ViewerStateReachOf maps every condition to its retry decision (DSH
// VIEWER_STATE_REACH).
var ViewerStateReachOf = map[ViewerState]ViewerStateReach{
	ViewerStateShareNotFound:    ReachTerminal,
	ViewerStateShareStopped:     ReachTerminal,
	ViewerStateShareExpired:     ReachTerminal,
	ViewerStateOwnerOffline:     ReachRetryable,
	ViewerStateSignInExpired:    ReachTerminal,
	ViewerStateAccessDenied:     ReachTerminal,
	ViewerStateRelayUnreachable: ReachRetryable,
}
