// Package nativecommand is the Go port of DSH packages/util/native-command
// (@deepseek-ai/dsh-native-command): host-native command and path-opening
// utilities with shell-free execution, cancellation, desktop detection, and
// WSL handoff.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row. Platform names are Node's `process.platform`
// values (`darwin`, `win32`, `linux`, …) so injected facts read as in DSH.
package nativecommand

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-native-command"
