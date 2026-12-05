// Port of DSH packages/spill/spill/tests/service.spec.ts.

package spill

import (
	"context"
	"encoding/json"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type memoryStore struct{ saved []SaveTextSpill }

func (m *memoryStore) SaveText(_ context.Context, input SaveTextSpill) (SpillRef, error) {
	m.saved = append(m.saved, input)
	return SpillRef{Locator: SpillLocator("mem://" + input.SuggestedName), Bytes: len(input.Content), RetrievalHint: "hint"}, nil
}

func TestServiceRegistersAndRejectsDuplicates(t *testing.T) {
	ctx := cordis.Root()
	defer func() { _ = ctx.DisposeAll() }()
	store := &memoryStore{}
	if _, err := ctx.Provide(Key, SpillStore(store)); err != nil {
		t.Fatal(err)
	}
	got, ok := ctx.Get(Key)
	if !ok {
		t.Fatal("spillStore missing")
	}
	ref, err := got.SaveText(context.Background(), SaveTextSpill{
		Owner:         SpillOwner{SessionID: "s"},
		Source:        SpillSource{Kind: SourceTool, ToolName: "web_fetch", CallID: "c", Label: "result"},
		SuggestedName: "web_fetch.txt", Content: "héllo",
	})
	if err != nil || ref.Bytes != 6 || ref.Locator != "mem://web_fetch.txt" {
		t.Fatal(ref, err)
	}
	if _, err := ctx.Provide(Key, SpillStore(&memoryStore{})); err == nil {
		t.Fatal("second spillStore accepted")
	}
}

func TestSourceWireShape(t *testing.T) {
	data, _ := json.Marshal(SpillSource{Kind: SourceSessionReference, SessionID: "s1", Label: "ref"})
	if string(data) != `{"kind":"session-reference","sessionId":"s1","label":"ref"}` {
		t.Fatal(string(data))
	}
}
