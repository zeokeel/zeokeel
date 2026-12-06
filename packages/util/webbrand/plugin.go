package webbrand

import (
	"bytes"
	"net/http"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// ServiceName is the plugin name this row reports.
const ServiceName = "web-brand"

// Plugin publishes the ZeoKeel brand surface over the browser UI: it taps the
// rendered index document and serves the shell-owned favicon and manifest.
//
// Without it the Host's index keeps the frontend package's own branding, so
// `zeokeel web` presents itself as DeepSeek Harness in the tab, the bookmark
// and the installed app entry.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject is the webserver service this row requires.
func (*Plugin) Inject() []string { return []string{webserver.ServiceName} }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	server, err := ctx.Require(webserver.Key)
	if err != nil {
		return err
	}
	untap := server.TapIndex(TapIndex)
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(untap)} }); err != nil {
		untap()
		return err
	}
	disposeFavicon, err := server.Register(webserver.WebRoute{
		Kind:     webserver.RouteExact,
		Path:     FaviconPath,
		Resource: staticResource("image/svg+xml", FaviconSVG),
		Auth:     webserver.AuthAnonymous,
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(disposeFavicon)} }); err != nil {
		disposeFavicon()
		return err
	}
	disposeManifest, err := server.Register(webserver.WebRoute{
		Kind:     webserver.RouteExact,
		Path:     ManifestPath,
		Resource: staticResource("application/manifest+json", []byte(WebManifest)),
		Auth:     webserver.AuthAnonymous,
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(disposeManifest)} }); err != nil {
		disposeManifest()
		return err
	}
	return nil
}

// staticResource answers one fixed body; the brand assets never vary by Peer.
func staticResource(contentType string, body []byte) webserver.WebResource {
	return func(r *http.Request, _ webserver.PeerScope) (*webserver.Response, error) {
		header := http.Header{}
		header.Set("content-type", contentType)
		header.Set("cache-control", "public, max-age=3600")
		if r.Method == http.MethodHead {
			return &webserver.Response{Status: http.StatusOK, Header: header}, nil
		}
		return &webserver.Response{Status: http.StatusOK, Header: header, Body: bytes.NewReader(body)}, nil
	}
}
