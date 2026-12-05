// Port of DSH packages/client/hmr/src/types.ts.
//
// Wire protocol of the `pluginEvents/follow` Remote stream. Each stream
// generation opens with one `baseline` frame holding the complete graph,
// including each row's synced configuration, followed by increments.

package hmr

import (
	"encoding/json"

	modules "github.com/zeokeel/zeokeel/packages/client/modules"
)

// Frame types (DSH PluginsEventFrame discriminants).
const (
	FrameBaseline = "baseline"
	FrameGraph    = "graph"
	FrameRebuilt  = "rebuilt"
)

// PluginsEventFrame is every frame of the stream: `baseline` and `graph`
// carry Graph; `rebuilt` carries ID and Rev.
type PluginsEventFrame struct {
	Type  string
	Graph modules.WebBootGraph
	ID    string
	Rev   string
}

// MarshalJSON emits the DSH wire shape (`{type, graph}` or `{type, id, rev}`).
func (f PluginsEventFrame) MarshalJSON() ([]byte, error) {
	if f.Type == FrameRebuilt {
		return json.Marshal(struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Rev  string `json:"rev"`
		}{f.Type, f.ID, f.Rev})
	}
	return json.Marshal(struct {
		Type  string               `json:"type"`
		Graph modules.WebBootGraph `json:"graph"`
	}{f.Type, f.Graph})
}
