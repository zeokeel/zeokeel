// Package atomicwrite is the Go port of DSH packages/util/atomic-write
// (@deepseek-ai/dsh-atomic-write): atomic file replacement and cross-process
// writer coordination.
//
// The on-disk protocol is byte-for-byte DSH's, so ZeoKeel and DSH processes
// sharing one home interoperate: the temp sibling is
// `<file>.<12 hex>.tmp` created exclusively with the caller's mode and
// renamed over the target (no fsync, exactly like DSH); the writer lock is a
// `<file>.lock` sibling holding `<pid>\n`, taken over through a
// `<file>.lock.takeover-<16 hex of sha256(record)>` claim when the recorded
// holder has exited. It is a plain library and registers no Loader row.
package atomicwrite

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-atomic-write"
