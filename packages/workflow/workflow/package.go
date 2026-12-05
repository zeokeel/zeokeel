// Package workflow is the Go port of DSH packages/workflow/workflow
// (@deepseek-ai/dsh-workflow): the workflow capability seam — the
// `ctx.workflowEngine` Service Definition, the run vocabulary, and the
// observe-only `workflow/*` events. Engines (e.g. @deepseek-ai/dsh-workflow-ptc)
// implement it; the seam itself registers no Loader row.
package workflow

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-workflow"
