// Shared real-loop support for the lifetime and PTC cases: a scripted model
// adapter and the composition helper that mounts the Office provider, the real
// attachment store and this row into a caller's context.
//
// DSH's specs drive these cases through the agent-loop testkit's fixture model
// and a fake `officeKit`. The Go composition keeps the production loop, the
// production subagent runtime and the production Office provider; only the
// model adapter and the Kit CLI are scripted.

package tooldocument

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/document/office-kit"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// scriptedLoopAdapter is a scripted LLM adapter: each request consumes the next
// scripted step, every model declares text and image input (a render requires
// image input), and an optional gate holds every request until it opens, so a
// case can act while a child Agent's turn is in flight.
type scriptedLoopAdapter struct {
	mu       sync.Mutex
	steps    [][]llm.StreamChunk
	gate     chan struct{}
	requests []*llm.GenerateOptions
}

// newScriptedLoopAdapter returns an adapter with the given steps.
func newScriptedLoopAdapter(steps ...[]llm.StreamChunk) *scriptedLoopAdapter {
	return &scriptedLoopAdapter{steps: steps}
}

// ResolveModel implements llm.LlmAdapter: every model accepts images.
func (*scriptedLoopAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	info.InputModalities = []llm.ModelModality{llm.ModalityText, llm.ModalityImage}
	return info, nil
}

// Stream implements llm.LlmAdapter.
func (a *scriptedLoopAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	var chunks []llm.StreamChunk
	if len(a.steps) > 0 {
		chunks, a.steps = a.steps[0], a.steps[1:]
	}
	gate := a.gate
	a.mu.Unlock()
	return iter.Seq2[llm.StreamChunk, error](func(yield func(llm.StreamChunk, error) bool) {
		if gate != nil {
			var done <-chan struct{}
			if options.Signal != nil {
				done = options.Signal.Done()
			}
			select {
			case <-gate:
			case <-done:
				return
			}
		}
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	})
}

// requestsSeen copies the recorded model requests.
func (a *scriptedLoopAdapter) requestsSeen() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.requests)
}

// registerFor mounts the adapter for provider `mock`.
func (a *scriptedLoopAdapter) registerFor(t *testing.T, ctx cordis.Context) {
	t.Helper()
	runtime, ok := ctx.Get(llm.Key)
	if !ok || runtime == nil {
		t.Fatal("no llm service")
	}
	if _, err := runtime.RegisterAdapter(ctx, []string{"mock"}, a); err != nil {
		t.Fatal(err)
	}
}

// mountOfficeServices mounts the Office provider, the real local attachment
// store and this row over `workspace`, with the scripted Kit CLI.
func mountOfficeServices(t *testing.T, ctx cordis.Context, workspace string) *attachmentlocal.LocalAttachmentStore {
	t.Helper()
	t.Setenv(officekit.KitCLIEnvironment, fakeKitCLI(t))
	store, err := attachmentlocal.NewLocalAttachmentStore(attachmentlocal.Config{DshHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, ctx, imageStore{store: store}, nil)
	mustPlugin(t, ctx, &officekit.Plugin{}, map[string]any{
		"outputDirectory": filepath.Join(workspace, "office-outputs"),
	})
	mustPlugin(t, ctx, &Plugin{}, nil)
	return store
}

// workspace creates the host directory a real-loop case works in.
func workspace(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// writeWorkspaceFile writes one file into the workspace.
func writeWorkspaceFile(t *testing.T, directory, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// imageBlocks lists the image blocks of one content list.
func imageBlocks(content []llm.ContentBlock) []llm.ContentBlock {
	images := []llm.ContentBlock{}
	for _, block := range content {
		if block.Type == llm.BlockImage {
			images = append(images, block)
		}
	}
	return images
}

// attachmentRefs lists the attachment identities one content list references.
func attachmentRefs(content []llm.ContentBlock) []string {
	refs := []string{}
	for _, block := range imageBlocks(content) {
		if block.Image != nil {
			refs = append(refs, string(block.Image.AttachmentID))
		}
	}
	return refs
}

// isAttachmentRef reports whether a content list references an attachment.
func isAttachmentRef(content []llm.ContentBlock, id string) bool {
	return slices.Contains(attachmentRefs(content), id)
}
