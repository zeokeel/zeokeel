// Port of DSH packages/experimental/liveshare/src/owner-gateway/registration-url.ts.
//
// The registration handshake one share is published with. Every parameter here
// is read by a peer this repository does not build, so the whole handshake is
// kept in one function whose output a check can pin.

package liveshare

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// registrationQuery is one ordered query parameter.
type registrationQuery struct {
	name  string
	value string
}

// RegistrationURL builds the WebSocket URL one share registers with.
//
// Absent optionals stay absent rather than being sent empty: the Relay reads a
// missing `sessionMode` as view-only and a missing `allowsFork` as no forking,
// so an older owner publishes the narrower share instead of a share whose
// fields a peer must interpret.
func RegistrationURL(spec *liveshareprotocol.TunnelShareSpec) (*url.URL, error) {
	origin, basePath, err := RelayEndpoint(spec.Relay)
	if err != nil {
		return nil, err
	}
	query := []registrationQuery{
		{"shareId", spec.ShareID},
		{"sessionId", spec.SessionID},
		{"sessionTitle", spec.SessionTitle},
		{"accessMode", spec.AccessMode},
		{"ownerDisplayName", spec.OwnerDisplayName},
	}
	if spec.DshVersion != nil && *spec.DshVersion != "" {
		query = append(query, registrationQuery{"dshVersion", *spec.DshVersion})
	}
	if spec.Platform != nil {
		query = append(query, registrationQuery{"platform", *spec.Platform})
	}
	if spec.OwnerInstanceID != nil && *spec.OwnerInstanceID != "" {
		query = append(query, registrationQuery{"ownerInstanceId", *spec.OwnerInstanceID})
	}
	// State how this build reads frames and what it offers beyond them, so a
	// Relay can compare rather than assume, and can answer that this owner must
	// upgrade instead of being met with silence.
	query = append(query,
		registrationQuery{"protocolVersion", strconv.Itoa(liveshareprotocol.ProtocolVersion)},
		registrationQuery{"capabilities", strings.Join(liveshareprotocol.Capabilities, ",")})
	// The Relay is the authority for the capability, so the owner's switch
	// travels with registration.
	if spec.AllowsFork != nil && *spec.AllowsFork {
		query = append(query, registrationQuery{"allowsFork", "1"})
	}
	if spec.SessionMode != nil {
		query = append(query, registrationQuery{"sessionMode", *spec.SessionMode})
	}
	if spec.OwnerProviderID != nil && *spec.OwnerProviderID != "" {
		query = append(query, registrationQuery{"ownerProviderId", *spec.OwnerProviderID})
	}
	if spec.OwnerTenantID != nil && *spec.OwnerTenantID != "" {
		query = append(query, registrationQuery{"ownerTenantId", *spec.OwnerTenantID})
	}
	for _, subject := range spec.AllowedSubjectIDs {
		query = append(query, registrationQuery{"allowedSubjectId", subject})
	}
	if spec.ExpiresAt != nil && *spec.ExpiresAt != "" {
		query = append(query, registrationQuery{"expiresAt", *spec.ExpiresAt})
	}
	scheme := "ws"
	if strings.HasPrefix(origin, "https://") {
		scheme = "wss"
	}
	var builder strings.Builder
	builder.WriteString(scheme)
	builder.WriteString("://")
	builder.WriteString(strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://"))
	builder.WriteString(basePath)
	builder.WriteString("/__tunnel_gateway__")
	for index, entry := range query {
		if index == 0 {
			builder.WriteByte('?')
		} else {
			builder.WriteByte('&')
		}
		builder.WriteString(formURLEncode(entry.name))
		builder.WriteByte('=')
		builder.WriteString(formURLEncode(entry.value))
	}
	return url.Parse(builder.String())
}

// formURLEncode is `URLSearchParams.toString`'s encoding: ASCII alphanumerics
// and `*-._` stay literal, a space becomes `+`, and every other byte is
// percent-encoded as UTF-8.
func formURLEncode(value string) string {
	const hex = "0123456789ABCDEF"
	var out []byte
	for i := 0; i < len(value); i++ {
		b := value[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9',
			b == '*', b == '-', b == '.', b == '_':
			out = append(out, b)
		case b == ' ':
			out = append(out, '+')
		default:
			out = append(out, '%', hex[b>>4], hex[b&0x0f])
		}
	}
	return string(out)
}
