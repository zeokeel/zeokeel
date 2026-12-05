// Port of DSH apps/desktop/src/web-document.ts (application document and
// authenticated HTTP forwarding) and the URL/injection handoff in
// apps/desktop-host/src/index.ts (`ready {url, injections}`).
//
// DSH serves its own document at `dsh-app://app/` and forwards application
// requests to the owned Host, attaching the Desktop credential as a Cookie
// header and withholding `set-cookie` so the Host's cookie never reaches the
// page. ZeoKeel's shell does the same over HTTP on its own loopback origin:
//
//   GET /                        the Host's rendered index, brand-rewritten
//   GET /zeokeel-favicon.svg     the shell's own mark
//   GET /zeokeel.webmanifest     the shell's own manifest
//   GET /zeokeel-file-drop.js    the page half of native file drops
//   everything else              forwarded to the Host with its session cookie
//
// The window therefore has exactly one origin (the shell), the Host stays
// loopback-only, and the launcher token URL is consumed once, by the shell.

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// WithheldResponseHeaders are not relayed to the renderer: `set-cookie` would
// hand the Host's authentication cookie to the page's cookie jar, which the
// shell owns instead, and the rest describe the Host's connection.
//
// `content-encoding` is deliberately *not* withheld. The body is relayed
// byte-for-byte, so the header that says how to decode it must travel with it:
// dropping the header while forwarding compressed bytes leaves the renderer
// parsing a gzip stream as JavaScript ("SyntaxError: Invalid character
// '\u001f'") and the window stays blank. The shell also never asks the Host to
// compress (the hop is loopback, see the Rewrite hook), so in practice the Host
// answers with plain bytes and the header is absent anyway.
var WithheldResponseHeaders = []string{
	"set-cookie", "content-length", "transfer-encoding",
	"connection", "keep-alive", "te", "trailer", "upgrade",
	"proxy-authenticate", "proxy-authorization",
}

// ShellOptions are the facts a shell document server starts from.
type ShellOptions struct {
	// Upstream is the Host's loopback origin.
	Upstream *url.URL
	// Cookie is the Host session cookie header value to attach to every
	// forwarded request (captured once from the launcher URL).
	Cookie string
	// Client performs the document fetch; nil uses a 30 s default client.
	Client *http.Client
	// Listener binds the shell origin; nil binds 127.0.0.1 on an OS-assigned
	// port.
	Listener net.Listener
}

// Shell is the window's document origin.
type Shell struct {
	upstream *url.URL
	cookie   string
	client   *http.Client
	listener net.Listener
	server   *http.Server
	proxy    *httputil.ReverseProxy
	origin   string
}

// NewShell validates the upstream and builds the document server.
func NewShell(options ShellOptions) (*Shell, error) {
	if options.Upstream == nil || options.Upstream.Host == "" {
		return nil, errors.New("desktop shell: missing host origin")
	}
	if !isLoopbackHost(options.Upstream.Hostname()) {
		return nil, fmt.Errorf("desktop shell: host origin %q is not loopback", options.Upstream.Host)
	}
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	shell := &Shell{upstream: options.Upstream, cookie: options.Cookie, client: client, listener: options.Listener}
	shell.proxy = &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(shell.upstream)
			request.Out.Host = shell.upstream.Host
			request.Out.Header.Del("Origin")
			request.Out.Header.Del("Cookie")
			request.Out.Header.Del("Sec-Fetch-Site")
			// The renderer's `Accept-Encoding` is not forwarded: compression on
			// a loopback hop buys nothing and only creates a second, silent
			// failure mode — a compressed body relayed with its encoding header
			// withheld. Deleting the header makes the proxy's own transport ask
			// for gzip and decode it, so the page always receives plain bytes.
			request.Out.Header.Del("Accept-Encoding")
			if shell.cookie != "" {
				request.Out.Header.Set("Cookie", shell.cookie)
			}
		},
		ModifyResponse: func(response *http.Response) error {
			// A 101 response *is* the protocol switch, and ReverseProxy reads
			// its `Upgrade`/`Connection` tokens *after* this hook runs
			// (handleUpgradeResponse). Withholding them here makes every
			// WebSocket fail with `backend tried to switch protocol "" when
			// "websocket" was requested`, which the page shows as a permanent
			// "reconnecting" state: the Host's `/api/*` stream is the one path
			// the shell must tunnel byte for byte rather than describe.
			if response.StatusCode == http.StatusSwitchingProtocols {
				return nil
			}
			for _, name := range WithheldResponseHeaders {
				response.Header.Del(name)
			}
			if strings.HasPrefix(response.Request.URL.Path, "/plugins/") {
				// Plugin bundles are immutable under a per-launch revision; a
				// disk cache would only accumulate packages no later launch
				// can reuse.
				response.Header.Set("Cache-Control", "no-store")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "ZeoKeel: the application host did not answer", http.StatusBadGateway)
		},
	}
	return shell, nil
}

