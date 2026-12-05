// Package ptcruntime is the Go port of DSH packages/ptc-runtime/ptc-runtime
// (@deepseek-ai/dsh-ptc-runtime): the abstract PTC execution seam
// (`ctx.ptcRuntime`) that runs one model-written program against host async
// bindings. The package is a Service Definition only, so it registers no
// Loader row; backends (dsh-ptc-runtime-node) provide the service.
package ptcruntime

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-ptc-runtime"
