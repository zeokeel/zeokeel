// Port of DSH packages/api/session-controller/src/session-resource.ts.
//
// The `session` resource kind's default identity extraction: the Session one
// Remote call names, read from its validated wire arguments.

package sessioncontroller

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// SessionResourceKind is the resource kind this default serves.
const SessionResourceKind = "session"

// ResolveSessionResource extracts the Session resource from an ID or a
// history address.
//
// It registers as the `session` kind default, so it applies to every Remote
// method of every namespace: a top-level `sessionId` parameter, otherwise the
// first object parameter carrying `sessionId` or an `address`. A new request
// type whose first object parameter has an unrelated `address` field would be
// read as an address.
func ResolveSessionResource(input protocol.ResourceResolveInput) (any, error) {
	for _, parameter := range input.Parameters {
		if parameter.Name == "sessionId" || parameter.Wire == "sessionId" {
			return input.Args[parameter.Wire], nil
		}
	}
	for _, parameter := range input.Parameters {
		value, ok := input.Args[parameter.Wire]
		if !ok || value == nil {
			continue
		}
		request, ok := requestObject(value)
		if !ok {
			continue
		}
		address, hasAddress := request["address"]
		sessionID, hasSessionID := request["sessionId"]
		if hasSessionID && hasAddress && sessionID != nil && address != nil {
			return nil, fmt.Errorf("Session resource request must not contain both sessionId and address")
		}
		if hasSessionID && sessionID != nil {
			return sessionID, nil
		}
		if address == nil {
			return nil, nil
		}
		return addressSessionID(address), nil
	}
	return nil, nil
}

// requestObject reads one wire request as its JSON object shape. The Gateway
// hands the resolver already-decoded arguments, which are Go structs for
// methods with a typed request parameter; the JSON member names are the wire
// ones the resolver reads.
func requestObject(value any) (map[string]any, bool) {
	if object, ok := value.(map[string]any); ok {
		return object, true
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	var object map[string]any
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, false
	}
	return object, true
}

// addressSessionID reads the Session identity an address names: the Session
// itself, or a subagent child.
func addressSessionID(address any) any {
	object, ok := requestObject(address)
	if !ok {
		return nil
	}
	switch object["kind"] {
	case "session":
		return object["sessionId"]
	case "subagent":
		return object["childSessionId"]
	}
	return nil
}
