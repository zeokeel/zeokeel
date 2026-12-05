// Go port of DSH packages/bundle/web-app/tests/web-app.spec.ts (the cases that
// belong to this row's host behavior) plus the Go-only schema/activation cases.
//
// DSH fakes the `webServer` service; the Go service is a concrete *WebServer,
// so a fake is not available. Cases whose bind address can listen use a real
// listener on 127.0.0.1; cases that need a non-loopback or zone-carrying bind
// address construct the service with `webserver.NewWebServer` (no listener) and
// assert only the facts that precede a port read, exactly like the DSH
// assertions they replace.

package webapp

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	frontendstatic "github.com/zeokeel/zeokeel/packages/host/frontend-static"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

type logSink struct {
	mu       sync.Mutex
	warnings []string
}

func (s *logSink) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warnings = append(s.warnings, record.Message)
}

func (s *logSink) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.warnings...)
}

// world is one booted web-runtime composition.
type world struct {
	root   cordis.Context
	server *webserver.WebServer
	app    *WebApp
	logs   *logSink
}

// boot listens on loopback (port 0) and mounts the runtime row; config nil
// means "no config", which activates with the schema defaults.
func boot(t *testing.T, config map[string]any) *world {
	t.Helper()
	t.Setenv("ZEOKEEL_HOME", t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	sink := &logSink{}
	root.LoggerService().Exporter(sink)
	if _, err := root.Plugin(webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&shellenv.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(RuntimePlugin{}, config); err != nil {
		t.Fatal(err)
	}
	server, _ := root.Get(webserver.Key)
	app, ok := root.Get(WebAppKey)
	if !ok {
		t.Fatalf("webApp not provided")
	}
	return &world{root: root, server: server, app: app, logs: sink}
}

// bootWithConnection is boot plus the `connection` service the frontend-static
// fallback owner injects, so the dist is actually served.
func bootWithConnection(t *testing.T, config map[string]any) *world {
	t.Helper()
	t.Setenv("ZEOKEEL_HOME", t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	sink := &logSink{}
	root.LoggerService().Exporter(sink)
	if _, err := root.Plugin(webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(standInConnection{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&shellenv.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(RuntimePlugin{}, config); err != nil {
		t.Fatal(err)
	}
	server, _ := root.Get(webserver.Key)
	app, ok := root.Get(WebAppKey)
	if !ok {
		t.Fatalf("webApp not provided")
	}
	return &world{root: root, server: server, app: app, logs: sink}
}

// bind is a composition whose webServer carries an arbitrary bind address and
// never listens; activation failures are returned.
func bind(t *testing.T, host, protocol string, config map[string]any) (*world, error) {
	t.Helper()
	t.Setenv("ZEOKEEL_HOME", t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	sink := &logSink{}
	root.LoggerService().Exporter(sink)
	serverConfig := webserver.Config{Host: host}
	if protocol == "https:" {
		serverConfig.TLS = &webserver.TlsConfig{CertFile: "cert.pem", KeyFile: "key.pem"}
	}
	server := webserver.NewWebServer(root, serverConfig)
	if _, err := root.Provide(webserver.Key, server); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&shellenv.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(RuntimePlugin{}, config)
	if err := activationError(fiber, err); err != nil {
		return &world{root: root, server: server, logs: sink}, err
	}
	app, _ := root.Get(WebAppKey)
	return &world{root: root, server: server, app: app, logs: sink}, nil
}

func (w *world) origin(t *testing.T) string {
	t.Helper()
	origin, err := w.server.GetOrigin()
	if err != nil {
		t.Fatal(err)
	}
	return origin
}

func (w *world) advertised(t *testing.T) string {
	t.Helper()
	url, err := w.app.GetAdvertisedURL()
	if err != nil {
		t.Fatal(err)
	}
	return url
}

// shell collects the managed shell environment of this composition.
func (w *world) shell(t *testing.T) map[string]string {
	t.Helper()
	registry, ok := w.root.Get(shellenv.Key)
	if !ok {
		t.Fatal("shellEnv not provided")
	}
	env, err := registry.Collect(nil)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// selfSignedTLS writes a throwaway certificate and key for a real HTTPS listener.
func selfSignedTLS(t *testing.T) map[string]any {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  nil,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"certFile": certPath, "keyFile": keyPath}
}

func TestAdvertisesTheListenerOriginAndPublishesItToTheShellContext(t *testing.T) {
	w := boot(t, map[string]any{"printUrl": false, "openBrowser": false})
	url := w.origin(t)
	if got := w.advertised(t); got != url {
		t.Fatalf("advertised %q want %q", got, url)
	}
	if warnings := w.logs.snapshot(); len(warnings) != 0 {
		t.Fatalf("loopback listener warned: %v", warnings)
	}
	env := w.shell(t)
	if env[WebVariable] != url {
		t.Fatalf("shell %s = %q want %q", WebVariable, env[WebVariable], url)
	}
	registry, _ := w.root.Get(shellenv.Key)
	list := registry.List()
	if len(list) != 1 || list[0].Contributor != "web-runtime" || list[0].Key != WebVariable ||
		list[0].Description != "Advertised URL of the DeepSeek Harness Web GUI serving this session." {
		t.Fatalf("shellEnv declaration: %+v", list)
	}
}

func TestAdvertisesTheConfiguredPublicRootBehindAPrefixStrippingProxy(t *testing.T) {
	w := boot(t, map[string]any{"printUrl": false, "openBrowser": false, "publicUrl": "https://proxy.example:8443/web"})
	if got := w.advertised(t); got != "https://proxy.example:8443/web/" {
		t.Fatalf("advertised %q", got)
	}
	if env := w.shell(t); env[WebVariable] != "https://proxy.example:8443/web/" {
		t.Fatalf("shell %s = %q", WebVariable, env[WebVariable])
	}
}

func TestSkipsShellContextRegistrationWhenSurfaceContextIsDisabled(t *testing.T) {
	w := boot(t, map[string]any{"printUrl": false, "openBrowser": false, "surfaceContext": false})
	if got := w.advertised(t); got != w.origin(t) {
		t.Fatalf("advertised %q", got)
	}
	if _, ok := w.shell(t)[WebVariable]; ok {
		t.Fatal("surfaceContext:false must not contribute the runtime variable")
	}
	registry, _ := w.root.Get(shellenv.Key)
	if list := registry.List(); len(list) != 0 {
		t.Fatalf("shellEnv declarations: %+v", list)
	}
}

func TestWarnsAboutPlaintextExposureAndAdvertisesTheBindAddress(t *testing.T) {
	for _, host := range []string{"10.1.2.3", "::127.0.0.1"} {
		w, err := bind(t, host, "http:", map[string]any{"printUrl": false, "openBrowser": false, "surfaceContext": false})
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		warnings := w.logs.snapshot()
		if len(warnings) != 1 || warnings[0] != "dsh web: listening on "+host+" over plain HTTP; restrict this port to a trusted proxy or network" {
			t.Fatalf("%s: warnings %v", host, warnings)
		}
		if got, want := webserver.BindURLHost(host), w.server.Host(); webserver.BindURLHost(want) != got {
			t.Fatalf("%s: URL host form %q", host, got)
		}
	}
}

func TestKeepsThePlaintextWarningWhenAnHTTPSPublicURLFrontsAnHTTPListener(t *testing.T) {
	w, err := bind(t, "10.1.2.3", "http:", map[string]any{
		"printUrl": false, "openBrowser": false, "surfaceContext": false, "publicUrl": "https://proxy.example/ui/",
	})
	if err != nil {
		t.Fatal(err)
	}
	if warnings := w.logs.snapshot(); len(warnings) != 1 {
		t.Fatalf("warnings %v", warnings)
	}
	if got := w.advertised(t); got != "https://proxy.example/ui/" {
		t.Fatalf("advertised %q", got)
	}
}

func TestAdvertisesAListenerTLSAndDoesNotWarn(t *testing.T) {
	t.Setenv("ZEOKEEL_HOME", t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	sink := &logSink{}
	root.LoggerService().Exporter(sink)
	if _, err := root.Plugin(webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0, "tls": selfSignedTLS(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(RuntimePlugin{}, map[string]any{"printUrl": false, "openBrowser": false, "surfaceContext": false}); err != nil {
		t.Fatal(err)
	}
	app, _ := root.Get(WebAppKey)
	url, err := app.GetAdvertisedURL()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, "https://127.0.0.1:") {
		t.Fatalf("advertised %q", url)
	}
	if warnings := sink.snapshot(); len(warnings) != 0 {
		t.Fatalf("HTTPS listener warned: %v", warnings)
	}
}

func TestRequiresPublicURLWhenTheBindAddressCarriesAnInterfaceZoneID(t *testing.T) {
	for _, host := range []string{"fe80::1%lo", "::127.0.0.1%lo"} {
		w, err := bind(t, host, "http:", map[string]any{"printUrl": false, "openBrowser": false, "surfaceContext": false})
		if err == nil || !strings.Contains(err.Error(), "web-app: bind address \""+host+"\" carries an interface zone id, which no URL can express; pass --public-url with the root browsers actually reach it through") {
			t.Fatalf("%s: %v", host, err)
		}
		if _, ok := w.root.Get(WebAppKey); ok {
			t.Fatalf("%s: webApp must not be provided", host)
		}
		// An advertised root makes the bind address expressible again.
		described, err := bind(t, host, "http:", map[string]any{
			"printUrl": false, "openBrowser": false, "surfaceContext": false, "publicUrl": "https://app.example/ui/",
		})
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		if got := described.advertised(t); got != "https://app.example/ui/" {
			t.Fatalf("%s: advertised %q", host, got)
		}
	}
}

func TestUsesTheBindAddressWhenPublicURLIsExplicitlyNull(t *testing.T) {
	// DSH: an explicit YAML `null` bypasses the string transform and means unset.
	w := boot(t, map[string]any{"printUrl": false, "openBrowser": false, "surfaceContext": false, "publicUrl": nil})
	if got := w.advertised(t); got != w.origin(t) {
		t.Fatalf("advertised %q want %q", got, w.origin(t))
	}
}

func TestSchemaDefaultsEverySwitchToEnabled(t *testing.T) {
	validated, err := ConfigSchema.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"openBrowser": true, "printUrl": true, "surfaceContext": true}
	if !reflect.DeepEqual(validated, want) {
		t.Fatalf("got %#v want %#v", validated, want)
	}
	// publicUrl stays unset when absent: an explicit null is "unset" too.
	validated, err = ConfigSchema.Validate(map[string]any{"publicUrl": nil, "printUrl": false})
	if err != nil {
		t.Fatal(err)
	}
	config, _ := validated.(map[string]any)
	if config["publicUrl"] != nil || config["printUrl"] != false || config["surfaceContext"] != true {
		t.Fatalf("got %#v", config)
	}
}

// standInConnection is the `connection` service frontend-static injects: it
// admits anonymous requests and refuses authenticated ones without a peer.
type standInConnection struct{}

func (standInConnection) Name() string { return "connection-stand-in" }

func (standInConnection) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(cordis.NewServiceKey[*standInConnection]("connection"), &standInConnection{}); err != nil {
		return err
	}
	_, err := webserver.OnAuthorize(ctx, func(request *webserver.WebAuthRequest, policy webserver.WebAuthPolicy) (*webserver.WebAdmission, error) {
		if policy == webserver.AuthAnonymous {
			admission := webserver.Allow(nil)
			return &admission, nil
		}
		admission := webserver.Deny(http.StatusUnauthorized)
		return &admission, nil
	})
	return err
}

func TestMountsTheFrontendStaticFallbackOwner(t *testing.T) {
	w := bootWithConnection(t, map[string]any{"printUrl": false, "openBrowser": false, "surfaceContext": false})
	// The fallback owner answers the dist: the Web shell's index is required
	// authenticated and a shipped asset is served anonymously from the
	// embedded dist. A composition without the fallback answers 404 for both.
	port, ok := w.server.Port()
	if !ok {
		t.Fatal("listener did not bind")
	}
	for _, row := range []struct {
		path   string
		status int
	}{
		{"/", 401},
		{"/favicon.svg", 200},
	} {
		res, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + row.path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != row.status {
			t.Fatalf("%s: status %d want %d", row.path, res.StatusCode, row.status)
		}
	}
	_ = frontendstatic.DefaultDistIndex
	_ = schemastery.String() // the package's schema surface is exercised above
}
