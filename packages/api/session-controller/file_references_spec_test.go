// Port of tests/file-references.host.spec.ts (one case): the adapter delegates
// the resolved Agent, the query text and the caller signal unchanged.

package sessioncontroller

import (
	"context"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/context/file-reference"
	"github.com/zeokeel/zeokeel/packages/core/agent"
)

// stubFileReferenceProvider records one `List` delegation.
type stubFileReferenceProvider struct {
	candidates []filereference.FileReferenceCandidate
	calls      int
	agent      agent.Agent
	query      string
	signal     context.Context
}

func (p *stubFileReferenceProvider) List(
	signal context.Context, target agent.Agent, query string,
) ([]filereference.FileReferenceCandidate, error) {
	p.calls++
	p.agent = target
	p.query = query
	p.signal = signal
	return p.candidates, nil
}

func TestFileReferencesDelegatesTheResolvedAgent(t *testing.T) {
	// file-references.host.spec.ts "delegates the resolved Agent, query, and
	// cancellation signal unchanged".
	provider := &stubFileReferenceProvider{
		candidates: []filereference.FileReferenceCandidate{{Path: "src", Kind: "directory"}},
	}
	adapter := &SessionFileReferences{provider: provider}
	target := &stateStubAgent{id: "target"}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()

	value, err := adapter.List(signal, target, "sr")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(value, provider.candidates) {
		t.Fatalf("candidates = %#v", value)
	}
	if provider.calls != 1 || provider.agent != agent.Agent(target) || provider.query != "sr" || provider.signal != signal {
		t.Fatalf("delegation = %+v", provider)
	}
}
