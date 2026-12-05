// Port of DSH packages/client/remote-connection/src/pairing-types.ts.
//
// Public pairing-request data; display codes never authenticate an applicant.

package remoteconnection

// PairingRequestID is the opaque identity of one process-local pairing request.
type PairingRequestID = string

// PairingCredential is the browser-generated identity retained across
// creation retries and cancellation.
type PairingCredential struct {
	ID PairingRequestID `json:"id"`
	// Secret is a random credential, never the human-readable pairing code.
	Secret string `json:"secret"`
}

// PendingPairingRequest is a request awaiting the owner's comparison of the
// displayed code.
type PendingPairingRequest struct {
	ID   PairingRequestID `json:"id"`
	Code string           `json:"code"`
	// Authority is the listener-protocol origin the applicant's ticket is bound to.
	Authority string `json:"authority"`
	// SourceIP is the IP observed on the creating HTTP connection; nil when unavailable.
	SourceIP    *string `json:"sourceIp"`
	ExpiresInMs int64   `json:"expiresInMs"`
}

// PairingTicket is the private ticket returned only to the requesting browser.
type PairingTicket struct {
	PendingPairingRequest
	Secret         string `json:"secret"`
	PollIntervalMs int64  `json:"pollIntervalMs"`
}

// PairingDecision is 'allow' | 'deny'.
type PairingDecision = string

// PairingDecisionResult is 'approved' | 'denied' | 'unavailable'.
type PairingDecisionResult = string

// PairingRequestsValue is the pending approval rows and the minimum refresh interval.
type PairingRequestsValue struct {
	Requests       []PendingPairingRequest `json:"requests"`
	PollIntervalMs int64                   `json:"pollIntervalMs"`
}
