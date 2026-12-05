// Package filereferencelocal is the Go port of DSH
// packages/context/file-reference-local (@deepseek-ai/dsh-file-reference-local):
// the local-filesystem `ctx.fileReferences` provider — a cancellable,
// per-agent fuzzy path index for `@file` completion.
package filereferencelocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-file-reference-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
