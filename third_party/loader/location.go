// Port of the source-position half of vendor/loader/src/config/{utils,entry,group}.ts
// (@deepseek-ai/cordis-plugin-loader): `relocate`, `Entry.getLocation`,
// `Entry.getOuterStack`, `Entry.traceValidation` and `EntryGroup.getOuterStack`.
//
// Positions come from the tree that hosts an entry: `EntryTree.GetLocation` is a
// hook that a file-backed tree (Include) fills in, and the in-memory tree leaves
// nil (DSH `EntryTree.getLocation` returns undefined). The loader never reads a
// file itself.
package loader

import (
	"errors"
	"fmt"
	"strings"
)

// IssueError is implemented by schema validation errors that keep the path of
// every rejected value (schemastery's ValidationError). The loader needs the
// paths to point each issue at the file position that writes it. The pair is
// returned as two slices so the producer needs no shared type.
type IssueError interface {
	error
	// FieldIssues returns each rejected value's message and path, in order.
	FieldIssues() (messages []string, paths [][]any)
}

// ErrorNamer is implemented by errors whose diagnostic name differs from their
// Go type name (DSH reads `error.name`).
type ErrorNamer interface {
	ErrorName() string
}

// RelocatedError is an error whose message lists located issues and whose
// frames point at the config sources, as DSH's `relocate` rewrites one in place.
// Unwrap keeps the original error reachable for `errors.As`.
type RelocatedError struct {
	cause   error
	message string
	frames  []string
}

func (e *RelocatedError) Error() string { return e.message }

// Unwrap returns the error the message was rewritten from.
func (e *RelocatedError) Unwrap() error { return e.cause }

// Frames are the `at <id> (file:line:column)` lines of the owning entries,
// outermost last (DSH's stack frames after the message line).
func (e *RelocatedError) Frames() []string { return append([]string(nil), e.frames...) }

// Stack renders DSH's `error.stack`: the name and message line, then the frames.
func (e *RelocatedError) Stack() string {
	name := "Error"
	if namer, ok := e.cause.(ErrorNamer); ok {
		name = namer.ErrorName()
	}
	return strings.Join(append([]string{name + ": " + e.message}, e.frames...), "\n")
}

// Relocate replaces an error's message and frames so it points at the config
// source instead of the loader internals (DSH `relocate`). A nil error stays nil.
func Relocate(err error, message string, frames []string) error {
	if err == nil {
		return nil
	}
	return &RelocatedError{cause: err, message: message, frames: append([]string(nil), frames...)}
}

// GetLocation is where a value of this entry's options is written. path is
// relative to the entry options; empty is the entry itself (DSH
// `Entry.getLocation`). Nil when the tree has no source file, or when the value
// was changed at runtime and is not written anywhere yet.
func (e *Entry) GetLocation(path []any) *SourceLocation {
	parent := e.Parent()
	if parent == nil {
		return nil
	}
	return parent.Tree.GetLocation(e.LocalID(), path)
}

// GetOuterStack is the frames from this entry out through its owning entries,
// each with its source position when known (DSH `Entry.getOuterStack`).
func (e *Entry) GetOuterStack() []string {
	parent := e.Parent()
	if parent == nil {
		return nil
	}
	return parent.GetOuterStack(e.LocalID())
}

// GetOuterStack is the frames for the tree-local entry id of this group,
// followed by those of the owning entries (DSH `EntryGroup.getOuterStack`).
func (g *EntryGroup) GetOuterStack(id string) []string {
	var frames []string
	if location := g.Tree.GetLocation(id, nil); location != nil {
		frames = append(frames, fmt.Sprintf("    at %s (%s)", id, FormatLocation(*location)))
	}
	if g.owner != nil {
		frames = append(frames, g.owner.GetOuterStack()...)
	}
	return frames
}

// TreeLocation resolves a tree-local entry value to the source position that
// writes it; nil for trees without a source file.
type TreeLocation func(id string, path []any) *SourceLocation

// GetLocation is where a value of the tree-local entry id is written (DSH
// `EntryTree.getLocation`). A tree that reads no file leaves it nil.
func (t *EntryTree) GetLocation(id string, path []any) *SourceLocation {
	t.loader.mu.Lock()
	fn := t.locationFn
	t.loader.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn(id, path)
}

// SetLocation installs the tree's source-position resolver (Include does this
// when it takes over the tree). Nil removes it.
func (t *EntryTree) SetLocation(fn TreeLocation) {
	t.loader.mu.Lock()
	t.locationFn = fn
	t.loader.mu.Unlock()
}

// TraceValidation rewrites a config validation error so that each issue names
// the source position that writes it (DSH `Entry.traceValidation`). An entry
// outside any source has nothing to point to, so its error stays as is.
func (e *Entry) TraceValidation(err error) error {
	frames := e.GetOuterStack()
	// an entry outside any source has nothing to point to
	if len(frames) == 0 {
		return err
	}
	issues := ValidationIssues(err)
	if len(issues) == 0 {
		return err
	}
	locate := func(path []any) *SourceLocation {
		return e.GetLocation(append([]any{"config"}, path...))
	}
	return Relocate(err, FormatIssues("invalid config", issues, locate), frames)
}

// ValidationIssues lists the rejected values of a schema validation error, or
// nil when err carries no per-value paths.
func ValidationIssues(err error) []Issue {
	var issueErr IssueError
	if !errors.As(err, &issueErr) {
		return nil
	}
	messages, paths := issueErr.FieldIssues()
	if len(messages) != len(paths) {
		return nil
	}
	issues := make([]Issue, len(messages))
	for i := range messages {
		issues[i] = Issue{Message: messages[i], Path: paths[i]}
	}
	return issues
}

// rejectOptions relocates an invalid-entry-options error at the entry's source
// position (DSH `EntryGroup._reject` after it unregistered the entry).
func (g *EntryGroup) rejectOptions(id string, err error, issues []Issue) error {
	if id == "" {
		return err
	}
	frames := g.GetOuterStack(id)
	if len(frames) == 0 {
		return err
	}
	locate := func(path []any) *SourceLocation { return g.Tree.GetLocation(id, path) }
	return Relocate(err, FormatIssues("invalid entry options", issues, locate), frames)
}
