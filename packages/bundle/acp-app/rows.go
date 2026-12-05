// Port of DSH packages/bundle/acp-app/cordis.patch.yml.
//
// The bundle's substance is its patch: the ordered rows it inserts over the
// empty profile root. DSH's profile composer reads that YAML from the installed
// package; Go keeps the same rows as data so a composition can be mounted and
// tested, and so a missing row implementation is visible (HANDOFF D2).

package acpapp

// Row is one patch row: its Loader id and the package (or subpath entry) name
// that resolves to an implementation.
type Row struct {
	// ID is the patch row id later bundle layers and profiles address.
	ID string
	// Name is the Loader row name (a package name or a subpath entry).
	Name string
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "acp-app-startup", Name: "@deepseek-ai/dsh-acp-app"},
	{ID: "acp", Name: "@deepseek-ai/dsh-acp"},
}
