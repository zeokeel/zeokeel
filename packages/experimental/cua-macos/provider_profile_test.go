// Ports of the permission-profile cases of DSH
// packages/experimental/cua-macos/tests/provider-lifecycle.spec.ts.
//
// DSH `permissionProfile` loads the provider from a bundle patch through the
// profile Loader, with config-editor, storage, storage-json, storage-domain,
// settings, timer and HMR. Go mounts the provider row directly with the same
// config on a context that carries the profile, the production storage
// composition and HMR (with its loader and timer); the profile patch file is
// what both cases keep unchanged.

package cuamacos

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	"github.com/zeokeel/zeokeel/packages/boot/hmr"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

type readyNow struct{}

func (readyNow) OnReady(listener func()) func() { listener(); return func() {} }

type profileFixture struct {
	*providerFixture
	profile *appboot.ProfileContext
	access  *cua.CuaAccess
	hmr     *hmr.Hmr
}

// permissionProfile is DSH `permissionProfile(allowedApps)`.
func permissionProfile(t *testing.T, allowedApps []any) *profileFixture {
	t.Helper()
	f := setupProvider(t, nil)
	mustDo(t, f.provider.Dispose())
	home, err := filepath.EvalSymlinks(t.TempDir())
	mustDo(t, err)
	dir := filepath.Join(home, "profile")
	mustDo(t, os.MkdirAll(dir, 0o755))
	profile := &appboot.ProfileContext{Name: "test", StartedBundles: []string{"permission-fixture-bundle"}, Dir: dir,
		PatchPath: filepath.Join(dir, "cordis.patch.yml"), InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home,
		OverlayPaths: []string{}}
	mustDo(t, os.WriteFile(profile.InstallAnchor, []byte("{\"name\":\"test-installation\"}\n"), 0o644))
	mustDo(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	mustDo(t, os.WriteFile(profile.PatchPath, []byte("[]\n"), 0o644))
	_, err = f.ctx.Provide(appboot.ProfileContextKey, profile)
	mustDo(t, err)
	_, err = f.ctx.Provide(cmdline.AppReadyKey, cmdline.AppReady(readyNow{}))
	mustDo(t, err)
	_, err = f.ctx.Provide(loader.ServiceKey, loader.New(f.ctx, loader.Options{BaseDir: home}))
	mustDo(t, err)
	mountPlugin(t, f.ctx, storage.Plugin{}, nil)
	mountPlugin(t, f.ctx, storagejson.Plugin{}, map[string]any{"root": filepath.Join(home, "storages")})
	mountPlugin(t, f.ctx, storagedomain.Plugin{}, map[string]any{"backend": "json"})
	config := lifecycleConfig(filepath.Join(t.TempDir(), "fixture-helper"))
	config["allowedApps"] = allowedApps
	provider, err := f.ctx.Plugin(&Plugin{}, config)
	if err != nil || provider.State() != cordis.Active {
		t.Fatalf("provider: %v %v", err, provider.Error())
	}
	f.provider = provider
	f.handle = f.createAgent("native-profile", nil, home)
	f.agent = f.handle.Agent
	f.native.setFallback(statusAnswer)
	access, ok := cordis.Get(f.ctx, cua.CuaAccessKey)
	if !ok {
		t.Fatal("cuaAccess missing")
	}
	if state, err := access.Applications(); err != nil || !state.PersistentAvailable {
		t.Fatalf("applications: %+v %v", state, err)
	}
	mountPlugin(t, f.ctx, timer.Plugin{}, nil)
	mountPlugin(t, f.ctx, &hmr.Plugin{}, map[string]any{"root": []any{}, "ignored": []any{}, "debounce": 0})
	service, ok := cordis.Get(f.ctx, hmr.Key)
	if !ok {
		t.Fatal("hmr missing")
	}
	mustDo(t, service.RunExclusive(func() error { return nil }))
	return &profileFixture{providerFixture: f, profile: profile, access: access, hmr: service}
}

// statusAnswer is DSH's `applicationIcons` / permission-status fixture.
func statusAnswer(method string, _ map[string]any) (any, error) {
	if method == "applicationIcons" {
		return map[string]any{}, nil
	}
	return map[string]any{"platform": "darwin", "accessibility": true, "screenRecording": true,
		"helper": map[string]any{"pid": 2}, "parent": map[string]any{"pid": 1}}, nil
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	mustDo(t, err)
	return string(raw)
}

func TestStoresRevocationWithoutEnteringTheHMRConfigurationQueue(t *testing.T) {
	grant := map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture", "executablePath": "/fixture/app"}
	f := permissionProfile(t, []any{grant})
	before := readText(t, f.profile.PatchPath)
	acquired, release := make(chan struct{}), make(chan struct{})
	blocked := make(chan error, 1)
	go func() {
		blocked <- f.hmr.RunExclusive(func() error { close(acquired); <-release; return nil })
	}()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	<-acquired
	revoked := make(chan error, 1)
	go func() { revoked <- f.access.Revoke(cua.CuaApplicationId(grant["id"].(string))) }()
	select {
	case err := <-revoked:
		mustDo(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("revocation waited for the HMR configuration queue")
	}
	state, err := f.access.Applications()
	mustDo(t, err)
	if len(state.AllowedApps) != 0 {
		t.Fatalf("allowedApps: %+v", state.AllowedApps)
	}
	if after := readText(t, f.profile.PatchPath); after != before {
		t.Fatalf("profile patch changed: %q", after)
	}
	close(release)
	mustDo(t, <-blocked)
}

func TestStoresPersistableApplicationConsentSeparatelyFromConfiguration(t *testing.T) {
	for _, hasPath := range []bool{true, false} {
		t.Run(fmt.Sprintf("path present: %v", hasPath), func(t *testing.T) {
			f := permissionProfile(t, []any{})
			f.answerQuestions(func(context.Context) (userAnswer, error) { return accessAnswer("Always allow"), nil })
			authorization := map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture", "persistable": true}
			if hasPath {
				authorization["executablePath"] = "/fixture/app"
			}
			f.native.setFallback(func(string, map[string]any) (any, error) {
				return map[string]any{"appHandle": "signed-app", "running": true, "name": "Fixture", "authorization": authorization}, nil
			})
			if result := f.execute("getApp", map[string]any{"selector": "Fixture"}); result.IsError {
				t.Fatalf("select: %s", contentText(result))
			}
			id := authorization["id"].(string)
			if strings.Contains(readText(t, f.profile.PatchPath), id) {
				t.Fatal("the profile patch stores the consent")
			}
			storages := filepath.Join(f.profile.Home, "storages")
			entries, err := os.ReadDir(storages)
			mustDo(t, err)
			stored := ""
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "cua_permissions_") {
					stored = entry.Name()
					break
				}
			}
			if stored == "" || !strings.Contains(readText(t, filepath.Join(storages, stored)), id) {
				t.Fatalf("storages: %v", entries)
			}
			f.native.setFallback(statusAnswer)
			permission, err := f.access.Applications()
			mustDo(t, err)
			if len(permission.AllowedApps) != 1 {
				t.Fatalf("allowedApps: %+v", permission.AllowedApps)
			}
			mustDo(t, f.access.Revoke(permission.AllowedApps[0].ID))
			state, err := f.access.Applications()
			mustDo(t, err)
			if len(state.AllowedApps) != 0 {
				t.Fatalf("after revocation: %+v", state.AllowedApps)
			}
			mustDo(t, f.access.RetryApproval(permission.AllowedApps[0].ID))
		})
	}
}
