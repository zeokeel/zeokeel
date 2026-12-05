// Port of DSH packages/host/authentication-desktop/src/index.ts.
//
// Desktop's private credential verifier, registered as an ordinary
// Connection provider.

package authenticationdesktop

import (
	"crypto/subtle"
	"errors"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

// Name is the stable plugin name.
const Name = "host-authentication-desktop"

// Inject: Connection creates Peers; ConnectionAuthentication owns credential
// verifiers.
var Inject = []string{connection.ServiceName, connection.AuthenticationServiceName}

// CookieName is the Desktop session cookie.
const CookieName = "dsh-desktop-session"

var cookieValuePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// Config is the in-memory startup input supplied by the Desktop process
// owner. It is never serialized.
type Config struct {
	// ReadSecret reads the credential already validated on the private parent
	// IPC channel.
	ReadSecret func() string `json:"-"`
}

// Plugin is the Loader row `@deepseek-ai/dsh-host-authentication-desktop`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

func parseConfig(value cordis.Value) (Config, error) {
	switch v := value.(type) {
	case Config:
		if v.ReadSecret != nil {
			return v, nil
		}
	case *Config:
		if v != nil && v.ReadSecret != nil {
			return *v, nil
		}
	case map[string]any:
		if read, ok := v["readSecret"].(func() string); ok {
			return Config{ReadSecret: read}, nil
		}
	}
	return Config{}, errors.New("host-authentication-desktop: config.readSecret is not a function")
}

// Activate owns one Desktop Peer and the verifier accepting its private
// credential. The credential flows only between the Desktop main process and
// its owned Host, never into the browser cookie jar.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := parseConfig(value)
	if err != nil {
		return err
	}
	expected := []byte(config.ReadSecret())
	service, err := cordis.Require(ctx, connection.Key)
	if err != nil {
		return err
	}
	authentication, err := cordis.Require(ctx, connection.AuthenticationKey)
	if err != nil {
		return err
	}
	peer, err := service.CreatePeer(ctx, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		return err
	}
	_, err = authentication.Register(ctx, connection.AuthenticationProviderFunc(func(request *connection.ConnectionTrustRequest) connection.PeerScope {
		values := request.Headers.Values("Cookie")
		if len(values) == 0 {
			return nil
		}
		value, found := "", false
		for _, part := range strings.Split(strings.Join(values, "; "), ";") {
			equals := strings.Index(part, "=")
			if equals < 0 || strings.TrimSpace(part[:equals]) != CookieName {
				continue
			}
			if found {
				return nil
			}
			value, found = strings.TrimSpace(part[equals+1:]), true
		}
		if !found || !cookieValuePattern.MatchString(value) {
			return nil
		}
		actual := []byte(value)
		if len(actual) == len(expected) && subtle.ConstantTimeCompare(actual, expected) == 1 {
			return peer
		}
		return nil
	}))
	return err
}
