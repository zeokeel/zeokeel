// Port of DSH packages/experimental/terminal-bundle/cordis.patch.yml.
//
// The bundle's substance is its patch. The host reads the published YAML
// (embedded from the npm package, see frontend/embed.go) because the patch
// carries a `!!js` expression that must reach the Loader unchanged; Go keeps
// the same patch and its rows as data so the composition can be mounted and
// tested, and so a missing row implementation is visible (HANDOFF D2).

package terminalbundle

// Patch is the published cordis.patch.yml, byte for byte.
const Patch = `- insert:
    - id: optional-persistent-terminals
      name: cordis:group
      group: true
      isolate:
        terminals: true
      config:
        - id: optional-terminal-registry
          name: '@deepseek-ai/dsh-terminal'
        - id: optional-terminal-panel
          name: '@deepseek-ai/dsh-terminal-panel'
          config:
            preferredShells: !!js "process.platform === 'win32' ? ['pwsh', 'powershell'] : []"
        - id: optional-tool-terminal
          name: '@deepseek-ai/dsh-tool-terminal'
`

// Row is one patch row: its Loader id and the package name that resolves to
// an implementation.
type Row struct {
	// ID is the patch row id later bundle layers and profiles address.
	ID string
	// Name is the Loader row name.
	Name string
}

// Group is the inserted Host group row.
var Group = Row{ID: "optional-persistent-terminals", Name: "cordis:group"}

// IsolatedServices are the services the group isolates from its parent.
var IsolatedServices = []string{"terminals"}

// Rows are the group's member rows in declaration order.
var Rows = []Row{
	{ID: "optional-terminal-registry", Name: "@deepseek-ai/dsh-terminal"},
	{ID: "optional-terminal-panel", Name: "@deepseek-ai/dsh-terminal-panel"},
	{ID: "optional-tool-terminal", Name: "@deepseek-ai/dsh-tool-terminal"},
}
