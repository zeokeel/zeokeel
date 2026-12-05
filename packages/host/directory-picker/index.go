// Port of DSH packages/host/directory-picker/src/index.ts.
//
// Service Definition for the `ctx.directoryPicker` capability seam: how the
// web-GUI host lets an operator select a workspace directory. Backends differ
// in interaction shape, so the service exposes a discriminated capability: a
// `native` backend opens one OS chooser on the host's display, while a
// `browse` backend serves listing/creation primitives for an in-app browser.
// Consumers switch on Capability().Kind(); the documented default for an
// unknown kind is to hide the picking affordance rather than fail.

package directorypicker

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service name (`ctx.directoryPicker`).
const ServiceName = "directoryPicker"

// Key is the typed handle of the `directoryPicker` service. One
// implementation per context; providing a second fails (cordis' standard
// duplicate-service behavior).
var Key = cordis.NewServiceKey[DirectoryPicker](ServiceName)

// Capability kinds.
const (
	KindNative = "native"
	KindBrowse = "browse"
)

// Capability is the union of interaction shapes a backend can provide
// (DSH DirectoryPickerCapabilities[keyof …]); new backends add a type whose
// Kind is their key.
type Capability interface {
	Kind() string
}

// NativeCapability is the native interaction: one OS directory chooser on the
// host display.
type NativeCapability interface {
	Capability
	// Pick opens the chooser and waits for the operator. ctx is the
	// caller/connection lifetime; cancellation terminates the chooser. It
	// returns the chosen absolute path, or nil when the operator cancels.
	Pick(ctx context.Context) (*string, error)
}

// BrowseCapability is the browse interaction: listing/creation primitives an
// in-app browser drives one level at a time.
type BrowseCapability interface {
	Capability
	// List lists one directory level; a nil path lists the home directory.
	// ctx cancellation stops the scan and fails with the context cause.
	// Fails with a *DirectoryPickerError `directory-unreadable` when the
	// target is not fully qualified or cannot be listed.
	List(ctx context.Context, path *string) (DirectoryListing, error)
	// CreateDirectory creates one child directory under an existing parent
	// and returns its absolute path. Fails with `directory-exists` for an
	// existing child, `directory-create-failed` otherwise.
	CreateDirectory(path, name string) (string, error)
}

// DirectoryPickerErrorCode is the closed failure vocabulary of the browse
// primitives (mirrored onto the wire by consumers).
type DirectoryPickerErrorCode string

// Error codes.
const (
	CodeDirectoryUnreadable   DirectoryPickerErrorCode = "directory-unreadable"
	CodeDirectoryExists       DirectoryPickerErrorCode = "directory-exists"
	CodeDirectoryCreateFailed DirectoryPickerErrorCode = "directory-create-failed"
	directoryPickerErrorName                           = "DirectoryPickerError"
)

// DirectoryPickerError is the typed failure thrown by browse primitives so
// consumers can map business codes without string matching.
type DirectoryPickerError struct {
	Code    DirectoryPickerErrorCode
	Path    string
	Message string
}

// NewDirectoryPickerError builds a DirectoryPickerError.
func NewDirectoryPickerError(code DirectoryPickerErrorCode, path, message string) *DirectoryPickerError {
	return &DirectoryPickerError{Code: code, Path: path, Message: message}
}

func (e *DirectoryPickerError) Error() string { return e.Message }

// ErrorName is the JS `name` ("DirectoryPickerError").
func (e *DirectoryPickerError) ErrorName() string { return directoryPickerErrorName }

// DirectoryPicker is the abstract directory-picking service. The capability
// object must be stable for the service lifetime: consumers may capture it
// across calls.
type DirectoryPicker interface {
	Capability() Capability
}

// Provide registers picker as ctx.directoryPicker (DSH: the abstract class
// constructor's `super(ctx, 'directoryPicker')`).
func Provide(ctx cordis.Context, picker DirectoryPicker) error {
	_, err := ctx.Provide(Key, picker)
	return err
}
