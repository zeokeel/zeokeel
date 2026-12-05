// Port of DSH packages/host/frontend-static/src/index.ts.
//
// @deepseek-ai/dsh-host-frontend-static — SPA dist server over the webserver
// fallback seat: a webserver resource serving the built frontend directory
// with explicit index entry points. A readable index renders at the dist root
// and configured index path; missing paths return 404, traversal outside the
// dist root is 403, unknown extensions ship as octet-stream, and non-GET/HEAD
// is 405. An HTTP index request first passes Connection's browser
// authentication and renders for its admitted Peer; an in-process read renders
// for the Peer its caller admitted. Both renders go through the webserver's
// index render (structured injection rows, then raw taps). Non-index assets
// stay public; every file other than the index carries a weak ETag with
// `cache-control: no-cache` and answers a matching `If-None-Match` with 304,
// while the index carries no cache headers.
//
// Go deviation (PARITY.md): the dist is an fs.FS — the embedded
// github.com/zeokeel/zeokeel/frontend FS by default — and distIndex names the
// index inside it; an absolute OS path still serves that directory from disk.

package frontendstatic

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// Name is the stable Cordis plugin name.
const Name = "frontend-static"

// Inject lists the services required before the authenticated fallback seat
// can be claimed.
var Inject = []string{"webServer", "connection"}

// DefaultDistIndex is the Web shell's index inside the embedded frontend FS
// (DSH's web-app bundle supplies distIndex through a `!!js` expression).
const DefaultDistIndex = "dist/web/index.html"

// Config is the plugin config: the dist anchor.
type Config struct {
	// DistIndex is the index.html inside the dist root: a slash-separated path
	// inside the plugin FS, or an absolute OS path served from disk.
	DistIndex string `yaml:"distIndex" json:"distIndex"`
}

// ParseConfig reads the dist anchor; an empty distIndex uses DefaultDistIndex.
func ParseConfig(value cordis.Value) (Config, error) {
	var config Config
	switch v := value.(type) {
	case nil:
	case Config:
		config = v
	case *Config:
		if v != nil {
			config = *v
		}
	default:
		encoded, err := yaml.Marshal(value)
		if err == nil {
			err = yaml.Unmarshal(encoded, &config)
		}
		if err != nil {
			return Config{}, fmt.Errorf("frontend-static: invalid config: %w", err)
		}
	}
	if config.DistIndex == "" {
		config.DistIndex = DefaultDistIndex
	}
	return config, nil
}

const htmlMIME = "text/html; charset=utf-8"

var mime = map[string]string{
	".html": htmlMIME,
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	// Launchers require an image Content-Type for the install icons.
	".png":         "image/png",
	".svg":         "image/svg+xml",
	".json":        "application/json",
	".map":         "application/json",
	".webmanifest": "application/manifest+json",
	// The packed VFS image. Served as its own bytes, never as a
	// Content-Encoding: the worker inflates the body itself.
	".gz": "application/gzip",
}

// isStaticMiss reports an absent or non-file target (DSH: ENOENT, EISDIR,
// ENOTDIR).
func isStaticMiss(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) ||
		errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.EISDIR)
}

// resolveTarget decodes a request pathname and resolves it under the dist
// root: "." is the root itself; a result escaping the root starts with "..".
// A malformed percent-escape or a NUL byte is an error (DSH's
// decodeURIComponent and readFile reject them).
func resolveTarget(escapedPath string) (string, error) {
	decoded, err := url.PathUnescape(escapedPath)
	if err != nil {
		return "", err
	}
	if strings.ContainsRune(decoded, 0) {
		return "", fmt.Errorf("frontend-static: path %q contains a null byte", decoded)
	}
	return path.Clean("./" + decoded), nil
}

func outsideRoot(rel string) bool { return rel == ".." || strings.HasPrefix(rel, "../") }

