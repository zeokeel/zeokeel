// Package uipluginmanager is the Go port of the Host half of DSH
// packages/client/ui-plugin-manager (@deepseek-ai/dsh-client-ui-plugin-manager):
// the `pluginRegistryProbe` service comparing public npm registry responses
// for the plugin installation dialog. The browser half (src/client/**) ships
// as the embedded DSH build.
package uipluginmanager

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/dsh-client-ui-plugin-manager"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
