// MIME lookup for the file-display route.
//
// DSH uses the npm `mime-types` package (mime-db). The full database is not
// ported: this file carries the subset the display route actually serves
// (images, text, audio, video, archives, fonts and web assets) with mime-db's
// answers, and falls back to Go's `mime` table with parameters stripped so a
// `.txt` file answers `text/plain` rather than `text/plain; charset=utf-8`.
// Anything neither table knows answers `application/octet-stream`, as
// `mime.lookup(...) || 'application/octet-stream'` does.

package sessioncontroller

import (
	"mime"
	"path"
	"strings"
)

// mediaTypes are mime-db's answers for the extensions this route serves.
var mediaTypes = map[string]string{
	".png":      "image/png",
	".jpg":      "image/jpeg",
	".jpeg":     "image/jpeg",
	".jpe":      "image/jpeg",
	".gif":      "image/gif",
	".webp":     "image/webp",
	".svg":      "image/svg+xml",
	".svgz":     "image/svg+xml",
	".ico":      "image/vnd.microsoft.icon",
	".bmp":      "image/bmp",
	".avif":     "image/avif",
	".tif":      "image/tiff",
	".tiff":     "image/tiff",
	".heic":     "image/heic",
	".txt":      "text/plain",
	".text":     "text/plain",
	".log":      "text/plain",
	".html":     "text/html",
	".htm":      "text/html",
	".css":      "text/css",
	".csv":      "text/csv",
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".xml":      "application/xml",
	".json":     "application/json",
	".map":      "application/json",
	".js":       "application/javascript",
	".mjs":      "application/javascript",
	".cjs":      "application/javascript",
	".pdf":      "application/pdf",
	".zip":      "application/zip",
	".gz":       "application/gzip",
	".tgz":      "application/gzip",
	".tar":      "application/x-tar",
	".mp4":      "video/mp4",
	".webm":     "video/webm",
	".mov":      "video/quicktime",
	".m4v":      "video/x-m4v",
	".ogv":      "video/ogg",
	".mp3":      "audio/mpeg",
	".wav":      "audio/wav",
	".ogg":      "audio/ogg",
	".oga":      "audio/ogg",
	".m4a":      "audio/mp4",
	".flac":     "audio/flac",
	".aac":      "audio/aac",
	".woff":     "font/woff",
	".woff2":    "font/woff2",
	".ttf":      "font/ttf",
	".otf":      "font/otf",
	".wasm":     "application/wasm",
	".yaml":     "application/yaml",
	".yml":      "application/yaml",
}

// mediaTypeOf is DSH `mime.lookup(displayPath) || 'application/octet-stream'`.
func mediaTypeOf(displayPath string) string {
	extension := strings.ToLower(path.Ext(displayPath))
	if mediaType, ok := mediaTypes[extension]; ok {
		return mediaType
	}
	if guessed := mime.TypeByExtension(extension); guessed != "" {
		if mediaType, _, err := mime.ParseMediaType(guessed); err == nil && mediaType != "" {
			return mediaType
		}
	}
	return "application/octet-stream"
}
