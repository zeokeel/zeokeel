// Port of DSH packages/lsp/lsp-stdio/src/host.ts.
//
// Filesystem-seam source access for the generic stdio LSP provider.

package lspstdio

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
)

// HostWorkspace is a canonical workspace in the filesystem/subprocess
// execution world.
type HostWorkspace struct {
	// Target is the stable filesystem identity used for provider pooling.
	Target fs.FsTarget
	// CanonicalPath is the canonical absolute path accepted as a subprocess cwd.
	CanonicalPath string
	// FileURL is the canonical file URI sent during LSP initialization.
	FileURL string
}

// HostSource is a validated source and the exact URI sent to the server.
type HostSource struct {
	// FileURL is the canonical file URI in the execution world's platform syntax.
	FileURL string
	// Text is the current complete UTF-8 text.
	Text string
}

// CanonicalizeWorkspace resolves and validates one workspace through `ctx.fs`.
// It fails with FsError carrying the provider's code when resolution or stat
// fails, `FS_NOT_FOUND` when the workspace is missing, or `FS_NOT_DIRECTORY`
// when it is not a directory.
func CanonicalizeWorkspace(signal context.Context, fileSystem fs.FileSystem, workspaceRoot string) (HostWorkspace, error) {
	if err := throwIfAborted(signal); err != nil {
		return HostWorkspace{}, err
	}
	target, err := fileSystem.Resolve(orBackground(signal), workspaceRoot, fs.ResolveOptions{})
	if err != nil {
		if abort := throwIfAborted(signal); abort != nil {
			return HostWorkspace{}, abort
		}
		return HostWorkspace{}, rethrowWithFsContext(err, fmt.Sprintf("workspace root \"%s\" cannot be resolved", workspaceRoot))
	}
	if err := throwIfAborted(signal); err != nil {
		return HostWorkspace{}, err
	}
	info, err := fileSystem.Stat(orBackground(signal), target)
	if err != nil {
		if abort := throwIfAborted(signal); abort != nil {
			return HostWorkspace{}, abort
		}
		return HostWorkspace{}, err
	}
	if err := throwIfAborted(signal); err != nil {
		return HostWorkspace{}, err
	}
	if info == nil {
		return HostWorkspace{}, fs.NewFsError(fmt.Sprintf("workspace root \"%s\" does not exist", workspaceRoot), "FS_NOT_FOUND", nil)
	}
	if info.Type != "directory" {
		return HostWorkspace{}, fs.NewFsError(fmt.Sprintf("workspace root \"%s\" is not a directory", workspaceRoot), "FS_NOT_DIRECTORY", nil)
	}
	return HostWorkspace{
		Target:        target,
		CanonicalPath: fileSystem.ProcessPath(target),
		FileURL:       fileSystem.FileURL(target),
	}, nil
}

// ReadHostSource resolves, contains, and reads one byte-bounded query source
// through `ctx.fs`. This layer owns the LSP-specific complete-document cap
// while the filesystem provider owns streaming, regular-file checks, and
// UTF-8 validation. It fails with FsError (provider code, or `FS_TOO_LARGE`
// past maxDocumentBytes) or LspError `LSP_FILE_OUTSIDE_WORKSPACE`.
func ReadHostSource(signal context.Context, fileSystem fs.FileSystem, filePath string, workspace HostWorkspace, maxDocumentBytes int) (HostSource, error) {
	if err := throwIfAborted(signal); err != nil {
		return HostSource{}, err
	}
	target, err := fileSystem.Resolve(orBackground(signal), filePath, fs.ResolveOptions{Cwd: workspace.CanonicalPath})
	if err != nil {
		if abort := throwIfAborted(signal); abort != nil {
			return HostSource{}, abort
		}
		return HostSource{}, rethrowWithFsContext(err, fmt.Sprintf("source \"%s\" cannot be resolved", filePath))
	}
	if err := throwIfAborted(signal); err != nil {
		return HostSource{}, err
	}
	if !fileSystem.Contains(workspace.Target, target) {
		return HostSource{}, lsp.NewLspError(fmt.Sprintf("source \"%s\" resolves outside the workspace", filePath), "LSP_FILE_OUTSIDE_WORKSPACE", nil)
	}
	var chunks strings.Builder
	bytes := 0
	readErr := func() error {
		// XXX(lsp-source-replacement): Revisit stable-handle identity only if a real query observes
		// replacement between canonical containment and the provider opening this stream.
		stream, err := fileSystem.StreamText(orBackground(signal), target)
		if err != nil {
			return err
		}
		for chunk, err := range stream {
			if err != nil {
				return err
			}
			if abort := throwIfAborted(signal); abort != nil {
				return abort
			}
			bytes += len(chunk)
			if bytes > maxDocumentBytes {
				break
			}
			chunks.WriteString(chunk)
		}
		return nil
	}()
	if readErr != nil {
		if abort := throwIfAborted(signal); abort != nil {
			return HostSource{}, abort
		}
		return HostSource{}, rethrowWithFsContext(readErr, fmt.Sprintf("source \"%s\" could not be read", filePath))
	}
	if bytes > maxDocumentBytes {
		return HostSource{}, fs.NewFsError(
			fmt.Sprintf("source \"%s\" exceeds the %d-byte limit; reading stopped after %d bytes", filePath, maxDocumentBytes, bytes),
			"FS_TOO_LARGE", nil)
	}
	if err := throwIfAborted(signal); err != nil {
		return HostSource{}, err
	}
	return HostSource{FileURL: fileSystem.FileURL(target), Text: chunks.String()}, nil
}

// rethrowWithFsContext prefixes a filesystem provider failure with the LSP
// operand while keeping its FsError code; any other failure is a provider
// defect and propagates unchanged.
func rethrowWithFsContext(err error, context string) error {
	var fsErr *fs.FsError
	if !errors.As(err, &fsErr) || error(fsErr) != err {
		return err
	}
	return fs.NewFsError(context+": "+fsErr.Message, fsErr.Code, err)
}

// orBackground maps an absent signal to a never-cancelled context.
func orBackground(signal context.Context) context.Context {
	if signal == nil {
		return context.Background()
	}
	return signal
}
