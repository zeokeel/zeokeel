// Port of DSH packages/host/open-in-app/src/index.ts.
//
// Host half of open-in-app: three routes on the composition's `webServer`
// serving the resolved application catalog, per-application icons, and the
// launch endpoint the browser split button posts to. The routes require an
// owner Peer. The catalog resolves lazily, once per plugin life, on the first
// request that needs it; a launch that finds its executable gone (`ENOENT`)
// invalidates that one entry and re-resolves it once.

package openinapp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis function-plugin name.
const Name = "open-in-app"

// Inject lists the route carrier and the PATH resolver.
var Inject = []string{webserver.ServiceName, subprocess.ServiceName}

// Config is the open-in-app host configuration.
type Config struct {
	// ProbeTimeoutMs is the per-command deadline for catalog-resolution host
	// commands (`xcode-select`, the Windows registry reads).
	ProbeTimeoutMs int `json:"probeTimeoutMs"`
	// IconTimeoutMs is the per-command deadline for icon-extraction host
	// commands.
	IconTimeoutMs int `json:"iconTimeoutMs"`
	// LaunchWatchMs is the early-failure watch window per launch.
	LaunchWatchMs int `json:"launchWatchMs"`
}

func boundedMs() *schemastery.Schema {
	return schemastery.Number().Step(1).Min(1).Max(600_000).Required()
}

// ConfigSchema is DSH's Config schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("probeTimeoutMs", boundedMs()),
	schemastery.Field("iconTimeoutMs", boundedMs()),
	schemastery.Field("launchWatchMs", boundedMs()),
)

// maxBodyBytes bounds open-route request bodies.
const maxBodyBytes = 64 * 1024

func sendJSON(w http.ResponseWriter, status int, payload any) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}

func sendMethodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	w.WriteHeader(http.StatusMethodNotAllowed)
}

type wireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func isOwner(peer webserver.PeerScope) bool {
	return peer != nil && peer.Principal().Kind == protocol.PrincipalOwner
}

// readBoundedBody collects a bounded request body; ok=false past the
// ceiling (the remainder is drained so the refusal is a readable response).
func readBoundedBody(r *http.Request) (string, bool, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return "", false, err
	}
	if len(data) > maxBodyBytes {
		_, _ = io.Copy(io.Discard, r.Body)
		return "", false, nil
	}
	return string(data), true, nil
}

func parseOpenBody(text string) (OpenInAppOpenPayload, bool) {
	var body any
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		return OpenInAppOpenPayload{}, false
	}
	object, ok := body.(map[string]any)
	if !ok {
		return OpenInAppOpenPayload{}, false
	}
	app, appOK := object["app"].(string)
	path, pathOK := object["path"].(string)
	if !appOK || !pathOK {
		return OpenInAppOpenPayload{}, false
	}
	return OpenInAppOpenPayload{App: app, Path: path}, true
}