// Handler is the document server's handler (exported for tests).
func (s *Shell) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !s.sameOrigin(origin) {
			http.Error(w, "ZeoKeel: rejected a foreign origin", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/", "/index.html":
			s.serveDocument(w, r)
			return
		case FaviconPath:
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Header().Set("Cache-Control", "no-cache")
			if r.Method != http.MethodHead {
				_, _ = w.Write(FaviconSVG)
			}
			return
		case ManifestPath:
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-cache")
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, WebManifest)
			}
			return
		case FileDropScriptPath:
			// The bridge must match the document's revision, and it is small:
			// revalidate on every launch instead of caching it.
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != http.MethodHead {
				_, _ = w.Write(FileDropBridgeJS)
			}
			return
		}
		// Every other path and method belongs to the Host: the shared API
		// takes POST, DELETE, and WebSocket upgrades there.
		s.proxy.ServeHTTP(w, r)
	})
}

// sameOrigin reports whether origin is this shell's own origin.
func (s *Shell) sameOrigin(origin string) bool {
	return s.origin != "" && strings.EqualFold(strings.TrimSuffix(origin, "/"), s.origin)
}

// serveDocument fetches the Host's rendered index and applies the brand
// overlay.
func (s *Shell) serveDocument(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	target := *s.upstream
	target.Path = "/"
	target.RawQuery = r.URL.RawQuery
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		http.Error(w, "ZeoKeel: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if s.cookie != "" {
		request.Header.Set("Cookie", s.cookie)
	}
	response, err := s.client.Do(request)
	if err != nil {
		http.Error(w, "ZeoKeel: the application host did not answer", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		// An unauthenticated or failed Host render is reported as-is; the page
		// still gets a body so the window never shows a blank document.
		body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<16))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(response.StatusCode)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return
	}
	document, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		http.Error(w, "ZeoKeel: the application document could not be read", http.StatusBadGateway)
		return
	}
	document = RewriteIndexDocument(document)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(document)
	}
}

// Start binds the loopback listener and serves the window origin.
func (s *Shell) Start() error {
	if s.listener == nil {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		s.listener = listener
	}
	s.origin = "http://" + s.listener.Addr().String()
	s.server = &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.server.Serve(s.listener) }()
	return nil
}

// URL is the document origin the window loads.
func (s *Shell) URL() string { return s.origin + "/" }

// Origin is the document origin without the path.
func (s *Shell) Origin() string { return s.origin }

// Close stops the document server.
func (s *Shell) Close(ctx context.Context) error {
	if s.server == nil {
		return nil
	}
	return s.server.Shutdown(ctx)
}

// CaptureHostSessionCookie consumes the launcher URL once and returns the Host
// session cookie header value.
//
// The shipped shell does not use it: with the Desktop credential
// (apps/desktop-host/credential.go) the Host answers `dsh-desktop-session`
// directly and this token exchange has no part in the login. It stays for a
// Host booted without a credential (the `zeokeel web`-style launch and the
// token tests), and for embedders that prefer the launcher-token path.
//
// The launcher token exchange answers with a `dsh-auth-*` cookie (the same
// names packages/host/authentication-token issues) on the index response, with
// or without a redirect. The cookie is kept in shell memory only; it is never
// written to the page's cookie jar.
func CaptureHostSessionCookie(ctx context.Context, loginURL string, client *http.Client) (string, error) {
	parsed, err := url.Parse(loginURL)
	if err != nil {
		return "", fmt.Errorf("desktop shell: invalid launcher URL: %w", err)
	}
	if !isLoopbackHost(parsed.Hostname()) {
		return "", fmt.Errorf("desktop shell: launcher URL %q is not loopback", loginURL)
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	copied := *client
	copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return "", err
	}
	response, err := copied.Do(request)
	if err != nil {
		return "", fmt.Errorf("desktop shell: launcher URL unreachable: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	var pairs []string
	for _, cookie := range response.Cookies() {
		if strings.HasPrefix(cookie.Name, "dsh-auth-") {
			pairs = append(pairs, cookie.Name+"="+cookie.Value)
		}
	}
	if len(pairs) == 0 {
		return "", errors.New("desktop shell: the host issued no session cookie")
	}
	return strings.Join(pairs, "; "), nil
}
