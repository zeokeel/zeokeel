package webbrand

import (
	"strings"
	"testing"
)

// The raw hosted document is the DSH frontend's own index; the overlay must
// replace the brand surface without touching the application's scripts.
const dshIndex = `<html><head><meta charset="utf-8"><title>DeepSeek Harness</title>` +
	`<link rel="icon" href="./favicon.svg"><link rel="manifest" href="./manifest.webmanifest">` +
	`<script type="module" src="./assets/index-x.js"></script></head><body><div id="root"></div></body></html>`

func TestRewriteIndexDocumentReplacesTheTitle(t *testing.T) {
	out := string(RewriteIndexDocument([]byte(dshIndex)))
	if strings.Contains(out, "DeepSeek Harness") {
		t.Fatalf("the DSH title survived: %s", out)
	}
	if !strings.Contains(out, "<title>ZeoKeel</title>") {
		t.Fatalf("no ZeoKeel title: %s", out)
	}
}

// The application's own scripts and body stay untouched: the overlay is a brand
// pass, not a document rewrite.
func TestRewriteIndexDocumentKeepsTheApplication(t *testing.T) {
	out := string(RewriteIndexDocument([]byte(dshIndex)))
	if !strings.Contains(out, `<script type="module" src="./assets/index-x.js"></script>`) {
		t.Fatalf("the module entry was dropped: %s", out)
	}
	if !strings.Contains(out, `<div id="root"></div>`) {
		t.Fatalf("the body was dropped: %s", out)
	}
}

// The DSH favicon and manifest must be replaced by the ZeoKeel ones, or the
// browser tab keeps the upstream mark.
func TestRewriteIndexDocumentReplacesTheIconLinks(t *testing.T) {
	out := string(RewriteIndexDocument([]byte(dshIndex)))
	if strings.Contains(out, "./manifest.webmanifest") {
		t.Fatalf("the DSH manifest link survived: %s", out)
	}
	if !strings.Contains(out, FaviconPath) || !strings.Contains(out, ManifestPath) {
		t.Fatalf("the ZeoKeel icon/manifest links are missing: %s", out)
	}
}

// The overlay runs on every request, so it must be idempotent.
func TestRewriteIndexDocumentIsIdempotent(t *testing.T) {
	once := string(RewriteIndexDocument([]byte(dshIndex)))
	twice := string(RewriteIndexDocument([]byte(once)))
	if once != twice {
		t.Fatalf("second pass changed the document:\n once: %s\ntwice: %s", once, twice)
	}
}

// The manifest served alongside must be ZeoKeel's.
func TestWebManifestNamesZeoKeel(t *testing.T) {
	if !strings.Contains(WebManifest, `"name": "ZeoKeel"`) {
		t.Fatalf("manifest = %s", WebManifest)
	}
	if strings.Contains(WebManifest, "DeepSeek") {
		t.Fatalf("manifest still carries DSH branding: %s", WebManifest)
	}
}
