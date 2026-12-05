// Port of vendor/group/src/index.ts (@deepseek-ai/cordis-plugin-group):
// `export default Group` re-exported from the loader.
package group

import (
	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// Group is the nested plugin group (loader.Group).
type Group = loader.Group

// New is the registry factory for Group.
func New() cordis.Plugin { return loader.NewGroup() }
