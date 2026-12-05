// Package brand is the Go port of DSH packages/util/brand
// (@deepseek-ai/dsh-brand): nominal primitive helpers.
//
// In Go a brand is simply a defined type (`type SessionId string`), which is
// already non-interchangeable at compile time and keeps the primitive's
// comparison and serialization behavior. This package keeps DSH's helper
// spellings so ported call sites read the same. It is a plain library and
// registers no Loader row.
package brand

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-brand"
