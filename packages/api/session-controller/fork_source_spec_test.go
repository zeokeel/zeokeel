// Port of tests/fork-source.host.spec.ts (5 cases): the Remote fork releases
// any child created during setup, publishes the identity the creation factory
// requested, waits for parent durability and keeps the selected cut, publishes
// nothing after a parent flush failure, and keeps cold read repairs in the
// child segment.
//
// The two DSH spies this file needs are Go seams (PARITY: nil = production
// default): `SessionCommandController.createAgent` for the creation factory,
// and `specPersistence.createHook` for the parent durability barrier.

package sessioncontroller

import (
	"context"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// forkLiveParent creates one live parent Session with a completed turn.
func forkLiveParent(t *testing.T, h *loopHost, id string) *session.Session {
	t.Helper()
	parent := h.createSession(t, id, &session.SessionHeaderMeta{Cwd: "/proj"})
	if _, err := parent.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Append("user/message", llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("parent history")},
		llm.MessageSource{Kind: llm.SourceUser},
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	h.registerAgent(t, parent, agent.StatusIdle)
	return parent
}

// TestForkReleasesChildStorageWhenCreationSetupFails ports
// "releases child storage when the creation setup fails": the child creation
// runs the injected setup, which fails; the fork reports gateway/internal,
// nothing is published, and the child's storage is left unlocked.
func TestForkReleasesChildStorageWhenCreationSetupFails(t *testing.T) {
	store := newSpecPersistence()
	h := newLoopHost(t, testImageLimits, store)
	parent := forkLiveParent(t, h, "source")
	failure := errors.New("child setup failed")
	var childID session.SessionID
	creates := 0
	h.controller.commands.createAgent = func(owner cordis.Context, options agent.CreateAgentOptions) (*agent.AgentHandle, error) {
		creates++
		childID = options.SessionID
		if options.ParentSource == nil || options.ParentSource.SessionID != parent.ID() ||
			options.ParentSource.EndSeq != session.SessionLogOffset(parent.Seq()) {
			t.Fatalf("parent source = %#v", options.ParentSource)
		}
		if len(options.Seed) != int(parent.Seq())+1 {
			t.Fatalf("seed length = %d, want %d", len(options.Seed), int(parent.Seq())+1)
		}
		last := options.Seed[len(options.Seed)-1]
		if last.Type != "session/end-seed" || last.Seq != session.SessionSeq(parent.Seq()) {
			t.Fatalf("seed tail = %s/%d", last.Type, last.Seq)
		}
		options.Setup = func(cordis.Context, agent.Agent) (agent.AgentSetupCommit, error) {
			return nil, failure
		}
		return h.agents.Create(owner, options)
	}
	_, err := h.controller.Fork(nil, SessionForkRequest{SessionID: parent.ID()})
	if err == nil {
		t.Fatal("fork succeeded, want a setup failure")
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" || !strings.Contains(remote.Message, failure.Error()) {
		t.Fatalf("fork error = %#v", err)
	}
	if creates != 1 {
		t.Fatalf("creations = %d, want 1", creates)
	}
	if agents := h.agents.List(); len(agents) != 1 || agents[0].ID() != parent.ID() {
		t.Fatalf("live agents = %#v", agents)
	}
	if childID == "" {
		t.Fatal("the creation factory never received an identity")
	}
	handle, err := store.Open(context.Background(), childID, sessionpersistence.AccessWrite)
	if err != nil {
		t.Fatalf("child storage stayed locked: %v", err)
	}
	_ = handle.Close()
}

// TestForkPublishesTheIdentityRequestedFromTheFactory ports "publishes the
// identity requested from the creation factory".
func TestForkPublishesTheIdentityRequestedFromTheFactory(t *testing.T) {
	store := newSpecPersistence()
	h := newLoopHost(t, testImageLimits, store)
	parent := forkLiveParent(t, h, "source")
	var requested session.SessionID
	creates := 0
	h.controller.commands.createAgent = func(owner cordis.Context, options agent.CreateAgentOptions) (*agent.AgentHandle, error) {
		creates++
		requested = options.SessionID
		return h.agents.Create(owner, options)
	}
	result, err := h.controller.Fork(nil, SessionForkRequest{SessionID: parent.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if result.SessionID != requested {
		t.Fatalf("published %q, created %q", result.SessionID, requested)
	}
	live, ok := h.agents.Get(result.SessionID)
	if !ok || live.ID() != result.SessionID {
		t.Fatalf("child agent = %#v", live)
	}
	if creates != 1 {
		t.Fatalf("creations = %d, want 1", creates)
	}
}

// TestForkWaitsForParentDurabilityAndKeepsTheSelectedCut ports "waits for
// parent durability and retains the selected cut while the parent continues":
// the child is not published or committed while the parent's storage is still
// draining, and later parent events stay out of the child.
func TestForkWaitsForParentDurabilityAndKeepsTheSelectedCut(t *testing.T) {
	store := newSpecPersistence()
	h := newLoopHost(t, testImageLimits, store)
	parent := forkLiveParent(t, h, "source")
	// The stored parent body mirrors the live one, as a durable source does.
	store.put(parent.Header(), parent.SnapshotEvents(0, session.SessionLogOffset(parent.Seq())))
	if _, err := parent.Append("session/title", map[string]any{
		"title": "selected title", "messageSeqs": []any{}, "source": map[string]any{"kind": "user"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	selected := parent.SnapshotEvents(0, session.SessionLogOffset(parent.Seq()))
	entered := make(chan struct{})
	release := make(chan struct{})
	store.createHook = func(
		ctx context.Context, header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions,
	) (sessionpersistence.SessionHandle, error) {
		close(entered)
		<-release
		return store.createStored(header, options)
	}
	forked := make(chan struct {
		value SessionForkValue
		err   error
	}, 1)
	go func() {
		value, err := h.controller.Fork(nil, SessionForkRequest{SessionID: parent.ID()})
		forked <- struct {
			value SessionForkValue
			err   error
		}{value, err}
	}()
	<-entered
	// The sharing backend drains the parent writer before the child row commits
	// or publishes.
	if agents := h.agents.List(); len(agents) != 1 || agents[0].ID() != parent.ID() {
		t.Fatalf("live agents while draining = %#v", agents)
	}
	if snapshots, err := store.List(context.Background()); err != nil || len(snapshots) != 1 {
		t.Fatalf("stored sessions while draining = %d, %v", len(snapshots), err)
	}
	if _, err := parent.Append("session/title", map[string]any{
		"title": "later title", "messageSeqs": []any{}, "source": map[string]any{"kind": "user"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	outcome := <-forked
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	child, ok := h.sessions.Get(outcome.value.SessionID)
	if !ok {
		t.Fatal("the fork did not publish its child Session")
	}
	childEvents := child.SnapshotEvents(0, session.SessionLogOffset(child.Seq()))
	if len(childEvents) != len(selected)+1 {
		t.Fatalf("child events = %d, want %d", len(childEvents), len(selected)+1)
	}
	for index, event := range selected {
		if childEvents[index].Type != event.Type || childEvents[index].Seq != event.Seq {
			t.Fatalf("child prefix %d = %s/%d, want %s/%d", index,
				childEvents[index].Type, childEvents[index].Seq, event.Type, event.Seq)
		}
	}
	tail := childEvents[len(childEvents)-1]
	if tail.Type != "session/end-seed" || tail.Seq != session.SessionSeq(len(selected)) {
		t.Fatalf("child seed tail = %s/%d", tail.Type, tail.Seq)
	}
	stored := store.stored(outcome.value.SessionID)
	if stored == nil {
		t.Fatal("the child row is not stored")
	}
	if len(stored.events) != len(childEvents) {
		t.Fatalf("stored child body = %d events, want %d", len(stored.events), len(childEvents))
	}
	if stored.inherited != session.SessionLogOffset(len(selected)) {
		t.Fatalf("child inherited = %d, want %d", stored.inherited, len(selected))
	}
}

// TestForkPublishesNoChildAfterAParentFlushFailure ports "does not publish a
// child after a parent flush failure and allows a later fork".
func TestForkPublishesNoChildAfterAParentFlushFailure(t *testing.T) {
	store := newSpecPersistence()
	h := newLoopHost(t, testImageLimits, store)
	parent := forkLiveParent(t, h, "source")
	store.put(parent.Header(), parent.SnapshotEvents(0, session.SessionLogOffset(parent.Seq())))
	if _, err := parent.Append("session/title", map[string]any{
		"title": "unflushed title", "messageSeqs": []any{}, "source": map[string]any{"kind": "user"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("parent write failed")
	store.createHook = func(
		context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions,
	) (sessionpersistence.SessionHandle, error) {
		return nil, failure
	}
	if _, err := h.controller.Fork(nil, SessionForkRequest{SessionID: parent.ID()}); err == nil {
		t.Fatal("fork succeeded, want a parent flush failure")
	} else if remote := gateway.RemoteErrorOf(err); remote == nil ||
		remote.Code != "gateway/internal" || !strings.Contains(remote.Message, failure.Error()) {
		t.Fatalf("fork error = %#v", err)
	}
	if _, _, _, creates, _ := store.calls(); creates != 1 {
		t.Fatalf("creations = %d, want 1", creates)
	}
	if agents := h.agents.List(); len(agents) != 1 || agents[0].ID() != parent.ID() {
		t.Fatalf("live agents = %#v", agents)
	}
	snapshots, err := store.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 1 || snapshots[0].Header.ID != parent.ID() {
		t.Fatalf("stored sessions = %#v", snapshots)
	}
	store.createHook = nil
	retried, err := h.controller.Fork(nil, SessionForkRequest{SessionID: parent.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.agents.Get(retried.SessionID); !ok {
		t.Fatal("the retried fork published no Agent")
	}
	if _, _, _, creates, _ := store.calls(); creates != 2 {
		t.Fatalf("creations = %d, want 2", creates)
	}
}

// TestForkKeepsColdReadRepairsInTheChildSegment ports "keeps cold read repairs
// in the child segment when the parent continues before creation": the child
// inherits the repaired prefix the cold read produced, even though the parent
// completes a turn before the child row is created.
func TestForkKeepsColdReadRepairsInTheChildSegment(t *testing.T) {
	store := newSpecPersistence()
	h := newLoopHost(t, testImageLimits, store)
	parent := session.SessionHeader{
		Version: session.SessionFormatVersion, ID: "cold-parent", CreatedAt: 1, Cwd: "/proj",
	}
	store.put(parent, coldEvents(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`))
	store.createHook = func(
		ctx context.Context, header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions,
	) (sessionpersistence.SessionHandle, error) {
		if options == nil || options.ParentSource == nil {
			t.Fatal("fork create without a parent source")
		}
		if options.ParentSource.SessionID != parent.ID || options.ParentSource.EndSeq != 1 {
			t.Fatalf("parent source = %#v", options.ParentSource)
		}
		repaired := options.ParentSource.Events
		want := []string{"turn/start", "turn/end", "session/end-seed"}
		if len(repaired) != len(want) {
			t.Fatalf("parent source events = %#v", repaired)
		}
		for index, event := range repaired {
			if event.Type != want[index] {
				t.Fatalf("parent source event %d = %s, want %s", index, event.Type, want[index])
			}
		}
		interrupted := map[string]any{}
		if err := repaired[1].DecodeData(&interrupted); err != nil {
			t.Fatal(err)
		}
		if repaired[1].Seq != 1 || !strings.Contains(jsonOf(t, interrupted), `"interrupted"`) {
			t.Fatalf("repair = %s %s", repaired[1].Type, jsonOf(t, interrupted))
		}
		inherited := map[string]any{}
		if err := repaired[2].DecodeData(&inherited); err != nil {
			t.Fatal(err)
		}
		if repaired[2].Seq != 2 || inherited["inherited"] != true {
			t.Fatalf("end-seed = %d %s", repaired[2].Seq, jsonOf(t, inherited))
		}
		// The parent continues before the child row is created.
		appended, err := session.EventFromValue(mustValue(t, `{"type":"turn/end","seq":1,"time":2,`+
			`"data":{"turn":1,"reason":{"kind":"completed"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		store.appendTo(t, parent.ID, appended)
		return store.createStored(header, options)
	}
	result, err := h.controller.Fork(nil, SessionForkRequest{SessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork did not publish its child Session")
	}
	events := child.SnapshotEvents(0, session.SessionLogOffset(child.Seq()))
	want := []string{"turn/start", "turn/end", "session/end-seed"}
	if len(events) != len(want) {
		t.Fatalf("child events = %#v", events)
	}
	for index, event := range events {
		if event.Type != want[index] {
			t.Fatalf("child event %d = %s, want %s", index, event.Type, want[index])
		}
	}
	stored := store.stored(result.SessionID)
	if stored == nil {
		t.Fatal("the child row is not stored")
	}
	if len(stored.events) != len(events) {
		t.Fatalf("stored child body = %d events, want %d", len(stored.events), len(events))
	}
	// DSH's `base_seq` is the parent's exclusive end (1); the stored
	// InheritedEventCount counts the inherited events themselves (2).
	if stored.inherited != 2 {
		t.Fatalf("child inherited = %d, want 2", stored.inherited)
	}
}
