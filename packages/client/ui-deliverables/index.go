// Port of DSH packages/client/ui-deliverables/src/index.ts: the plugin
// declaration and the single call that registers native opens for declared
// files.

package uideliverables

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/api/workspace-files"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/deliverables/workspace-changes"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// Name is the stable Cordis plugin name (the DSH package's short name).
const Name = "ui-deliverables"

// Inject is DSH `inject`: the services required for change summaries and
// authenticated native opens.
var Inject = []string{
	connection.ServiceName,
	sessionquery.ServiceName,
	sessioncontroller.ServiceName,
	workspacefiles.ServiceName,
	dshfs.ServiceName,
	sandboxpolicy.ServiceName,
	workspacechanges.ServiceName,
}

// Plugin is the `@deepseek-ai/dsh-client-ui-deliverables` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (Plugin) Inject() []string { return Inject }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error { return Apply(ctx) }

// Apply registers native opens for declared files (DSH `apply`).
func Apply(ctx cordis.Context) error { return RegisterPresentOpen(ctx) }
