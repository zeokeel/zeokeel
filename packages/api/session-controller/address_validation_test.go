// Port of the `SessionPageRequest.address` descriptor (DSH
// dsh-api-session-controller/lib/typert.host.js): `address` is a discriminated
// union on `kind` with exactly two arms, `session` and `subagent`.

package sessioncontroller

import (
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// An address whose `kind` names neither arm must be a boundary failure. Before
// this check the value reached the projection cache, which failed with
// "cannot encode an empty path segment" and surfaced as `gateway/internal` —
// a server fault for what is bad client input.
func TestUnknownAddressKindIsABadRequest(t *testing.T) {
	for _, kind := range []string{"", "subagentChild", "Session", "bogus"} {
		request := SessionPageRequest{Address: SessionAddress{Kind: kind, SessionID: "s-1"}}
		_, _, err := resolveHistoryRequest(request)
		if err == nil {
			t.Fatalf("kind %q was accepted", kind)
		}
		var remote *gateway.RemoteError
		if !errors.As(err, &remote) || remote.Code != "gateway/bad-request" {
			t.Fatalf("kind %q produced %v; want gateway/bad-request", kind, err)
		}
	}
}

// Both declared arms stay accepted.
func TestKnownAddressKindsAreAccepted(t *testing.T) {
	for _, kind := range []string{AddressSession, AddressSubagent} {
		request := SessionPageRequest{Address: SessionAddress{
			Kind: kind, SessionID: "s-1", ParentSessionID: "s-1", ChildSessionID: "c-1",
		}}
		if _, _, err := resolveHistoryRequest(request); err != nil {
			t.Fatalf("kind %q was rejected: %v", kind, err)
		}
	}
}

// The subagent arm's `mode` is itself an enum; a value outside it is the same
// class of boundary failure.
func TestUnknownSubagentModeIsABadRequest(t *testing.T) {
	request := SessionPageRequest{Address: SessionAddress{
		Kind: AddressSubagent, ParentSessionID: "s-1", ChildSessionID: "c-1", Mode: "bogus",
	}}
	_, _, err := resolveHistoryRequest(request)
	if err == nil {
		t.Fatal("a subagent address with an unknown mode was accepted")
	}
}
