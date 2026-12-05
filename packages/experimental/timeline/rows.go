// Port of DSH packages/experimental/timeline/cordis.patch.yml.
//
// Timeline is its own optional bundle: the published patch inserts exactly one
// row over the profile root (`timeline-experimental`). The rows are data here
// so the composition tests can mount them through the production Loader and so
// a missing implementation is visible (HANDOFF D2).

package timeline

// Row is one patch row: its Loader id and the package name that resolves to an
// implementation.
type Row struct {
	// ID is the patch row id profiles and overlays address.
	ID string
	// Name is the Loader row name.
	Name string
}

// Patch is the published cordis.patch.yml verbatim; the composition test parses
// it so the row table and the shipped patch cannot drift.
const Patch = `- insert:
    - id: timeline-experimental
      name: '@deepseek-ai/dsh-timeline'
`

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "timeline-experimental", Name: PackageName},
}