// serveStatic answers one GET or HEAD dist request; the webserver answers any
// other method with 405 before a resource runs. renderIndex is present for
// index requests to turn the raw index.html into the served document. A file
// other than the index carries `cache-control: no-cache` and a weak ETag from
// a SHA-1 of its bytes, and a matching `If-None-Match` receives an empty 304.
func serveStatic(r *http.Request, dist fs.FS, distIndex string, renderIndex func(string) (string, error)) (*webserver.Response, error) {
	rel, err := resolveTarget(r.URL.EscapedPath())
	if err != nil {
		return nil, err
	}
	// Traversal rejection: the target must be the root itself or stay under it.
	if outsideRoot(rel) {
		return &webserver.Response{Status: http.StatusForbidden, Header: http.Header{}}, nil
	}
	var body []byte
	header := http.Header{}
	if renderIndex != nil {
		raw, err := fs.ReadFile(dist, distIndex)
		if err != nil {
			if isStaticMiss(err) {
				return &webserver.Response{Status: http.StatusNotFound, Header: http.Header{}}, nil
			}
			return nil, err
		}
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		html, err := renderIndex(string(raw))
		if err != nil {
			return nil, err
		}
		body = []byte(html)
		header.Set("Content-Type", htmlMIME)
	} else {
		info, err := fs.Stat(dist, rel)
		if err == nil && info.IsDir() {
			err = syscall.EISDIR
		}
		if err == nil {
			body, err = fs.ReadFile(dist, rel)
		}
		if err != nil {
			// Only absent or non-file targets are 404; other failures reach
			// the caller, which the webserver answers with 400 over HTTP.
			if isStaticMiss(err) {
				return &webserver.Response{Status: http.StatusNotFound, Header: http.Header{}}, nil
			}
			return nil, err
		}
		// Weak: gzip changes the transferred bytes.
		digest := sha1.Sum(body)
		etag := `W/"` + base64.RawURLEncoding.EncodeToString(digest[:]) + `"`
		header.Set("Cache-Control", "no-cache")
		header.Set("Etag", etag)
		if r.Header.Get("If-None-Match") == etag {
			return &webserver.Response{Status: http.StatusNotModified, Header: header}, nil
		}
		contentType, known := mime[path.Ext(rel)]
		if !known {
			contentType = "application/octet-stream"
		}
		header.Set("Content-Type", contentType)
	}
	if r.Method == http.MethodHead {
		return &webserver.Response{Status: http.StatusOK, Header: header}, nil
	}
	return &webserver.Response{Status: http.StatusOK, Header: header, Body: bytes.NewReader(body)}, nil
}

var headOpen = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)

// insertBase inserts `<base href="./">` after the first opening head tag.
func insertBase(html string) string {
	at := headOpen.FindStringIndex(html)
	if at == nil {
		return html
	}
	return html[:at[1]] + `<base href="./">` + html[at[1]:]
}

// Plugin claims the webserver fallback seat with a resource serving the
// dist. FS is the dist file system; nil uses the embedded frontend.FS.
type Plugin struct {
	FS fs.FS
}

// Name is the plugin display name.
func (*Plugin) Name() string { return Name }

// Inject declares the gating services.
func (*Plugin) Inject() []string { return Inject }

// resolveDist roots the dist FS at the directory holding distIndex and
// returns the index name inside it.
func (p *Plugin) resolveDist(distIndex string) (fs.FS, string, error) {
	if filepath.IsAbs(distIndex) {
		return os.DirFS(filepath.Dir(distIndex)), filepath.Base(distIndex), nil
	}
	fsys := p.FS
	if fsys == nil {
		fsys = frontend.FS
	}
	clean := path.Clean(strings.TrimPrefix(distIndex, "/"))
	root := path.Dir(clean)
	if root == "." {
		return fsys, clean, nil
	}
	sub, err := fs.Sub(fsys, root)
	if err != nil {
		return nil, "", err
	}
	return sub, path.Base(clean), nil
}

// Activate claims the webserver fallback seat.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	dist, distIndex, err := p.resolveDist(config.DistIndex)
	if err != nil {
		return err
	}
	server, err := ctx.Require(webserver.Key)
	if err != nil {
		return err
	}
	isIndex := func(rel string) bool { return rel == "." || rel == distIndex }
	dispose, err := server.RegisterFallback(webserver.WebFallback{
		AuthSelector: func(request *webserver.WebAuthRequest) (webserver.WebAuthPolicy, error) {
			rel, err := resolveTarget(request.URL.EscapedPath())
			if err != nil {
				return "", err
			}
			if isIndex(rel) {
				return webserver.AuthRequired, nil
			}
			return webserver.AuthAnonymous, nil
		},
		Resource: func(r *http.Request, peer webserver.PeerScope) (*webserver.Response, error) {
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			rel, err := resolveTarget(r.URL.EscapedPath())
			if err != nil {
				return nil, err
			}
			if !isIndex(rel) {
				return serveStatic(r, dist, distIndex, nil)
			}
			// WebServer admits every index request before invoking this resource.
			render := func(html string) (string, error) {
				if err := r.Context().Err(); err != nil {
					return "", err
				}
				if peer != nil && peer.Signal() != nil && peer.Signal().Err() != nil {
					return "", peer.Signal().Err()
				}
				rendered, err := server.RenderIndex(html, peer)
				if err != nil {
					return "", err
				}
				return insertBase(rendered), nil
			}
			return serveStatic(r, dist, distIndex, render)
		},
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(dispose)} }); err != nil {
		dispose()
		return err
	}
	return nil
}
