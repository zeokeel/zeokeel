// Port of DSH packages/client/connection/src/types.ts.
//
// Connection plugin configuration shared by the Host and Client faces.

package connection

// ConnectionConfig is the browser authentication, request limits, and
// connection recovery configuration.
type ConnectionConfig struct {
	// Recovery is the browser recovery timing; the browser receives it through
	// its synced Config.
	Recovery *ConnectionRecoveryConfig `json:"recovery,omitempty" yaml:"recovery,omitempty"`
	// TrustedHosts are the authorities this deployment serves beyond
	// loopback: exact `host:port`, or port-less `host` matching any port. A
	// non-canonical or non-bare authority fails plugin load.
	TrustedHosts []string `json:"trustedHosts" yaml:"trustedHosts"`
	// MaxRequestBodyBytes is the maximum buffered JSON body for every `/api`
	// request. Default: 300 MiB.
	MaxRequestBodyBytes int64 `json:"maxRequestBodyBytes" yaml:"maxRequestBodyBytes"`
}
