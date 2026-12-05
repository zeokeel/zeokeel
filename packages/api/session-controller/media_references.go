// Port of DSH packages/api/session-controller/src/media-references.ts.
//
// Authenticated GET/HEAD /api/file reads bounded file responses through the
// composed filesystem provider. Paths and MIME types do not restrict access;
// the connection service authenticates requests before this handler. A request
// without the current `v` version is redirected, uncached, to the versioned
// URL, whose response is cacheable indefinitely.

package sessioncontroller

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
)

// MediaFilePath is the authenticated file-display route.
const MediaFilePath = "/api/file"

// noStoreHeaders and versionedHeaders are the two header sets DSH applies.
// HTML and SVG files may be opened directly on the authenticated API origin,
// hence the sandbox CSP.
func mediaBaseHeaders() http.Header {
	header := http.Header{}
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	return header
}

// mediaResponse builds one response with the shared protection headers plus
// the cache policy.
func mediaResponse(status int, cacheControl string, body []byte) *connection.Response {
	header := mediaBaseHeaders()
	header.Set("Cache-Control", cacheControl)
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	response := &connection.Response{Status: status, Header: header}
	if reader != nil {
		response.Body = reader
	}
	return response
}

// mediaFail is DSH `fail(status, text)`: an uncacheable text refusal, with no
// body for HEAD.
func mediaFail(request *http.Request, status int, text string) *connection.Response {
	var body []byte
	if request.Method != http.MethodHead {
		body = []byte(text)
	}
	return mediaResponse(status, "private, no-store", body)
}

// mediaStatuses maps a filesystem failure code to the HTTP status DSH answers.
var mediaStatuses = map[fs.FsErrorCode]int{
	"FS_NOT_FOUND":         http.StatusNotFound,
	"FS_NOT_REGULAR_FILE":  http.StatusForbidden,
	"FS_PERMISSION_DENIED": http.StatusForbidden,
	"FS_SANDBOX_DENIED":    http.StatusForbidden,
	"FS_TOO_LARGE":         http.StatusRequestEntityTooLarge,
	"FS_ABORTED":           499,
}

// serveMediaFile is DSH `serveFile`.
func serveMediaFile(request *http.Request, provider fs.FileSystem, maxBytes int64) (*connection.Response, error) {
	signal := request.Context()
	params := request.URL.Query()
	raw := params.Get("path")
	if !params.Has("path") || raw == "" {
		return mediaFail(request, http.StatusBadRequest, "missing path"), nil
	}
	if strings.ContainsRune(raw, 0) || !path.IsAbs(raw) {
		return mediaFail(request, http.StatusBadRequest, "absolute path required"), nil
	}
	target, err := provider.Resolve(signal, raw, fs.ResolveOptions{})
	if err != nil {
		return mediaFailure(request, err)
	}
	info, err := provider.Stat(signal, target)
	if err != nil {
		return mediaFailure(request, err)
	}
	if info == nil {
		return mediaFail(request, http.StatusNotFound, "not found"), nil
	}
	if info.Type != "file" {
		return mediaFail(request, http.StatusForbidden, "not a regular file"), nil
	}
	if info.Size != nil && *info.Size > maxBytes {
		return mediaFail(request, http.StatusRequestEntityTooLarge, "file exceeds byte limit"), nil
	}
	version := string(info.Version)
	if params.Get("v") != version {
		// Relative to the request URL, so deployment prefixes and the Desktop
		// scheme are kept.
		query := url.Values{}
		query.Set("path", raw)
		query.Set("v", version)
		response := mediaResponse(http.StatusFound, "private, no-store", nil)
		response.Header.Set("Location", "?"+query.Encode())
		return response, nil
	}
	if request.Method == http.MethodHead {
		response := mediaResponse(http.StatusOK, "private, max-age=31536000, immutable", nil)
		response.Header.Set("Content-Type", mediaTypeOf(target.DisplayPath))
		if info.Size != nil {
			response.Header.Set("Content-Length", strconv.FormatInt(*info.Size, 10))
		}
		return response, nil
	}
	content, err := provider.ReadBytes(signal, target, maxBytes)
	if err != nil {
		return mediaFailure(request, err)
	}
	response := mediaResponse(http.StatusOK, "private, max-age=31536000, immutable", content)
	response.Header.Set("Content-Type", mediaTypeOf(target.DisplayPath))
	response.Header.Set("Content-Length", strconv.Itoa(len(content)))
	return response, nil
}

// mediaFailure is DSH's `FsError` branch: a typed filesystem refusal answers
// its status and the code as text; anything else propagates.
func mediaFailure(request *http.Request, err error) (*connection.Response, error) {
	var failure *fs.FsError
	if !errors.As(err, &failure) {
		return nil, err
	}
	status, ok := mediaStatuses[failure.Code]
	if !ok {
		status = http.StatusInternalServerError
	}
	return mediaFail(request, status, failure.Code), nil
}

// registerMediaReferences contributes the `/api/file` Fetch route when the
// connection, filesystem and attachment services are mounted (DSH
// `ctx.plugin(SessionMediaReferences)`).
func (c *SessionController) registerMediaReferences() error {
	conn, ok := cordis.Get(c.ctx, connection.Key)
	if !ok || conn == nil {
		return nil
	}
	provider, ok := cordis.Get(c.ctx, fs.Key)
	if !ok || provider == nil {
		return nil
	}
	attachments, ok := cordis.Get(c.ctx, attachment.Key)
	if !ok || attachments == nil {
		return nil
	}
	maxBytes := int64(attachments.ImageLimits().MaxImageBytes)
	_, err := conn.RegisterFetch(c.ctx, connection.ConnectionFetchRoute{
		Path:        MediaFilePath,
		Methods:     []string{http.MethodGet, http.MethodHead},
		RequestBody: connection.BodyBuffered,
		Fetch: func(request *http.Request) (*connection.Response, error) {
			return serveMediaFile(request, provider, maxBytes)
		},
	})
	return err
}
