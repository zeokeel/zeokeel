// Package webbrand applies the ZeoKeel brand surface to the Host's rendered
// index document.
//
// PLAN.md §0 (品牌) keeps the DSH frontend package byte-identical and puts the
// brand in an overlay instead: the shell title, the application title, the
// favicon and the web-app manifest. The desktop shell applies it to the
// document it serves; the `web` profile applies it through the WebServer's
// index tap, so `zeokeel web` does not present itself as DeepSeek Harness.
package webbrand

import (
	_ "embed"
	"regexp"
	"strings"
)

// ProductName is the application name the overlay writes.
const ProductName = "ZeoKeel"

// FaviconSVG is the ZeoKeel mark served at FaviconPath.
//
//go:embed zeokeel-favicon.svg
var FaviconSVG []byte

// WebManifest is the shell's own web app manifest, so a browser does not read
// the DSH package's manifest (which carries DSH branding).
const WebManifest = `{
  "name": "ZeoKeel",
  "short_name": "ZeoKeel",
  "start_url": "/",
  "display": "standalone",
  "background_color": "#0f1115",
  "theme_color": "#0f1115",
  "icons": [
    { "src": "/zeokeel-favicon.svg", "sizes": "any", "type": "image/svg+xml", "purpose": "any" }
  ]
}
`

// Shell-owned asset paths.
const (
	// FaviconPath is where FaviconSVG is served.
	FaviconPath = "/zeokeel-favicon.svg"
	// ManifestPath is where WebManifest is served.
	ManifestPath = "/zeokeel-web-manifest.json"
)

var (
	titlePattern       = regexp.MustCompile(`(?is)<title>.*?</title>`)
	appleTitlePattern  = regexp.MustCompile(`(?is)<meta[^>]*name=["']apple-mobile-web-app-title["'][^>]*>`)
	iconLinkPattern    = regexp.MustCompile(`(?is)<link[^>]*rel=["'](?:icon|apple-touch-icon|mask-icon|manifest)["'][^>]*>`)
	brandMarkerPattern = regexp.MustCompile(`(?i)<meta name="application-name" content="ZeoKeel"`)
)

// RewriteIndexDocument applies the brand overlay to a rendered index document.
//
// It replaces the title, the iOS application title, the favicon and manifest
// links, and adds an application-name marker so a second pass is idempotent.
// The Host's scripts, styles, and boot injections are left untouched.
func RewriteIndexDocument(document []byte) []byte {
	html := string(document)
	if !brandMarkerPattern.MatchString(html) {
		html = iconLinkPattern.ReplaceAllString(html, "")
		links := `<meta name="application-name" content="` + ProductName + `">` + "\n" +
			`    <link rel="icon" type="image/svg+xml" href="` + FaviconPath + `">` + "\n" +
			`    <link rel="apple-touch-icon" href="` + FaviconPath + `">` + "\n" +
			`    <link rel="manifest" href="` + ManifestPath + `">`
		if strings.Contains(html, "</head>") {
			html = strings.Replace(html, "</head>", "    "+links+"\n  </head>", 1)
		} else {
			html = links + "\n" + html
		}
	}
	if titlePattern.MatchString(html) {
		html = titlePattern.ReplaceAllString(html, "<title>"+ProductName+"</title>")
	} else if strings.Contains(html, "</head>") {
		html = strings.Replace(html, "</head>", "    <title>"+ProductName+"</title>\n  </head>", 1)
	}
	return []byte(appleTitlePattern.ReplaceAllString(html,
		`<meta name="apple-mobile-web-app-title" content="`+ProductName+`">`))
}

// TapIndex is a WebServer index transform (`func(string) string`) that applies
// the overlay.
func TapIndex(html string) string { return string(RewriteIndexDocument([]byte(html))) }
