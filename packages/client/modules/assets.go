// Port of DSH packages/client/modules/src/assets.ts.
//
// Package-asset format shared by the client build preset, the Host asset
// route, and repository gates: the supported media types, the export that
// publishes built assets, the content revision, and the document-relative
// browser reference. Changing any value here changes a published URL or
// package-manifest requirement.

package modules

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
)

// PackageAssetSegment is the route segment between a package name and its asset path.
const PackageAssetSegment = "assets"

// PackageAssetMediaTypes is the media type served for each supported asset
// extension, keyed by the lowercase extension with its dot.
var PackageAssetMediaTypes = map[string]string{
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".webp":  "image/webp",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".woff2": "font/woff2",
	".woff":  "font/woff",
	".ttf":   "font/ttf",
	".otf":   "font/otf",
}

// PackageAssetExport is the package export key that publishes built assets.
const PackageAssetExport = "./assets/*"

// PackageAssetExportTarget is the only accepted target of PackageAssetExport.
const PackageAssetExportTarget = "./lib/assets/*"

// PackageAssetFilesEntry is the `files` entry that publishes PackageAssetExportTarget.
const PackageAssetFilesEntry = "lib/assets"

// packageAssetRevisionLength is the hex digits kept from the content digest;
// the same length as client artifact revisions.
const packageAssetRevisionLength = 12

// PackageAssetMediaType looks up the media type of an asset path; only its
// final extension is read, case-insensitively. "" when unsupported.
func PackageAssetMediaType(assetPath string) string {
	cut := strings.LastIndex(assetPath, "/")
	if back := strings.LastIndex(assetPath, "\\"); back > cut {
		cut = back
	}
	name := assetPath[cut+1:]
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return ""
	}
	return PackageAssetMediaTypes[strings.ToLower(name[dot:])]
}

// PackageAssetRevision computes the content revision of one built asset: the
// first 12 hexadecimal digits of the SHA-1 digest of its bytes.
func PackageAssetRevision(bytes []byte) string {
	sum := sha1.Sum(bytes)
	return hex.EncodeToString(sum[:])[:packageAssetRevisionLength]
}

// PackageAssetRevisionedPath names the emitted file of one asset by inserting
// its revision before the extension.
func PackageAssetRevisionedPath(assetPath, rev string) string {
	dot := strings.LastIndex(assetPath, ".")
	if dot > strings.LastIndex(assetPath, "/")+1 {
		return assetPath[:dot] + "-" + rev + assetPath[dot:]
	}
	return assetPath + "-" + rev
}

// PackageAssetReference builds the document-relative browser reference to one
// built asset: `plugins/<packageName>/assets/<path>`, each path segment
// percent-encoded like encodeURIComponent plus `!'()*`.
func PackageAssetReference(packageName, emittedPath string) string {
	segments := strings.Split(emittedPath, "/")
	for i, segment := range segments {
		segments[i] = encodeURIComponentStrict(segment)
	}
	return fmt.Sprintf("plugins/%s/%s/%s", packageName, PackageAssetSegment, strings.Join(segments, "/"))
}

// encodeURIComponentStrict is encodeURIComponent with `!'()*` also encoded.
func encodeURIComponentStrict(s string) string {
	// url.QueryEscape encodes everything but [A-Za-z0-9_.~-] (space → '+').
	escaped := url.QueryEscape(s)
	return strings.ReplaceAll(escaped, "+", "%20")
}
