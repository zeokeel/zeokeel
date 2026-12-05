// Port of DSH packages/experimental/inspector/src/host/bridge/dispatcher.ts.
//
// Dispatch of validated Worker frames accepted by the Host channel. Client-only
// commands cannot use the Host carrier, exactly as in DSH.

package inspector

import "fmt"

// HostBridgeFrameHandlers are the source-lifecycle operations invoked for the
// Host.
type HostBridgeFrameHandlers struct {
	// Accepted admits the query generation.
	Accepted func(frame SourceAcceptedFrame)
	// Acknowledged releases one batch credit.
	Acknowledged func(frame SourceAppendAcknowledgedFrame)
	// Resnapshot requests a state replacement.
	Resnapshot func(frame SourceResnapshotFrame)
	// Rejected reports a refused Host source.
	Rejected func(frame SourceRejectedFrame)
}

// DispatchHostBridgeFrame dispatches one validated Worker frame and rejects
// Client-only commands on the Host carrier.
func DispatchHostBridgeFrame(frame WorkerToSourceFrame, handlers HostBridgeFrameHandlers) error {
	switch frame.Type {
	case "source/accepted":
		handlers.Accepted(*frame.Accepted)
		return nil
	case "source/append-acknowledged":
		handlers.Acknowledged(*frame.Acknowledged)
		return nil
	case "source/resnapshot":
		handlers.Resnapshot(*frame.Resnapshot)
		return nil
	case "source/rejected":
		handlers.Rejected(*frame.Rejected)
		return nil
	case "client-runtime/request", "client-runtime/cancel", "client-runtime/response-acknowledged",
		"client-runtime/session-closed":
		return fmt.Errorf("inspector protocol: %s cannot use the Host source bridge", frame.Type)
	case "client-console/enable", "client-console/disable":
		return fmt.Errorf("inspector protocol: %s cannot use the Host source bridge", frame.Type)
	case "client-sources/request", "client-sources/session-closed":
		return fmt.Errorf("inspector protocol: Client Sources cannot use the Host source bridge")
	default:
		return fmt.Errorf("Unexpected Worker source frame: %q", frame.Type)
	}
}
