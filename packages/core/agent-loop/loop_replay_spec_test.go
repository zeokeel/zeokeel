// Port of DSH packages/core/agent-loop/tests/loop.spec.ts
// "replays a session log into an identical derived history": a seeded replay of
// a finished turn's log derives the same message history and keeps the event
// types of the inherited prefix, ending with the inherited seed marker.

package agentloop

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestReplaysASessionLogIntoAnIdenticalDerivedHistory(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "x"}, "")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "run")
	waitIdle(t, a)

	original := a.Session()
	messages, err := original.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := session.NewSession("replayed", original.Events(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	replayedMessages, err := replayed.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(messages, replayedMessages) {
		t.Fatalf("derived history differs:\n%+v\n%+v", messages, replayedMessages)
	}
	// The inherited prefix repeats the logged event types one by one.
	inherited := replayed.Events()
	if int(original.Seq()) > len(inherited) {
		t.Fatalf("replay holds %d events for %d logged", len(inherited), original.Seq())
	}
	if got, want := eventTypeSeq(inherited[:int(original.Seq())]), eventTypeSeq(original.Events()); !reflect.DeepEqual(got, want) {
		t.Fatalf("event types %v, want %v", got, want)
	}
	if last := replayed.Events()[len(inherited)-1]; last.Type != session.EventEndSeed {
		t.Fatalf("replay ends with %q, want the inherited seed marker", last.Type)
	}
}

// eventTypeSeq projects the event types of one log.
func eventTypeSeq(events []session.SessionEvent) []string {
	out := make([]string, len(events))
	for index, event := range events {
		out[index] = event.Type
	}
	return out
}
