// Port of DSH packages/api/workspace-controller/src/directory-picker.ts.
//
// Host directory-picking Remote owner: capability gating, cancellation, and
// the stable wire failure vocabulary over the `ctx.directoryPicker` seam.

package workspacecontroller

import (
	"context"
	"errors"
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	directorypicker "github.com/zeokeel/zeokeel/packages/host/directory-picker"
)

// DirectoryPickerServiceName is the service name (`ctx.directoryPickerController`).
const DirectoryPickerServiceName = "directoryPickerController"

// DirectoryPickerNamespace is the Remote namespace.
const DirectoryPickerNamespace = "directoryPicker"

// DirectoryPickerKey resolves the controller.
var DirectoryPickerKey = cordis.NewServiceKey[*DirectoryPickerController](DirectoryPickerServiceName)

// DirectoryPickerPlugin is DSH `ctx.plugin(DirectoryPickerController)`: it
// stays pending until a picking backend is composed.
type DirectoryPickerPlugin struct{}

// Name implements cordis.Plugin.
func (DirectoryPickerPlugin) Name() string { return "DirectoryPickerController" }

// Inject is DSH `static inject = ['directoryPicker']`.
func (DirectoryPickerPlugin) Inject() []string { return []string{directorypicker.ServiceName} }

type noArgs struct{}

type listArgs struct {
	Path *string `remote:"path,optional"`
}

type createDirectoryArgs struct {
	Path string `remote:"path"`
	Name string `remote:"name"`
}

// Activate implements cordis.Plugin.
func (DirectoryPickerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	controller := &DirectoryPickerController{ctx: ctx}
	if _, err := ctx.Provide(DirectoryPickerKey, controller); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, pickerMethods...)
	return err
}

// DirectoryPickerController is the Host service backing the
// `directoryPicker` Remote namespace.
type DirectoryPickerController struct {
	ctx cordis.Context
}

// Pick opens the host's OS chooser; nil when the operator cancels.
func (c *DirectoryPickerController) Pick(signal context.Context) (*string, error) {
	capability, err := c.requireCapability(directorypicker.KindNative, "pick")
	if err != nil {
		return nil, err
	}
	native, ok := capability.(directorypicker.NativeCapability)
	if !ok {
		return nil, unavailable(directorypicker.KindNative, "pick", capability.Kind())
	}
	picked, err := native.Pick(signal)
	if err != nil {
		return nil, cancellableFailure(err, signal, "directory picker was aborted", "directory picker failed")
	}
	return picked, nil
}

// List lists one directory level; a nil path lists the home directory.
func (c *DirectoryPickerController) List(signal context.Context, path *string) (directorypicker.DirectoryListing, error) {
	capability, err := c.requireCapability(directorypicker.KindBrowse, "list")
	if err != nil {
		return directorypicker.DirectoryListing{}, err
	}
	browse, ok := capability.(directorypicker.BrowseCapability)
	if !ok {
		return directorypicker.DirectoryListing{}, unavailable(directorypicker.KindBrowse, "list", capability.Kind())
	}
	listing, err := browse.List(signal, path)
	if err != nil {
		return directorypicker.DirectoryListing{}, cancellableFailure(err, signal, "directory listing was aborted", "")
	}
	return listing, nil
}

// CreateDirectory creates one child directory under an existing parent.
func (c *DirectoryPickerController) CreateDirectory(path, name string) (string, error) {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", gateway.NewRemoteError(codeBadRequest, "invalid payload for host.createDirectory", map[string]any{
			"issues": []map[string]any{{
				"code":    "custom",
				"path":    []any{},
				"message": "host.createDirectory requires a single non-blank path segment name",
			}},
		})
	}
	capability, err := c.requireCapability(directorypicker.KindBrowse, "createDirectory")
	if err != nil {
		return "", err
	}
	browse, ok := capability.(directorypicker.BrowseCapability)
	if !ok {
		return "", unavailable(directorypicker.KindBrowse, "createDirectory", capability.Kind())
	}
	created, err := browse.CreateDirectory(path, name)
	if err != nil {
		return "", browseFailure(err)
	}
	return created, nil
}

func (c *DirectoryPickerController) requireCapability(kind, method string) (directorypicker.Capability, error) {
	picker, err := c.ctx.Require(directorypicker.Key)
	if err != nil {
		return nil, err
	}
	capability := picker.Capability()
	if capability.Kind() != kind {
		return nil, unavailable(kind, method, capability.Kind())
	}
	return capability, nil
}

func unavailable(kind, method, served string) error {
	return gateway.NewRemoteError(CodePickerUnavailable,
		fmt.Sprintf("directoryPicker.%s needs the %s capability; the composed picker serves \"%s\"", method, kind, served),
		map[string]any{"capability": served})
}

// browseFailureCodes projects the seam's closed codes onto the wire codes.
var browseFailureCodes = map[directorypicker.DirectoryPickerErrorCode]string{
	directorypicker.CodeDirectoryUnreadable:   CodePickerUnreadable,
	directorypicker.CodeDirectoryExists:       CodePickerExists,
	directorypicker.CodeDirectoryCreateFailed: CodePickerCreateFailed,
}

func browseFailure(err error) error {
	var picker *directorypicker.DirectoryPickerError
	if errors.As(err, &picker) {
		remote := gateway.NewRemoteError(browseFailureCodes[picker.Code], picker.Message, map[string]any{"path": picker.Path})
		remote.Cause = err
		return remote
	}
	remote := gateway.NewRemoteError(gateway.CodeInternal, err.Error(), map[string]any{})
	remote.Cause = err
	return remote
}

func cancellableFailure(err error, signal context.Context, cancelled, failed string) error {
	if signal != nil && signal.Err() != nil {
		remote := gateway.NewRemoteError(gateway.CodeCancelled, cancelled, map[string]any{})
		remote.Cause = err
		return remote
	}
	if failed == "" {
		return browseFailure(err)
	}
	remote := gateway.NewRemoteError(gateway.CodeInternal, failed+": "+err.Error(), map[string]any{})
	remote.Cause = err
	return remote
}

// pickerOf resolves the service owning one invocation of this
// package. The Gateway already refused the call when the service is absent.
func pickerOf(inv *gateway.Invocation) *DirectoryPickerController {
	return gateway.MustReceiver[*DirectoryPickerController](inv)
}

// service is the option every method here carries: the Cordis key checked
// (and resolved) at call time.
var pickerService = gateway.WithService(DirectoryPickerServiceName)

// Methods is this package's static Remote surface, declared at package
// load (see packages/api/gateway/static.go).
var pickerMethods = []gateway.Method{
	gateway.Unary(DirectoryPickerNamespace, "pick", func(inv *gateway.Invocation, _ noArgs) (*string, error) {
		return pickerOf(inv).Pick(inv.Signal)
	}, pickerService, gateway.WithCancellation()),
	gateway.Unary(DirectoryPickerNamespace, "list", func(inv *gateway.Invocation, a listArgs) (directorypicker.DirectoryListing, error) {
		return pickerOf(inv).List(inv.Signal, a.Path)
	}, pickerService, gateway.WithCancellation()),
	gateway.Unary(DirectoryPickerNamespace, "createDirectory", func(inv *gateway.Invocation, a createDirectoryArgs) (string, error) {
		return pickerOf(inv).CreateDirectory(a.Path, a.Name)
	}, pickerService),
}

func init() { gateway.Declare(PackageName, pickerMethods...) }
