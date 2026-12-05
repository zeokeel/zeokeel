// Package launchenvironment is the Go port of DSH
// packages/util/launch-environment (@deepseek-ai/dsh-launch-environment): the
// immutable launch-time environment snapshot that records which layer
// supplied each value. It is a plain library (DSH exports no plugin) and
// registers no Loader row; the launcher provides the snapshot under
// LaunchEnvironmentKey.
package launchenvironment

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-launch-environment"
