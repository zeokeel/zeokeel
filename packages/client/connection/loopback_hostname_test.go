// Port of DSH packages/client/connection/tests/loopback-hostname.client.spec.ts.

package connection

import "testing"

func TestLoopbackHostname(t *testing.T) {
	for _, hostname := range []string{"localhost", "[::1]", "127.0.0.1", "127.8.9.10", "127.255.255.255"} {
		if !isLoopbackHostname(hostname) {
			t.Errorf("%q refused", hostname)
		}
	}
	for _, hostname := range []string{"remote.localhost", "::1", "128.0.0.1", "127.0.0", "127.0.0.256", "127.0.0.-1"} {
		if isLoopbackHostname(hostname) {
			t.Errorf("%q accepted", hostname)
		}
	}
}
