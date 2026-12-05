// Port of DSH packages/fs/tool-fs-search/src/direct-call.ts.
//
// Shared top-level-call post-policy selection for search result spill.

package toolfssearch

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// acceptedDirectCallValue returns the accepted canonical value only when
// this tool's definition ran a direct successful top-level call and no
// downstream policy replaced either projection; nil when spill must defer.
func acceptedDirectCallValue(tool *tools.ToolDefinition, exec *tools.ToolExecution, result tools.ToolExecutionResult, decision tools.PostToolDecision) json.RawMessage {
	if decision.Kind != tools.DecisionAccept || decision.Content != nil || decision.HasValue ||
		exec.Parent != nil || exec.Name != tool.Name || result.IsError || exec.Definition != tool {
		return nil
	}
	return result.Value
}
