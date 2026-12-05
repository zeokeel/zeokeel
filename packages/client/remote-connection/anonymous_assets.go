// Port of DSH packages/client/remote-connection/src/anonymous-assets.ts.
//
// Public pairing script served before the authenticated application loads.

package remoteconnection

import (
	"fmt"
	"io"
	"net/http"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/remote-connection/anonymous"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// PairingAssetsPath is the anonymous pairing script route.
const PairingAssetsPath = "/pairing/client.js"

// RegisterAnonymousPairing registers the generated script in the Remote
// plugin's lifetime.
func RegisterAnonymousPairing(ctx cordis.Context, recovery anonymous.Recovery) error {
	script, err := anonymous.RenderPairingScript(recovery)
	if err != nil {
		return err
	}
	server, err := ctx.Require(webserver.Key)
	if err != nil {
		return err
	}
	dispose, err := server.Register(webserver.WebRoute{
		Kind: webserver.RouteExact, Path: PairingAssetsPath, Auth: webserver.AuthAnonymous,
		Handler: func(w http.ResponseWriter, r *http.Request, _ webserver.PeerScope) error {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return nil
			}
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodHead {
				return nil
			}
			_, err := io.WriteString(w, script)
			return err
		},
	})
	if err != nil {
		return err
	}
	if err := addEffect(ctx, dispose); err != nil {
		dispose()
		return fmt.Errorf("remote-connection: pairing script route: %w", err)
	}
	return nil
}

// addEffect owns one disposer by ctx's lifetime.
func addEffect(ctx cordis.Context, cleanup func()) error {
	_, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(cleanup)} })
	return err
}
