// Package win32process is the Go port of DSH
// packages/subprocess/win32-process (@deepseek-ai/dsh-win32-process): shared
// low-level Win32 process, stdio, and Job Object primitives. DSH reaches
// Win32 through koffi FFI; Go calls golang.org/x/sys/windows directly, so the
// koffi pointer/slot helpers (allocPtrSlot, decodePtr, …) have no
// counterpart. The pure helpers (command-line quoting, environment blocks,
// CRT descriptor tables, errors) build on every platform; the process
// operations are Windows-only (process_windows.go).
//
// A library package: no Loader row.
package win32process

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-win32-process"
