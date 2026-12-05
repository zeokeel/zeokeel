// Package appboot is the Go port of DSH packages/boot/app-boot
// (@deepseek-ai/dsh-app-boot): profile discovery and initialization, patch
// layer composition, and the Loader boot sequence with its startup audit.
//
// It is host glue, not a Loader row, so it registers nothing in
// internal/registry.
package appboot

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-app-boot"
