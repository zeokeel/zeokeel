// Port of DSH packages/experimental/cua-bundle/cordis.patch.yml (and the empty
// src/index.ts).
//
// The host reads the bundle patch verbatim from the embedded bundle files
// (frontend dist/bundles/@deepseek-ai/dsh-cua-bundle/cordis.patch.yml, see
// packages/boot/app-boot PARITY). The same YAML is embedded here so the
// composition can be mounted and tested, and Rows keeps the insert list as data.

package cuabundle

import _ "embed"

// Patch is the bundle's cordis.patch.yml, byte-identical to the published
// package (pinned by TestPatchMatchesThePublishedPackage).
//
//go:embed cordis.patch.yml
var Patch string

// Row is one patch row: its Loader id, the package name that resolves to an
// implementation, and the platform gate of its `disabled` expression.
type Row struct {
	// ID is the patch row id.
	ID string
	// Name is the Loader row name.
	Name string
	// Platform is the Node `process.platform` the row is enabled on; empty
	// means enabled everywhere.
	Platform string
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "cua-provider-registry", Name: "@deepseek-ai/dsh-computer-use"},
	{ID: "cua-macos", Name: "@deepseek-ai/dsh-cua-macos", Platform: "darwin"},
	{ID: "cua-windows", Name: "@deepseek-ai/dsh-cua-windows", Platform: "win32"},
	{ID: "ui-cua", Name: "@deepseek-ai/dsh-cua"},
}
