// Port of DSH packages/experimental/cua/src/access.ts.
//
// Browser controls for the provider's application decisions and native
// permission work.

package cua

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
)

// CuaAccessServiceName is the Remote service (`ctx.cuaAccess`).
const CuaAccessServiceName = "cuaAccess"

// PermissionParameters builds native permission parameters for the selected
// action ("requestPermission" or "openPermissionSettings"), system
// privilege and Client language.
type PermissionParameters func(method string, permission CuaSystemPermission, locale string) map[string]any

var (
	permissionProcess    = zObject("path", zOptional(zStr()), "name", zOptional(zStr()))
	macPermissionProcess = permissionProcess.Extend("pid", zNum().Int().Positive())
	systemPermissions    = zDiscriminatedUnion("platform", zObject(
		"platform", zLit("darwin"), "accessibility", zBool(), "screenRecording", zBool(),
		"helper", macPermissionProcess, "parent", macPermissionProcess,
		"launchApplication", zOptional(zObject("name", zStr().Min(1), "path", zStr().Min(1), "icon", zOptional(ApplicationIcon))),
	), zObject(
		"platform", zLit("windows"), "sessionLocked", zNullable(zBool()), "captureAvailable", zBool(),
		"elevated", zBool(), "helper", permissionProcess,
	))
	openedResult = zObject("opened", zLit(true))
)

// control is serialized native permission dispatch.
type control func(method string, params map[string]any) (json.RawMessage, error)

// PtcConfiguration is `ptcConfiguration`'s result.
type PtcConfiguration struct {
	Persistent bool `json:"persistent"`
	Writable   bool `json:"writable"`
}

// CuaAccess is the browser controls for provider-owned native permission
// and application decisions (`ctx.cuaAccess`).
type CuaAccess struct {
	ctx                  cordis.Context
	policy               *ApplicationAccess
	control              control
	permissionParameters PermissionParameters
}

// CuaAccessKey resolves the service.
var CuaAccessKey = cordis.NewServiceKey[*CuaAccess](CuaAccessServiceName)

// PtcConfiguration reads PTC execution state separately from native
// permission checks.
func (c *CuaAccess) PtcConfiguration() PtcConfiguration {
	runtime, _ := cordis.Get(c.ctx, ptcruntime.Key)
	out := PtcConfiguration{Persistent: runtime != nil && runtime.RetainsState()}
	if editor, ok := cordis.Get(c.ctx, configeditor.Key); ok && editor != nil {
		for _, entry := range editor.Entries() {
			if entry.Options().ID() == "ptc-runtime" {
				out.Writable = true
			}
		}
	}
	return out
}

// EnablePersistentPtc persists in-memory PTC execution through the existing
// profile editor and Loader lifecycle; already-persistent runtimes are left
// intact.
func (c *CuaAccess) EnablePersistentPtc() error {
	if c.PtcConfiguration().Persistent {
		return nil
	}
	editor, _ := cordis.Get(c.ctx, configeditor.Key)
	if editor != nil {
		for _, entry := range editor.Entries() {
			if entry.Options().ID() != "ptc-runtime" {
				continue
			}
			var format ptcruntime.PtcProgramFormat
			if runtime, ok := cordis.Get(c.ctx, ptcruntime.Key); ok && runtime != nil {
				format = runtime.ProgramFormat()
			}
			persistent := ptcruntimenode.ResolvePersistentExecution(format)
			return editor.Edit(entry, func(current, _ map[string]any) map[string]any {
				next := make(map[string]any, len(current)+3)
				for k, v := range current {
					next[k] = v
				}
				next["executionMode"] = persistent.ExecutionMode
				next["scriptPersistence"] = persistent.ScriptPersistence
				next["replScoped"] = persistent.ReplScoped
				return next
			})
		}
	}
	return errors.New("PTC runtime has no editable profile entry")
}

// Applications reads current saved decisions without waiting for native
// discovery, system checks, or icons.
func (c *CuaAccess) Applications() (CuaApplicationState, error) { return c.policy.Status() }

