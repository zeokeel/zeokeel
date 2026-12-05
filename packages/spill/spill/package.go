// Package spill is the Go port of DSH packages/spill/spill
// (@deepseek-ai/dsh-spill): the Service Definition of the `spillStore`
// storage seam. It has no Loader row: DSH loads a SpillStore subclass
// (e.g. @deepseek-ai/dsh-spill-local) as the service.
package spill

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-spill"
