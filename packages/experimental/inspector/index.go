// Port of DSH packages/experimental/inspector/src/index.ts and
// src/host/plugin.ts.
//
// Experimental cross-realm CDP hub for Host debugging and Client Runtime
// inspection. The Host face starts the Inspector Worker, exposes the
// `inspector` Cordis service, injects the browser bootstrap, and serves the
// DevTools routes.
//
// Deviations from DSH (each with its user-visible consequence in PARITY.md):
//   - the Worker is in-process (no `worker_threads`), so platform
//     unavailability cannot happen;
//   - `captureFetch` wraps the process default HTTP transport instead of
//     `globalThis.fetch`;
//   - the DevTools frontend asset tree is not shipped with the Go binary;
//   - `--inspect` does not launch a browser.

package inspector

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name shared with the Client face.
const Name = "experimental-inspector"

// Inject is the Web Host and authenticated browser bootstrap transport.
func Inject() []string { return []string{webserver.ServiceName, connection.ServiceName} }

// Plugin is the Loader row `@deepseek-ai/dsh-experimental-inspector`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return Inject() }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate starts inspection for the Host.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}

// DevtoolsPath is the authenticated DevTools frontend prefix.
const DevtoolsPath = "/inspector/devtools"

// Apply starts the Worker, exposes `ctx.inspector`, and injects the matching
// Client bootstrap.
//
// The bootstrap route exists before the Worker is ready, so a Client published
// during startup waits instead of failing. Every startup failure rolls the
// effect back and rejects the fiber.
func Apply(ctx cordis.Context, config Config) error {
	options := config.Options()
	spec, err := ResolveInspectorOptions(&options)
	if err != nil {
		return err
	}
	webServer, hasWebServer := cordis.Get(ctx, webserver.Key)
	conn, hasConnection := cordis.Get(ctx, connection.Key)
	if !hasWebServer || !hasConnection || webServer == nil || conn == nil {
		return errors.New("experimental-inspector: required services are unavailable")
	}
	state := &inspectorState{}
	disposers := make([]DisposeFunc, 0, 8)
	removeDisposer := func(dispose func()) {
		if dispose == nil {
			return
		}
		disposers = append(disposers, func() error {
			dispose()
			return nil
		})
	}
	// rollback is DSH's initialization rollback: release what was acquired and
	// leave the fiber rejected.
	rollback := func() {
		if disposeErr := DisposeInspectorResources(disposers, nil,
			"experimental-inspector: initialization rollback failed"); disposeErr != nil {
			ctx.Logger().Error("experimental-inspector: initialization rollback failed",
				map[string]any{"error": disposeErr.Error()})
		}
	}

	// The bootstrap route exists before the Worker is ready, so a Client
	// published during startup waits instead of failing.
	unregister, registerErr := conn.RegisterFetch(ctx, connection.ConnectionFetchRoute{
		Path:        InspectorBootstrapPath,
		Methods:     []connection.ConnectionFetchMethod{http.MethodGet},
		RequestBody: connection.BodyBuffered,
		Fetch:       func(*http.Request) (*connection.Response, error) { return state.bootstrap(), nil },
	})
	if registerErr != nil {
		return registerErr
	}
	removeDisposer(unregister)

	handle, startErr := StartInspector(&options)
	if startErr != nil {
		state.settle(nil)
		rollback()
		return startErr
	}
	state.settle(handle)

	removeDisposer(PublishCordisTree(ctx, handle.Source, CordisTreeLimits{
		MaxNodes: spec.MaxCordisNodes,
		MaxBytes: MaxStatePayloadBytes(spec.MaxSourceFrameBytes),
	}))

	serviceDisposer, provideErr := ctx.Provide(ServiceKey, NewService(handle.Source.Connection()))
	if provideErr != nil {
		_ = handle.Close()
		rollback()
		return provideErr
	}
	removeDisposer(func() { serviceDisposer.Dispose() })

	injectDisposer, injectErr := webserver.OnIndexInject(ctx, func(table *webserver.IndexInjectionTable, _ webserver.PeerScope) {
		table.Push(webserver.IndexInjection{
			Kind:  webserver.KindGlobal,
			Name:  "__DSH_INSPECTOR__",
			Value: handle.Endpoint.Client.Object(),
		})
	})
	if injectErr != nil {
		_ = handle.Close()
		rollback()
		return injectErr
	}
	removeDisposer(func() { injectDisposer.Dispose() })

	routeDisposer, routeErr := webServer.Register(webserver.WebRoute{
		Kind:    webserver.RoutePrefix,
		Path:    DevtoolsPath,
		Auth:    webserver.AuthRequired,
		Handler: devtoolsHandler(),
	})
	if routeErr != nil {
		_ = handle.Close()
		rollback()
		return routeErr
	}
	removeDisposer(routeDisposer)

	upgradeDisposer, upgradeErr := webServer.RegisterUpgrade(webserver.WebUpgradeRoute{
		Path:    DevtoolsPath + "/cdp",
		Auth:    webserver.AuthRequired,
		Handler: cdpProxyHandler(handle.Endpoint.WebSocketDebuggerURL),
	})
	if upgradeErr != nil {
		_ = handle.Close()
		rollback()
		return upgradeErr
	}
	removeDisposer(upgradeDisposer)

	// This readiness URL is emitted while the plugin tree is still loading,
	// before a logger sink is guaranteed, so it stays on stdout like DSH.
	println("dsh inspector: " + handle.Endpoint.DevtoolsFrontendURL)

	// Everything acquired above is owned by this one effect, released in
	// reverse order with the Worker closed last (DSH disposeInspectorResources).
	_, err = ctx.EffectLabeled("experimental-inspector: Host Worker", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			if disposeErr := DisposeInspectorResources(disposers, handle.Close,
				"experimental-inspector: disposal failed"); disposeErr != nil {
				ctx.Logger().Error("experimental-inspector: disposal failed", map[string]any{"error": disposeErr.Error()})
			}
		})}
	})
	return err
}

