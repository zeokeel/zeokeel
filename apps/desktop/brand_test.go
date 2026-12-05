// Brand overlay contract (HANDOFF D15): the shell's index document carries
// ZeoKeel branding while the Host's script/style/boot tags stay untouched.

package main

import (
	"strings"
	"testing"
)

// dshIndex is the head of DSH's published web shell, verbatim from
// frontend/dist/web/index.html (the file the Host renders).
const dshIndex = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <link rel="manifest" href="./manifest.webmanifest" />
    <link rel="apple-touch-icon" href="./apple-touch-icon.png" />
    <meta name="mobile-web-app-capable" content="yes" />
    <meta name="apple-mobile-web-app-title" content="DSH" />
    <link rel="icon" type="image/svg+xml" href="./favicon-dark.svg" media="(prefers-color-scheme: dark)" />
    <link rel="icon" type="image/svg+xml" href="./favicon.svg" media="(prefers-color-scheme: light)" />
    <title>DeepSeek Harness</title>
    <script type="module" crossorigin src="./assets/index-BeE8uOOg.js"></script>
    <link rel="stylesheet" crossorigin href="./assets/index-B-Ft6Qw2.css">
  </head>
  <body>
    <div id="root"></div>
  </body>
</html>
`

func TestRewriteIndexDocumentAppliesTheBrandOverlay(t *testing.T) {
	rewritten := string(RewriteIndexDocument([]byte(dshIndex)))
	for _, want := range []string{
		"<title>ZeoKeel</title>",
		`<meta name="apple-mobile-web-app-title" content="ZeoKeel">`,
		`<meta name="application-name" content="ZeoKeel">`,
		`<link rel="icon" type="image/svg+xml" href="/zeokeel-favicon.svg">`,
		`<link rel="manifest" href="/zeokeel.webmanifest">`,
	} {
		if !strings.Contains(rewritten, want) {
			t.Fatalf("rewritten document is missing %q:\n%s", want, rewritten)
		}
	}
	for _, unwanted := range []string{
		"DeepSeek Harness", "content=\"DSH\"", "favicon-dark.svg", "./favicon.svg",
		"./manifest.webmanifest", "apple-touch-icon.png",
	} {
		if strings.Contains(rewritten, unwanted) {
			t.Fatalf("rewritten document still contains %q:\n%s", unwanted, rewritten)
		}
	}
	for _, kept := range []string{
		`<script type="module" crossorigin src="./assets/index-BeE8uOOg.js"></script>`,
		`<link rel="stylesheet" crossorigin href="./assets/index-B-Ft6Qw2.css">`,
		`<div id="root"></div>`,
	} {
		if !strings.Contains(rewritten, kept) {
			t.Fatalf("the overlay dropped host content %q", kept)
		}
	}
}

func TestRewriteIndexDocumentIsIdempotent(t *testing.T) {
	once := string(RewriteIndexDocument([]byte(dshIndex)))
	twice := string(RewriteIndexDocument([]byte(once)))
	if once != twice {
		t.Fatalf("second overlay changed the document:\n%s\n---\n%s", once, twice)
	}
	if count := strings.Count(twice, "zeokeel-favicon.svg"); count != 2 {
		t.Fatalf("favicon links = %d; want the icon and apple-touch-icon once each", count)
	}
}

func TestRewriteIndexDocumentAddsMissingTitleAndHead(t *testing.T) {
	document := "<!doctype html><html><head></head><body></body></html>"
	rewritten := string(RewriteIndexDocument([]byte(document)))
	if !strings.Contains(rewritten, "<title>ZeoKeel</title>") {
		t.Fatalf("a document without a title gained none:\n%s", rewritten)
	}
	if !strings.Contains(rewritten, `href="/zeokeel-favicon.svg"`) {
		t.Fatalf("the overlay did not add its favicon:\n%s", rewritten)
	}
}

func TestBrandAssetsAreTheProductOnes(t *testing.T) {
	if len(FaviconSVG) == 0 || !strings.Contains(string(FaviconSVG), "<svg") {
		t.Fatal("the embedded favicon is not an SVG")
	}
	if !strings.Contains(WebManifest, `"name": "ZeoKeel"`) {
		t.Fatal("the shell manifest is not ZeoKeel branded")
	}
	if FaviconPath != "/zeokeel-favicon.svg" || ManifestPath != "/zeokeel.webmanifest" {
		t.Fatalf("asset paths = %q, %q", FaviconPath, ManifestPath)
	}
}
