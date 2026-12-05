// Package group is the Go port of DSH vendor/group
// (@deepseek-ai/cordis-plugin-group): a nested loader entry group whose config
// is a child entry list. The implementation lives in the loader package.
package group

import "github.com/zeokeel/zeokeel/internal/registry"

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/cordis-plugin-group"

func init() {
	registry.Register(PackageName, New)
}
