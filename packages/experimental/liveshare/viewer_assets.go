// Port of DSH packages/experimental/liveshare/src/host/viewer-assets.ts.
//
// Owner-side resources of the served viewer page: the rendered index, shell
// assets, and client plugin bundles, read for a viewer the Relay already
// authenticated. The page is the owner's own Web shell, so every byte comes from
// the services that serve the owner's page.
//
// ViewerAnswer and ViewerAssetBody are DSH's viewer-channel.ts types
// (host/viewer-channel.ts is a next-wave module); they are declared here so this
// reader can answer in the shape that channel serves.

package liveshare

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/modules"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// ViewerAssetBody is the answer body of one served page resource.
type ViewerAssetBody struct {
	ContentType string `json:"contentType"`
	Base64      string `json:"base64"`
}

// ViewerAnswer is one answer the Relay serves for a viewer read.
type ViewerAnswer struct {
	Status int
	Body   any
}

// assetOrigin is the placeholder origin the page-relative path is resolved
// against; only the path and query are read.
const assetOrigin = "http://viewer.invalid/"

// ReadViewerAsset reads one served-page resource: the index, `assets/...`, or
// `plugins/...`.
func ReadViewerAsset(ctx cordis.Context, path string, peer webserver.PeerScope) (ViewerAnswer, error) {
	target, err := url.Parse(path)
	if err != nil {
		return ViewerAnswer{}, err
	}
	resolved, err := url.Parse(assetOrigin)
	if err != nil {
		return ViewerAnswer{}, err
	}
	resolved = resolved.ResolveReference(target)
	if strings.HasPrefix(path, "plugins/") {
		registry, ok := ctx.Get(modules.Key)
		if !ok || registry == nil {
			return viewerUnavailable(), nil
		}
		answer := registry.FetchBundle(http.MethodGet, resolved.RequestURI(), "")
		if answer.Status < 200 || answer.Status > 299 {
			return ViewerAnswer{Status: answer.Status, Body: map[string]any{"error": "asset-not-found"}}, nil
		}
		content, err := readBundleBody(answer)
		if err != nil {
			return ViewerAnswer{}, err
		}
		return assetViewerAnswer(contentTypeOf(answer.Header, "text/javascript; charset=utf-8"), content), nil
	}
	server, ok := ctx.Get(webserver.Key)
	if !ok || server == nil {
		return viewerUnavailable(), nil
	}
	// The URL carries what an HTTP request would: the resource reads only its
	// path and query, so a placeholder origin is enough.
	request, err := http.NewRequest(http.MethodGet, resolved.String(), nil)
	if err != nil {
		return ViewerAnswer{}, err
	}
	response, err := server.ReadResource(request, peer)
	if err != nil {
		return ViewerAnswer{}, err
	}
	if response.Status < 200 || response.Status > 299 {
		return ViewerAnswer{Status: response.Status, Body: map[string]any{"error": "asset-not-found"}}, nil
	}
	content, err := readAll(response.Body)
	if err != nil {
		return ViewerAnswer{}, err
	}
	return assetViewerAnswer(contentTypeOf(response.Header, "application/octet-stream"), content), nil
}

func assetViewerAnswer(contentType string, body []byte) ViewerAnswer {
	return ViewerAnswer{Status: 200, Body: ViewerAssetBody{ContentType: contentType, Base64: base64Std(body)}}
}

func viewerUnavailable() ViewerAnswer {
	return ViewerAnswer{Status: 503, Body: map[string]any{"error": "viewer-page-unavailable"}}
}

// readBundleBody reads one client module answer's bytes.
func readBundleBody(answer modules.BundleResponse) ([]byte, error) {
	if answer.File != nil {
		defer answer.File.Close()
		return io.ReadAll(answer.File)
	}
	return answer.Body, nil
}

// readAll reads one web resource body.
func readAll(body io.Reader) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	if closer, ok := body.(io.Closer); ok {
		defer closer.Close()
	}
	return io.ReadAll(body)
}

// base64Std is Buffer.from(bytes).toString('base64').
func base64Std(value []byte) string { return base64.StdEncoding.EncodeToString(value) }

func contentTypeOf(header http.Header, fallback string) string {
	if value := header.Get("content-type"); value != "" {
		return value
	}
	return fallback
}