// SystemStatus inspects system privileges independently of application
// decisions and icons.
func (c *CuaAccess) SystemStatus() (any, error) {
	raw, err := c.control("permissionStatus", map[string]any{})
	if err != nil {
		return nil, err
	}
	return zParseJSON(systemPermissions, raw)
}

// ApplicationIcons loads presentation icons separately from application
// decisions, keyed by saved icon target or executable path.
func (c *CuaAccess) ApplicationIcons() (any, error) {
	state, err := c.policy.Status()
	if err != nil {
		return nil, err
	}
	paths := []any{}
	for _, app := range append(append([]CuaApplicationGrant{}, state.AllowedApps...), state.BlockedApps...) {
		path := app.IconPath
		if path == "" {
			path = app.ExecutablePath
		}
		if path != "" && !slices.Contains(paths, any(path)) {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return &jsonObject{}, nil
	}
	raw, err := c.control("applicationIcons", map[string]any{"paths": paths})
	if err != nil {
		return nil, err
	}
	return zParseJSON(zRecord(zStr(), ApplicationIcon), raw)
}

// RequestPermission requests the selected system privilege through the
// native provider; requesting does not establish consent.
func (c *CuaAccess) RequestPermission(permission CuaSystemPermission, locale string) (any, error) {
	raw, err := c.control("requestPermission", c.permissionParameters("requestPermission", permission, locale))
	if err != nil {
		return nil, err
	}
	return zParseJSON(systemPermissions, raw)
}

// OpenSettings opens the privacy pane selected by the user.
func (c *CuaAccess) OpenSettings(permission CuaSystemPermission, locale string) error {
	raw, err := c.control("openPermissionSettings", c.permissionParameters("openPermissionSettings", permission, locale))
	if err != nil {
		return err
	}
	_, err = zParseJSON(openedResult, raw)
	return err
}

// Revoke removes saved and session access and joins affected operations.
func (c *CuaAccess) Revoke(id CuaApplicationId) error { return c.policy.Revoke(id) }

// RetryApproval clears this application's refusals across sessions so each
// session may ask for access again.
func (c *CuaAccess) RetryApproval(id CuaApplicationId) error { return c.policy.RetryApproval(id) }

type noRemoteArgs struct{}

type permissionArgs struct {
	Permission CuaSystemPermission `remote:"permission"`
	Locale     string              `remote:"locale"`
}

type applicationArgs struct {
	ID CuaApplicationId `remote:"id"`
}

// remoteValue adapts an ordered zod output to the gateway's JSON encoding.
func remoteValue(value any, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return json.RawMessage(stringifyJS(value)), nil
}

// RemoteMethods returns the `cuaAccess` Remote methods (DSH `@Remote`
// members, in declaration order).

// accessOptions is the native transport and profile persistence.
type accessOptions struct {
	store                *CuaPermissionStore
	native               NativeClientConfig
	createChannel        NativeChannelFactory
	permissionParameters PermissionParameters
}

// cuaAccessInstall is the executor-private capabilities: consent selection,
// guarded dispatch, and task cleanup.
type cuaAccessInstall struct {
	*ApplicationAccess
	dispose func()
}

// installCuaAccess installs human-facing controls while keeping executor
// capabilities private to the provider.
func installCuaAccess(ctx cordis.Context, options accessOptions) (*cuaAccessInstall, error) {
	policy, err := NewApplicationAccess(ctx, options.store)
	if err != nil {
		return nil, err
	}
	lifetime := newController()
	var mu sync.Mutex
	var client *NativeClient
	control := func(method string, params map[string]any) (json.RawMessage, error) {
		if err := throwIfAborted(lifetime.ctx); err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		if err := throwIfAborted(lifetime.ctx); err != nil {
			return nil, err
		}
		if client != nil && client.Disposed() {
			previous := client
			client = nil
			if err := previous.Dispose(); err != nil {
				return nil, err
			}
		}
		if err := throwIfAborted(lifetime.ctx); err != nil {
			return nil, err
		}
		if client == nil || client.Disposed() {
			created, err := NewNativeClient(ctx, options.native, options.createChannel, nil)
			if err != nil {
				return nil, err
			}
			client = created
		}
		return client.Request(lifetime.ctx, method, params, "")
	}
	var once sync.Once
	dispose := func() {
		once.Do(func() {
			lifetime.abort(nil)
			policy.Dispose()
			mu.Lock()
			current := client
			mu.Unlock()
			if current != nil {
				if err := current.Dispose(); err != nil {
					ctx.Logger().Warn("cua-access helper cleanup failed: "+errorString(err), nil)
				}
			}
		})
	}
	if _, err := ctx.EffectLabeled("cua-access.dispose", func() cordis.Effect {
		return cordis.Effect{func() { dispose() }}
	}); err != nil {
		return nil, err
	}
	service := &CuaAccess{ctx: ctx, policy: policy, control: control, permissionParameters: options.permissionParameters}
	if _, err := ctx.Provide(CuaAccessKey, service); err != nil {
		return nil, err
	}
	if _, err := gateway.Register(ctx, cuaAccessMethods...); err != nil {
		return nil, err
	}
	return &cuaAccessInstall{ApplicationAccess: policy, dispose: dispose}, nil
}

// cuaAccessOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func cuaAccessOf(inv *gateway.Invocation) *CuaAccess {
	return gateway.MustReceiver[*CuaAccess](inv)
}

