// Port of DSH packages/host/open-in-app/src/shared.ts.
//
// Route paths and wire payloads shared verbatim by the host routes and the
// browser package (@deepseek-ai/dsh-client-ui-open-in-app).

package openinapp

// Route paths (absolute, as the Host registers them) and their
// browser-relative forms.
const (
	OpenInAppAppsPath        = "/open-in-app/apps"
	OpenInAppAppsRoute       = "open-in-app/apps"
	OpenInAppIconPrefixPath  = "/open-in-app/icon"
	OpenInAppIconPrefixRoute = "open-in-app/icon"
	OpenInAppOpenPath        = "/open-in-app/open"
	OpenInAppOpenRoute       = "open-in-app/open"
)

// OpenInAppAppsPayload is the apps-route response: catalog ids probed as
// installed, in menu order.
type OpenInAppAppsPayload struct {
	Apps []string `json:"apps"`
}

// OpenInAppOpenPayload is the open-route request body.
type OpenInAppOpenPayload struct {
	App  string `json:"app"`
	Path string `json:"path"`
}
