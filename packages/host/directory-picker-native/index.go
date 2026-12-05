// Port of DSH packages/host/directory-picker-native/src/index.ts.
//
// Native backend of the directory-picker seam: registers
// `ctx.directoryPicker` with the `native` capability, opening one native OS
// chooser on the host display per pick (macOS a scripted AppKit panel that
// installs the standard Edit menu before opening NSOpenPanel, Linux Zenity
// with a KDialog fallback, Windows the modern IFileOpenDialog on a dedicated
// OS thread). Only viable when the operator sits at the host's screen.

package directorypickernative

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	directorypicker "github.com/zeokeel/zeokeel/packages/host/directory-picker"
)

// NativeDirectoryPicker is the `ctx.directoryPicker` native implementation
// (stable capability object per service life).
type NativeDirectoryPicker struct{ capability nativeCapability }

// Capability returns the stable `native` capability object.
func (p *NativeDirectoryPicker) Capability() directorypicker.Capability { return &p.capability }

type nativeCapability struct{}

var _ directorypicker.NativeCapability = (*nativeCapability)(nil)

func (*nativeCapability) Kind() string { return directorypicker.KindNative }

func (*nativeCapability) Pick(ctx context.Context) (*string, error) {
	return PickNativeDirectory(ctx, DirectoryPickerInternals{})
}

// Plugin is the Cordis plugin (DSH default export NativeDirectoryPicker).
type Plugin struct{}

// Name is the plugin display name.
func (Plugin) Name() string { return "NativeDirectoryPicker" }

// Activate provides ctx.directoryPicker.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return directorypicker.Provide(ctx, &NativeDirectoryPicker{})
}