// inspectorState answers bootstrap requests until the Worker settles.
type inspectorState struct {
	mutex   sync.Mutex
	handle  *InspectorHandle
	settled bool
}

func (s *inspectorState) settle(handle *InspectorHandle) {
	s.mutex.Lock()
	s.handle = handle
	s.settled = true
	s.mutex.Unlock()
}

// bootstrap is DSH's `bootstrapResponse`: the Client JSON, or 503 while the
// Inspector is unavailable.
func (s *inspectorState) bootstrap() *connection.Response {
	headers := http.Header{"Cache-Control": []string{"no-store"}}
	s.mutex.Lock()
	handle := s.handle
	settled := s.settled
	s.mutex.Unlock()
	if !settled || handle == nil {
		// A request racing an in-flight start waits for the effect to settle.
		if !settled {
			<-waitSettled(s)
		}
	}
	s.mutex.Lock()
	handle = s.handle
	s.mutex.Unlock()
	if handle == nil {
		return &connection.Response{Status: http.StatusServiceUnavailable, Header: headers}
	}
	headers.Set("Content-Type", "application/json; charset=utf-8")
	return &connection.Response{
		Status: http.StatusOK,
		Header: headers,
		Body:   io.NopCloser(bytes.NewReader([]byte(sessionformat.Stringify(handle.Endpoint.Client.Object())))),
	}
}

// waitSettled blocks until settle is observed.
func waitSettled(s *inspectorState) chan struct{} {
	done := make(chan struct{})
	go func() {
		for {
			s.mutex.Lock()
			settled := s.settled
			s.mutex.Unlock()
			if settled {
				close(done)
				return
			}
			timeSleepMs(1)
		}
	}()
	return done
}