// isAbsolute is Node `path.isAbsolute` for the host platform.
func isAbsolute(path string) bool {
	if runtime.GOOS == "windows" {
		return filepath.IsAbs(path) || strings.HasPrefix(path, `\`) || strings.HasPrefix(path, "/")
	}
	return filepath.IsAbs(path)
}

// Plugin is the open-in-app Cordis plugin.
type Plugin struct{}

// Name is the plugin name.
func (*Plugin) Name() string { return Name }

// Inject implements the cordis injection declaration.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

type iconFuture struct {
	once sync.Once
	icon *OpenInAppIcon
}

// Activate registers the owner-only apps, icon, and open routes.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	server, err := cordis.Require(ctx, webserver.Key)
	if err != nil {
		return err
	}
	runtime, err := cordis.Require(ctx, subprocess.Key)
	if err != nil {
		return err
	}
	ssh := launchenvironment.LaunchedThroughSsh(launchenvironment.LaunchEnvironmentOf(ctx))
	catalogInternals := func() OpenInAppInternals {
		return mergeInternals(OpenInAppInternals{
			SSH: &ssh,
			ResolveExecutable: func(name string) (string, bool) {
				// For detection, a name that does not resolve is unavailable.
				path, err := runtime.ResolveExecutable(context.Background(), name, nil)
				return path, err == nil
			},
		}, Internals.Catalog)
	}

	var (
		resolveOnce sync.Once
		resolutions *ResolvedApps
		resolveErr  error
	)
	availability := func() (*ResolvedApps, error) {
		resolveOnce.Do(func() { resolutions, resolveErr = ResolveOpenInAppApps(config.ProbeTimeoutMs, catalogInternals()) })
		return resolutions, resolveErr
	}
	var iconsMu sync.Mutex
	icons := map[string]*iconFuture{}
	iconOf := func(app OpenInAppApp, resolved *OpenInAppResolvedLaunch) (*OpenInAppIcon, error) {
		iconsMu.Lock()
		future, ok := icons[app.ID]
		if !ok {
			future = &iconFuture{}
			icons[app.ID] = future
		}
		iconsMu.Unlock()
		var extractErr error
		future.once.Do(func() {
			future.icon, extractErr = ExtractAppIcon(app, resolved, config.IconTimeoutMs, catalogInternals())
		})
		return future.icon, extractErr
	}
	// refreshResolution replaces one stale resolution after a
	// missing-executable launch.
	refreshResolution := func(app OpenInAppApp) (*OpenInAppResolvedLaunch, error) {
		apps, err := availability()
		if err != nil {
			return nil, err
		}
		fresh, err := ResolveLaunch(app, config.ProbeTimeoutMs, catalogInternals())
		if err != nil {
			return nil, err
		}
		iconsMu.Lock()
		delete(icons, app.ID)
		iconsMu.Unlock()
		if fresh == nil {
			apps.Delete(app.ID)
			return nil, nil
		}
		apps.Set(app.ID, fresh)
		return fresh, nil
	}
	forbidden := func(w http.ResponseWriter) {
		sendJSON(w, http.StatusForbidden, wireError{"forbidden", "owner access required"})
	}

	register := func(label string, route webserver.WebRoute) error {
		remove, err := server.Register(route)
		if err != nil {
			return err
		}
		if _, err := ctx.EffectLabeled(label, func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(remove)}
		}); err != nil {
			remove()
			return err
		}
		return nil
	}

	if err := register("open-in-app: GET "+OpenInAppAppsPath, webserver.WebRoute{
		Kind: webserver.RouteExact, Auth: webserver.AuthRequired, Path: OpenInAppAppsPath,
		Handler: func(w http.ResponseWriter, r *http.Request, peer webserver.PeerScope) error {
			if !isOwner(peer) {
				forbidden(w)
				return nil
			}
			if r.Method != http.MethodGet {
				sendMethodNotAllowed(w, "GET")
				return nil
			}
			apps, err := availability()
			if err != nil {
				return err
			}
			sendJSON(w, http.StatusOK, OpenInAppAppsPayload{Apps: apps.Keys()})
			return nil
		},
	}); err != nil {
		return err
	}

	if err := register("open-in-app: GET "+OpenInAppIconPrefixPath+"/<id>", webserver.WebRoute{
		Kind: webserver.RoutePrefix, Auth: webserver.AuthRequired, Path: OpenInAppIconPrefixPath,
		Handler: func(w http.ResponseWriter, r *http.Request, peer webserver.PeerScope) error {
			if !isOwner(peer) {
				forbidden(w)
				return nil
			}
			if r.Method != http.MethodGet {
				sendMethodNotAllowed(w, "GET")
				return nil
			}
			// WHATWG URL pathname: percent-encoding is kept.
			pathname := r.URL.EscapedPath()
			id := strings.TrimPrefix(strings.TrimPrefix(pathname, OpenInAppIconPrefixPath), "/")
			noIcon := func() { sendJSON(w, http.StatusNotFound, wireError{"not-found", "no icon for " + id}) }
			app, ok := catalogEntry(id)
			if !ok {
				noIcon()
				return nil
			}
			apps, err := availability()
			if err != nil {
				return err
			}
			resolved, ok := apps.Get(app.ID)
			if !ok {
				noIcon()
				return nil
			}
			icon, err := iconOf(app, resolved)
			if err != nil {
				return err
			}
			if icon == nil {
				noIcon()
				return nil
			}
			w.Header().Set("Content-Type", icon.ContentType)
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(icon.Bytes)
			return nil
		},
	}); err != nil {
		return err
	}

	return register("open-in-app: POST "+OpenInAppOpenPath, webserver.WebRoute{
		Kind: webserver.RouteExact, Auth: webserver.AuthRequired, Path: OpenInAppOpenPath,
		Handler: func(w http.ResponseWriter, r *http.Request, peer webserver.PeerScope) error {
			if !isOwner(peer) {
				forbidden(w)
				return nil
			}
			if r.Method != http.MethodPost {
				sendMethodNotAllowed(w, "POST")
				return nil
			}
			// The media-type essence must be exactly application/json.
			essence := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
			if _, ok := r.Header["Content-Type"]; !ok || essence != "application/json" {
				sendJSON(w, http.StatusUnsupportedMediaType, wireError{"unsupported-media-type", "content-type must be application/json"})
				return nil
			}
			text, within, err := readBoundedBody(r)
			if err != nil {
				sendJSON(w, http.StatusBadRequest, wireError{"bad-request", "request body unreadable"})
				return nil
			}
			if !within {
				sendJSON(w, http.StatusRequestEntityTooLarge, wireError{"payload-too-large", "request body is too large"})
				return nil
			}
			parsed, ok := parseOpenBody(text)
			if !ok {
				sendJSON(w, http.StatusBadRequest, wireError{"bad-request", `request body must be JSON with string "app" and "path"`})
				return nil
			}
			app, known := catalogEntry(parsed.App)
			var resolved *OpenInAppResolvedLaunch
			if known {
				apps, err := availability()
				if err != nil {
					return err
				}
				resolved, known = apps.Get(app.ID)
			}
			if !known {
				sendJSON(w, http.StatusBadRequest, wireError{"bad-request", "unknown or unavailable app: " + parsed.App})
				return nil
			}
			if parsed.Path == "" || !isAbsolute(parsed.Path) {
				sendJSON(w, http.StatusBadRequest, wireError{"bad-request", "path must be an absolute directory path"})
				return nil
			}
			if info, err := os.Stat(parsed.Path); err != nil || !info.IsDir() {
				sendJSON(w, http.StatusNotFound, wireError{"not-found", "directory does not exist: " + parsed.Path})
				return nil
			}
			outcome, err := LaunchResolved(resolved, parsed.Path, config.LaunchWatchMs, catalogInternals())
			if err != nil {
				return err
			}
			if outcome == OutcomeMissing {
				// The verified launcher is gone: refresh this one entry and
				// retry once with the fresh launcher.
				fresh, err := refreshResolution(app)
				if err != nil {
					return err
				}
				outcome = OutcomeFailed
				if fresh != nil {
					if outcome, err = LaunchResolved(fresh, parsed.Path, config.LaunchWatchMs, catalogInternals()); err != nil {
						return err
					}
				}
			}
			if outcome == OutcomeLaunched {
				sendJSON(w, http.StatusOK, map[string]bool{"ok": true})
			} else {
				sendJSON(w, http.StatusBadGateway, wireError{"launch-failed", "failed to launch " + app.ID})
			}
			return nil
		},
	})
}
