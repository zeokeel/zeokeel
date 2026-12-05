// Package jobs is the Go port of DSH packages/jobs/jobs
// (@deepseek-ai/dsh-jobs): the background-job Service Definition
// (`ctx.jobs`) — job ids, session-scoped access, lifecycle state, the per-job
// output ring, the event stream, and the `job` family of the Workspace
// registry's archive admission. The process-local registry lives in
// @deepseek-ai/dsh-jobs-local.
//
// The package is an abstract seam: DSH's default export throws when loaded
// directly, so no Loader row is registered here.
package jobs

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-jobs"