// devtoolsHandler serves the DevTools frontend from the published package's
// `lib/devtools` tree when it is installed next to the running binary.
func devtoolsHandler() webserver.WebHandler {
	return func(writer http.ResponseWriter, request *http.Request, peer webserver.PeerScope) error {
		if principalKind(peer) != webserver.PrincipalOwner {
			writer.Header().Set("cache-control", "no-store")
			writer.WriteHeader(http.StatusForbidden)
			_, _ = writer.Write([]byte("forbidden"))
			return nil
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			writer.Header().Set("allow", "GET, HEAD")
			writer.WriteHeader(http.StatusMethodNotAllowed)
			return nil
		}
		pathname := request.URL.Path
		trimmed := strings.TrimPrefix(pathname, DevtoolsPath)
		if trimmed == "" || trimmed == "/" {
			location := "devtools_app.html"
			if request.URL.RawQuery != "" {
				location += "?" + request.URL.RawQuery
			}
			writer.Header().Set("location", location)
			writer.WriteHeader(http.StatusFound)
			return nil
		}
		root := DevtoolsAssetsRoot()
		if root == "" {
			writer.WriteHeader(http.StatusNotFound)
			return nil
		}
		relative := strings.TrimPrefix(trimmed, "/")
		if strings.Contains(relative, "..") || strings.HasPrefix(relative, "/") {
			writer.WriteHeader(http.StatusNotFound)
			return nil
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
		if err != nil {
			writer.WriteHeader(http.StatusNotFound)
			return nil
		}
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("content-type", contentTypeFor(relative))
		writer.WriteHeader(http.StatusOK)
		if request.Method != http.MethodHead {
			_, _ = writer.Write(data)
		}
		return nil
	}
}

// cdpProxyHandler tunnels the authenticated DevTools WebSocket to the Worker's
// CDP endpoint, preserving the Client selection query.
func cdpProxyHandler(upstream string) webserver.UpgradeHandler {
	return func(request *http.Request, socket *webserver.UpgradeSocket, peer webserver.PeerScope) error {
		if principalKind(peer) != webserver.PrincipalOwner {
			return writeForbidden(socket)
		}
		selected, hasSelection, err := ReadInspectorClientSelection(request.URL)
		if err != nil {
			return writeBadRequest(socket)
		}
		target, err := url.Parse(upstream)
		if err != nil {
			return err
		}
		if hasSelection {
			query := target.Query()
			query.Set(InspectorClientQuery, selected)
			target.RawQuery = query.Encode()
		}
		return proxyWebSocket(socket, request, target)
	}
}

func principalKind(peer webserver.PeerScope) string {
	if peer == nil {
		return ""
	}
	return peer.Principal().Kind
}

func writeForbidden(socket *webserver.UpgradeSocket) error {
	_, err := socket.Write([]byte("HTTP/1.1 403 Forbidden\r\nConnection: close\r\nCache-Control: no-store\r\nContent-Length: 0\r\n\r\n"))
	return err
}

func writeBadRequest(socket *webserver.UpgradeSocket) error {
	_, err := socket.Write([]byte("HTTP/1.1 400 Bad Request\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"))
	return err
}

// DevtoolsAssetsRoot is the published DevTools frontend directory, or "" when
// the package is not installed beside the running binary.
func DevtoolsAssetsRoot() string {
	if configured := os.Getenv("ZEOKEEL_INSPECTOR_DEVTOOLS"); configured != "" {
		return configured
	}
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	candidate := filepath.Join(filepath.Dir(executable), "node_modules", "@deepseek-ai",
		"dsh-experimental-inspector", "lib", "devtools")
	if info, err := os.Stat(candidate); err == nil && info.IsDir() {
		return candidate
	}
	return ""
}

func contentTypeFor(name string) string {
	switch {
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".js"), strings.HasSuffix(name, ".mjs"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".png"):
		return "image/png"
	case strings.HasSuffix(name, ".wasm"):
		return "application/wasm"
	default:
		return "application/octet-stream"
	}
}
