// Port of DSH packages/experimental/office-frame-forwarding-bundle/cordis.patch.yml.
//
// The bundle inserts frame forwarding as the row every consumer bundle
// shares, so concurrent consumers run one instance, then the Office preview.
// DSH's profile composer reads the YAML from the installed package (embedded
// under frontend/dist/bundles in ZeoKeel); Go keeps the same rows as data so
// the composition can be mounted and tested.

package officeframeforwardingbundle

// Row is one patch row: its Loader id and the package name that resolves to
// an implementation.
type Row struct {
	// ID is the patch row id later bundle layers and profiles address.
	ID string
	// Name is the Loader row name.
	Name string
}

// Rows are the patch's insert entries in declaration order; neither carries
// a config.
var Rows = []Row{
	{ID: "frame-forwarding", Name: "@deepseek-ai/dsh-frame-forwarding"},
	{ID: "office-preview", Name: "@deepseek-ai/dsh-client-ui-office-frame-forwarding"},
}
