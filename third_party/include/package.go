// Package include is the Go port of DSH vendor/include
// (@deepseek-ai/cordis-plugin-include): Include's YAML dialect, patch
// composition, and the file-backed loader tree plugin (read path only).
package include

import "github.com/zeokeel/zeokeel/internal/registry"

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/cordis-plugin-include"

func init() {
	registry.Register(PackageName, New)
}
