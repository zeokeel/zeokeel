// Shared test helpers for packages/web/tool-web.

package toolweb

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	web "github.com/zeokeel/zeokeel/packages/web/web"
)

// webFetchBody builds a seam fetch body of one kind.
func webFetchBody(kind, content string) web.WebFetchBody {
	return web.WebFetchBody{Kind: kind, Content: content}
}

// mustMarshal encodes one value for a tool call's arguments.
func mustMarshal(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// stubModel is an agent.Model whose current selection the test controls.
type stubModel struct{ selection *agent.ModelSelection }

// Current implements agent.Model.
func (m stubModel) Current() *agent.ModelSelection { return m.selection }

// Select implements agent.Model.
func (stubModel) Select(agent.ModelSelection) error { return nil }

// stubSearchProvider is a Web search backend the tests control. Its ready hook
// answers readiness per chat route.
type stubSearchProvider struct {
	id        string
	available bool
	ready     func(provider string) (bool, error)
	search    func(request web.WebSearchRequest, signal context.Context) (web.WebSearchResult, error)
	asked     []string
}

// ID implements web.WebSearchProvider.
func (p *stubSearchProvider) ID() string { return p.id }

// Available implements web.WebSearchProvider.
func (p *stubSearchProvider) Available() bool { return p.available }

// Search implements web.WebSearchProvider.
func (p *stubSearchProvider) Search(ctx context.Context, request web.WebSearchRequest) (web.WebSearchResult, error) {
	return p.search(request, ctx)
}

// Ready implements web.Readier.
func (p *stubSearchProvider) Ready(_ context.Context, provider string) (bool, error) {
	p.asked = append(p.asked, provider)
	if p.ready == nil {
		return true, nil
	}
	return p.ready(provider)
}

// stubFetchProvider is a Web fetch backend the tests control.
type stubFetchProvider struct {
	id        string
	available bool
	ready     func(provider string) (bool, error)
	fetch     func(request web.WebFetchRequest, signal context.Context) (web.WebFetchResult, error)
	asked     []string
	seen      *web.WebFetchRequest
}

// ID implements web.WebFetchProvider.
func (p *stubFetchProvider) ID() string { return p.id }

// Available implements web.WebFetchProvider.
func (p *stubFetchProvider) Available() bool { return p.available }

// Fetch implements web.WebFetchProvider.
func (p *stubFetchProvider) Fetch(ctx context.Context, request web.WebFetchRequest) (web.WebFetchResult, error) {
	seen := request
	p.seen = &seen
	return p.fetch(request, ctx)
}

// Ready implements web.Readier.
func (p *stubFetchProvider) Ready(_ context.Context, provider string) (bool, error) {
	p.asked = append(p.asked, provider)
	if p.ready == nil {
		return true, nil
	}
	return p.ready(provider)
}

// toolResult builds a completed tool result with one text block and optional
// opaque presentation meta.
func toolResult(t *testing.T, meta any, text string, isError bool) tools.ToolResult {
	t.Helper()
	result := tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock(text)}, IsError: isError}
	if meta != nil {
		result.Meta = mustMarshal(t, meta)
	}
	return result
}
