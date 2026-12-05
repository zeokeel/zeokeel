// Package httpproxy is the Go port of DSH packages/util/http-proxy
// (@deepseek-ai/dsh-http-proxy): the process-wide outbound HTTP proxy policy.
// It resolves the policy from the launch environment and installs it as the
// process's default transport (DSH: undici's global dispatcher).
//
// It is a library, not a plugin: transport policy has one answer per process,
// so there is nothing for a composition to mount, swap, or scope. It registers
// no Loader row.
package httpproxy

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-http-proxy"
