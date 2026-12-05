// Port of DSH packages/core/agent-loop/src/constants.ts.
//
// Shared agent-loop scheduler defaults.

package agentloop

import "github.com/zeokeel/zeokeel/packages/core/tools"

// DefaultMaxParallelToolCalls is the default maximum of in-flight
// parallel-safe calls per agent step, shared with tool batches that set no
// limit (DSH re-export of `@deepseek-ai/dsh-tools/pipeline`).
const DefaultMaxParallelToolCalls = tools.DefaultMaxParallelToolCalls
