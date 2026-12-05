// Port of DSH packages/test-support/agent-loop-testkit/package.json.
//
// Prerequisite mounting, production AgentLoop drivers, and structural Agent
// stubs for agent-loop tests. This is test support, not a product plugin: it
// is imported from other packages' `_test.go` files and is never registered
// as a Loader row (it has no `src/index.ts` plugin export in DSH either).
package agentlooptestkit

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-loop-testkit"
