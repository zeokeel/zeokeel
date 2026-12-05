// Package cmdline is the Go port of DSH packages/boot/cmdline
// (@deepseek-ai/dsh-cmdline): the immutable command line a launcher hands to
// the app it boots (`cmdlineArgs`), the bounded exit request (`appExit`), the
// successful-startup signal (`appReady`), and the helpers an app plugin uses
// to parse its own flag family and to bind a stdio app's lifetime to stdin.
// Library package: it registers no Loader row.
package cmdline

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/dsh-cmdline"
