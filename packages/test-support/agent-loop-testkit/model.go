// Port of DSH packages/test-support/agent-loop-testkit/src/model.ts.
//
// Model placeholder for consumer tests that do not read or change model
// selection.

package agentlooptestkit

import coreagent "github.com/zeokeel/zeokeel/packages/core/agent"

// errUnsupportedModel is the DSH unsupported-Model message.
var errUnsupportedModel = "this test Agent does not support model selection"

// unsupportedModel is a fail-fast Model placeholder.
type unsupportedModel struct{}

// UnsupportedModel creates an unsupported Model placeholder for structural
// Agent stubs; both operations panic at the first unexpected dependency with
// DSH's message.
func UnsupportedModel() coreagent.Model { return unsupportedModel{} }

// Current implements coreagent.Model.
func (unsupportedModel) Current() *coreagent.ModelSelection { panic(errUnsupportedModel) }

// Select implements coreagent.Model.
func (unsupportedModel) Select(coreagent.ModelSelection) error { panic(errUnsupportedModel) }