// service is the option every `cuaAccess` method carries: the Cordis key
// checked (and resolved) at call time.
var service = gateway.WithService(CuaAccessServiceName)

// cuaAccessMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var cuaAccessMethods = []gateway.Method{
	gateway.Unary(CuaAccessServiceName, "ptcConfiguration", func(inv *gateway.Invocation, _ noRemoteArgs) (PtcConfiguration, error) {
		return cuaAccessOf(inv).PtcConfiguration(), nil
	}, service),
	gateway.Unary(CuaAccessServiceName, "enablePersistentPtc", func(inv *gateway.Invocation, _ noRemoteArgs) (gateway.Void, error) {
		return gateway.Void{}, cuaAccessOf(inv).EnablePersistentPtc()
	}, service),
	gateway.Unary(CuaAccessServiceName, "applications", func(inv *gateway.Invocation, _ noRemoteArgs) (CuaApplicationState, error) {
		return cuaAccessOf(inv).Applications()
	}, service),
	gateway.Unary(CuaAccessServiceName, "systemStatus", func(inv *gateway.Invocation, _ noRemoteArgs) (any, error) {
		return remoteValue(cuaAccessOf(inv).SystemStatus())
	}, service),
	gateway.Unary(CuaAccessServiceName, "applicationIcons", func(inv *gateway.Invocation, _ noRemoteArgs) (any, error) {
		return remoteValue(cuaAccessOf(inv).ApplicationIcons())
	}, service),
	gateway.Unary(CuaAccessServiceName, "requestPermission", func(inv *gateway.Invocation, args permissionArgs) (any, error) {
		return remoteValue(cuaAccessOf(inv).RequestPermission(args.Permission, args.Locale))
	}, service),
	gateway.Unary(CuaAccessServiceName, "openSettings", func(inv *gateway.Invocation, args permissionArgs) (gateway.Void, error) {
		return gateway.Void{}, cuaAccessOf(inv).OpenSettings(args.Permission, args.Locale)
	}, service),
	gateway.Unary(CuaAccessServiceName, "revoke", func(inv *gateway.Invocation, args applicationArgs) (gateway.Void, error) {
		return gateway.Void{}, cuaAccessOf(inv).Revoke(args.ID)
	}, service),
	gateway.Unary(CuaAccessServiceName, "retryApproval", func(inv *gateway.Invocation, args applicationArgs) (gateway.Void, error) {
		return gateway.Void{}, cuaAccessOf(inv).RetryApproval(args.ID)
	}, service),
}

func init() { gateway.Declare(PackageName, cuaAccessMethods...) }
