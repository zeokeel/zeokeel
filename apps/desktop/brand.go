// Port of the shell-document half of DSH apps/desktop/src/web-document.ts
// (HANDOFF D15, brand overlay).
//
// DSH's Electron shell owns the application document (`dsh-app://app/`) and
// serves the packaged Web dist from it; ZeoKeel's Wails window loads the shell
// document server, which fetches the Host's rendered index and rewrites only
// the brand surface — title, application title, favicon and manifest links —
// plus the one script the page needs and the DSH package cannot carry (the
// file-drop bridge, assets/zeokeel-file-drop.js). The DSH frontend package
// stays byte-identical (PLAN.md §0, CONVENTIONS §4): the overlay is an HTML
// post-processing step plus the shell-owned assets.

package main

import (
	_ "embed"
	"regexp"
	"strings"
)

// FaviconSVG is the ZeoKeel mark served at /zeokeel-favicon.svg.
//
//go:embed assets/zeokeel-favicon.svg
var FaviconSVG []byte

// FileDropBridgeJS is the page half of native file drops: it turns the shell's
// `zeokeel:file-drop` application event into a DOM CustomEvent. It is embedded
// so the shipped document and the script cannot drift apart.
//
//go:embed assets/zeokeel-file-drop.js
var FileDropBridgeJS []byte

// WebManifest is the shell's own web app manifest, so the browser does not read
// the DSH package's manifest (which carries DeepSeek Harness branding).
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

// FaviconPath, ManifestPath, and FileDropScriptPath are the shell-owned asset
// paths.
const (
	FaviconPath        = "/zeokeel-favicon.svg"
	ManifestPath       = "/zeokeel.webmanifest"
	FileDropScriptPath = "/zeokeel-file-drop.js"
)

var (
	titlePattern       = regexp.MustCompile(`(?is)<title>.*?</title>`)
	appleTitlePattern  = regexp.MustCompile(`(?is)<meta[^>]*name=["']apple-mobile-web-app-title["'][^>]*>`)
	iconLinkPattern    = regexp.MustCompile(`(?is)<link[^>]*rel=["'](?:icon|apple-touch-icon|mask-icon|manifest)["'][^>]*>`)
	brandMarkerPattern = regexp.MustCompile(`(?i)<meta name="application-name" content="ZeoKeel"`)
	headOpenPattern    = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)
)

// InjectFileDropBridge adds the shell's file-drop bridge to an index document.
//
// The tag is an external classic script (`<script src>`), placed immediately
// after the opening head tag — DSH's `head` placement for its own injection
// rows — so it runs before the application's deferred module entry can register
// a listener. A document without a head receives it at the front, where the HTML
// parser has already synthesized one. The bridge is added once: a document that
// already references it is returned unchanged, which keeps the overlay
// idempotent across passes.
func InjectFileDropBridge(document string) string {
	if strings.Contains(document, FileDropScriptPath) {
		return document
	}
	tag := `<script src="` + FileDropScriptPath + `"></script>`
	if at := headOpenPattern.FindStringIndex(document); at != nil {
		return document[:at[1]] + tag + document[at[1]:]
	}
	return tag + document
}

// RewriteIndexDocument applies the ZeoKeel brand overlay to the Host's
// rendered index document.
//
// It replaces the title, the iOS application title, the favicon and manifest
// links, adds an application-name marker so a second pass is idempotent, and
// injects the shell's file-drop bridge. The Host's scripts, styles, and boot
// injections are left untouched.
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
	html = appleTitlePattern.ReplaceAllString(html, `<meta name="apple-mobile-web-app-title" content="`+ProductName+`">`)
	return []byte(InjectFileDropBridge(html))
}

// InjectCapabilityGlobals adds the window's capability globals to an index
// document, right after the opening head tag so they exist before any
// application script — the same seat DSH's preload globals occupy. A window
// without capabilities adds nothing: the frontend then keeps its Remote paths.
func InjectCapabilityGlobals(document string, bridge *ShellBridge) string {
	script := bridgeBootScript(bridge)
	if script == "" {
		return document
	}
	tag := "<script>" + script + "</script>"
	if at := headOpenPattern.FindStringIndex(document); at != nil {
		return document[:at[1]] + tag + document[at[1]:]
	}
	return tag + document
}
