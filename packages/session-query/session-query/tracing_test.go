// Port of DSH packages/session-query/session-query/tests/tracing.spec.ts
// (selected cases; see PARITY.md).

package sessionquery

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func cordisRoot(t *testing.T) cordis.Context {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

func record(id string, createdAt int64, parent string) SessionRecord {
	return SessionRecord{Header: session.SessionHeader{Version: 4, ID: session.SessionID(id), CreatedAt: createdAt, ParentSession: session.SessionID(parent)}, Persisted: true}
}

func ids(records []*SessionLineageNode) []string {
	out := []string{}
	for _, node := range records {
		out = append(out, string(node.Session.Header.ID))
	}
	return out
}

func TestLineageCompleteAncestryAndDeterministicDescendants(t *testing.T) {
	records := []SessionRecord{
		record("root", 1, ""), record("parent", 2, "root"), record("target", 3, "parent"),
		record("child-b", 5, "target"), record("child-a", 5, "target"), record("first", 4, "target"),
		record("grandchild", 6, "child-a"),
	}
	trace, err := traceSession(records, "target")
	if err != nil {
		t.Fatal(err)
	}
	if !trace.Complete || trace.Root.Header.ID != "root" || len(trace.Ancestors) != 2 || trace.Ancestors[0].Header.ID != "parent" {
		t.Fatal(trace)
	}
	if !reflect.DeepEqual(ids(trace.Descendants), []string{"first", "child-a", "child-b"}) || !reflect.DeepEqual(ids(trace.Descendants[1].Descendants), []string{"grandchild"}) {
		t.Fatal(ids(trace.Descendants))
	}
	root, _ := traceSession(records, "root")
	if !root.Complete || root.Root.Header.ID != "root" {
		t.Fatal(root)
	}
	partial, _ := traceSession([]SessionRecord{record("orphan", 1, "gone")}, "orphan")
	if partial.Complete || partial.UnresolvedParentID != "gone" || partial.Root != nil {
		t.Fatal(partial)
	}
	_, err = traceSession([]SessionRecord{record("a", 1, "b"), record("b", 1, "a")}, "a")
	mustCode(t, err, CodeInvalidLineage)
	_, err = traceSession(records, "missing")
	mustCode(t, err, CodeSessionNotFound)
}

func TestDeepDescendantsDoNotRecurse(t *testing.T) {
	records := []SessionRecord{record("n0", 0, "")}
	for i := 1; i < 20000; i++ {
		records = append(records, record("n"+itoa(i), int64(i), "n"+itoa(i-1)))
	}
	trace, err := traceSession(records, "n0")
	if err != nil {
		t.Fatal(err)
	}
	depth := 0
	for nodes := trace.Descendants; len(nodes) > 0; nodes = nodes[0].Descendants {
		depth++
	}
	if depth != 19999 {
		t.Fatal(depth)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	return out
}

func TestEventTraceReplacementAndSourceLinks(t *testing.T) {
	events := ev(t,
		userMessage(0, 1, "a"),
		userMessage(1, 2, "b"),
		`{"type":"user/message","seq":2,"time":3,"data":{"id":"u2","role":"user","content":[{"type":"text","text":"summary"}],"source":{"kind":"user"}},"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0,1]}`,
		`{"type":"user/message","seq":3,"time":4,"data":{"id":"u3","role":"user","content":[{"type":"text","text":"again"}],"source":{"kind":"user"}},"surfaceOp":{"op":"replace","startSeq":2,"endSeq":2},"sourceEventSeqs":[2]}`,
	)
	trace, err := traceEvent("s", events, 0)
	if err != nil {
		t.Fatal(err)
	}
	if *trace.ReplacedBy != 2 || !reflect.DeepEqual(trace.ReplacementChain, []session.SessionSeq{2, 3}) ||
		!reflect.DeepEqual(trace.DerivedEventSeqs, []session.SessionSeq{2}) || trace.Target.Surface != "shadowed" {
		t.Fatal(trace)
	}
	replacer, _ := traceEvent("s", events, 2)
	if !reflect.DeepEqual(replacer.ReplacedEventSeqs, []session.SessionSeq{0, 1}) || !reflect.DeepEqual(replacer.SourceEventSeqs, []session.SessionSeq{0, 1}) {
		t.Fatal(replacer)
	}
	_, err = traceEvent("s", events, 9)
	mustCode(t, err, CodeEventNotFound)
}

func TestTraceSessionThroughEngine(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.disk.put(header("parent", 1), nil, "r")
	child := header("child", 2)
	child.ParentSession = "parent"
	h.disk.put(child, nil, "r")
	trace, err := h.engine.TraceSession(nil, "child")
	if err != nil || !trace.Complete || trace.Root.Header.ID != "parent" {
		t.Fatal(trace, err)
	}
}
