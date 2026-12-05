// Port of DSH packages/host/webserver/src/index.ts — createGzipMiddleware.
//
// DSH wraps the `compression` and `negotiator` npm packages; this file
// reproduces their decision order for socket-backed HTTP responses (see
// PARITY.md for the approximations).

package webserver

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// gzipWriter applies gzip to eligible responses: the client must accept gzip
// and the media type must be compressible or multipart/form-data; known
// lengths below the threshold remain uncompressed, unknown-length streams are
// eligible immediately. Existing encodings, Cache-Control no-transform, range
// responses, SSE, and HEAD stay unchanged.
type gzipWriter struct {
	http.ResponseWriter
	request *http.Request
	config  Config
	decided bool
	gz      *gzip.Writer
}

func newGzipWriter(w http.ResponseWriter, r *http.Request, config Config) *gzipWriter {
	return &gzipWriter{ResponseWriter: w, request: r, config: config}
}

func (g *gzipWriter) WriteHeader(status int) {
	if !g.decided && status >= 200 {
		g.decide(status)
	}
	g.ResponseWriter.WriteHeader(status)
}

func (g *gzipWriter) Write(p []byte) (int, error) {
	if !g.decided {
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

// Flush flushes compressed bytes and the underlying writer.
func (g *gzipWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	_ = http.NewResponseController(g.ResponseWriter).Flush()
}

// Close finishes the gzip stream.
func (g *gzipWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
	}
}

func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *gzipWriter) decide(status int) {
	g.decided = true
	if status == http.StatusNoContent || status == http.StatusNotModified {
		return
	}
	header := g.Header()
	// filter(): range responses and SSE never compress; multipart/form-data
	// always may; everything else follows the compressible media types.
	if header.Get("Content-Range") != "" {
		return
	}
	contentType := strings.ToLower(header.Get("Content-Type"))
	if strings.HasPrefix(contentType, "text/event-stream") {
		return
	}
	mediaType := strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0])
	if mediaType != "multipart/form-data" && !compressibleType(mediaType) {
		return
	}
	// shouldTransform(): Cache-Control no-transform.
	if hasNoTransform(header.Values("Cache-Control")) {
		return
	}
	addVary(header, "Accept-Encoding")
	if length := header.Get("Content-Length"); length != "" {
		if n, err := strconv.Atoi(length); err == nil && n < g.config.CompressionThresholdBytes {
			return
		}
	}
	if encoding := header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return
	}
	if g.request.Method == http.MethodHead {
		return
	}
	if !acceptsGzip(g.request.Header.Values("Accept-Encoding")) {
		return
	}
	writer, err := gzip.NewWriterLevel(g.ResponseWriter, g.config.CompressionLevel)
	if err != nil {
		return
	}
	header.Del("Content-Length")
	header.Set("Content-Encoding", "gzip")
	g.gz = writer
}

func hasNoTransform(values []string) bool {
	for _, value := range values {
		for _, directive := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(directive), "no-transform") {
				return true
			}
		}
	}
	return false
}

func addVary(header http.Header, field string) {
	for _, value := range header.Values("Vary") {
		for _, existing := range strings.Split(value, ",") {
			existing = strings.TrimSpace(existing)
			if existing == "*" || strings.EqualFold(existing, field) {
				return
			}
		}
	}
	if current := header.Get("Vary"); current != "" {
		header.Set("Vary", current+", "+field)
		return
	}
	header.Set("Vary", field)
}

// acceptsGzip is Negotiator.encoding(['gzip', 'identity']) === 'gzip'.
func acceptsGzip(values []string) bool {
	if len(values) == 0 {
		return false
	}
	gzipQ, identityQ, wildcardQ := -1.0, -1.0, -1.0
	minQ := 1.0
	for _, value := range values {
		for _, entry := range strings.Split(value, ",") {
			parts := strings.Split(strings.TrimSpace(entry), ";")
			coding := strings.ToLower(strings.TrimSpace(parts[0]))
			if coding == "" {
				continue
			}
			q := 1.0
			for _, param := range parts[1:] {
				key, val, ok := strings.Cut(strings.TrimSpace(param), "=")
				if ok && strings.EqualFold(strings.TrimSpace(key), "q") {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
						q = parsed
					}
				}
			}
			if q < minQ {
				minQ = q
			}
			switch coding {
			case "gzip":
				gzipQ = q
			case "identity":
				identityQ = q
			case "*":
				wildcardQ = q
			}
		}
	}
	if gzipQ < 0 {
		gzipQ = wildcardQ
	}
	if identityQ < 0 {
		identityQ = wildcardQ
		if identityQ < 0 {
			identityQ = minQ
		}
	}
	return gzipQ > 0 && gzipQ >= identityQ
}

var compressibleTypes = map[string]bool{
	"application/json":              true,
	"application/javascript":        true,
	"application/x-javascript":      true,
	"application/ecmascript":        true,
	"application/xml":               true,
	"application/wasm":              true,
	"application/x-ndjson":          true,
	"application/rtf":               true,
	"application/x-sh":              true,
	"application/x-tar":             true,
	"application/vnd.ms-fontobject": true,
	"font/otf":                      true,
	"font/ttf":                      true,
	"image/bmp":                     true,
	"image/svg+xml":                 true,
	"image/x-icon":                  true,
	"image/vnd.microsoft.icon":      true,
}

// compressibleType approximates the `compressible` package over mime-db.
func compressibleType(mediaType string) bool {
	if mediaType == "" {
		return false
	}
	if compressibleTypes[mediaType] || strings.HasPrefix(mediaType, "text/") {
		return true
	}
	for _, suffix := range []string{"+json", "+text", "+xml"} {
		if strings.HasSuffix(mediaType, suffix) {
			return true
		}
	}
	return false
}
