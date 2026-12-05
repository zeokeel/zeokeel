// The Remote failure type of DSH packages/typert/protocol/src/remote-error.ts
// lives in packages/typert/protocol; these aliases keep the Gateway's API.

package gateway

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// RemoteError is one Remote call failure carrying its stable code and
// structured details.
type RemoteError = protocol.RemoteError

// NewRemoteError builds a RemoteError.
func NewRemoteError(code, message string, details map[string]any) *RemoteError {
	return protocol.NewRemoteError(code, message, details)
}

// RemoteErrorOf structurally identifies a RemoteError anywhere in err's chain.
func RemoteErrorOf(err error) *RemoteError { return protocol.RemoteErrorOf(err) }

// causeError turns an arbitrary abort reason into an error.
func causeError(reason any) error {
	switch v := reason.(type) {
	case nil:
		return nil
	case error:
		return v
	default:
		return fmt.Errorf("%v", v)
	}
}
