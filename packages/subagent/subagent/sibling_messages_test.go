// Port of DSH packages/subagent/subagent/tests/sibling-messages.spec.ts.
//
// Messaging between members of one subagent tree: sibling delivery, tree-wide
// addressing, cold restore of exactly the addressed member, and the model-facing
// names that address them.
//
// Six cases in the DSH spec place a race by spying on internals
// (`ctx.agents.get`, `ctx.sessionQuery.observeSession`, a mutation of an
// observation, a replaced Agent object, or a wrapped activation disposal). Go
// has no module-level spy layer (PARITY 偏差 5), so the recheck-after-discovery
// and creation-evidence validations they assert are exercised by the branch
// tests below plus `list_children_test.go`; the exact race placements are
// listed in PARITY's 未移植用例 section.

package subagent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// markerRouter answers each model request from the queue of the task marker its
// history carries, and records the requests.
type markerRouter struct {
	mu      sync.Mutex
	queues  map[string][]string
	hang    map[string]bool
	seen    []*llm.GenerateOptions
	factory func(*llm.GenerateOptions) []llm.StreamChunk
	// release unblocks a hanging request when the test tears down.
	release chan struct{}
}

// newMarkerRouter builds a router; hanging markers hold their turn until the
// test's cleanup or the request's cancellation.
func newMarkerRouter(queues map[string][]string, hang map[string]bool) *markerRouter {
	return &markerRouter{queues: queues, hang: hang, release: make(chan struct{})}
}

// stop releases every hanging request.
func (r *markerRouter) stop() {
	if r.release != nil {
		select {
		case <-r.release:
		default:
			close(r.release)
		}
	}
}

// install routes the harness adapter through this router.
func (r *markerRouter) install(h *host) {
	h.adapter.setRoute(func(options *llm.GenerateOptions) []llm.StreamChunk {
		r.mu.Lock()
		r.seen = append(r.seen, options)
		text := requestText(options)
		marker := ""
		for candidate := range r.queues {
			if strings.Contains(text, "TASK:"+candidate) {
				marker = candidate
				break
			}
		}
		if marker == "" {
			for candidate := range r.hang {
				if strings.Contains(text, "TASK:"+candidate) {
					marker = candidate
					break
				}
			}
		}
		var reply string
		if marker != "" && len(r.queues[marker]) > 0 {
			reply, r.queues[marker] = r.queues[marker][0], r.queues[marker][1:]
		}
		// A scripted reply wins; the marker hangs only once its queue is empty.
		hang := r.hang[marker] && reply == ""
		if hang {
			// One hanging reply per marker, like DSH's reply queue: the turn
			// a cancellation returns its claim to starts again and finds no
			// scripted reply, so the child settles instead of hanging twice.
			delete(r.hang, marker)
		}
		release := r.release
		r.mu.Unlock()
		if r.factory != nil {
			return r.factory(options)
		}
		if hang {
			// An open turn: the caller interrupts it, or the test stops it.
			if options.Signal != nil {
				select {
				case <-options.Signal.Done():
				case <-release:
				}
			} else {
				<-release
			}
			return nil
		}
		if reply == "" {
			return textChunks("(no scripted reply for " + marker + ")")
		}
		return textChunks(reply)
	})
}

// requestText joins every message text of one request.
func requestText(options *llm.GenerateOptions) string {
	var builder strings.Builder
	for _, message := range options.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				builder.WriteString(block.Text)
				builder.WriteByte('\n')
			}
		}
	}
	return builder.String()
}

// countFor counts the requests whose history carries one task marker.
func (r *markerRouter) countFor(marker string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, options := range r.seen {
		if strings.Contains(requestText(options), "TASK:"+marker) {
			count++
		}
	}
	return count
}

// agentMessageSource is the `agent-message` source this test reads back.
type agentMessageSource struct {
	Kind            string `json:"kind"`
	Form            string `json:"form"`
	SenderSessionID string `json:"senderSessionId"`
}

// userMessageRecord is one user message this test reads.
type userMessageRecord struct {
	Text   string
	Source agentMessageSource
}

// siblingUserMessage is the `user/message` payload with its complete source.
type siblingUserMessage struct {
	Content []llm.ContentBlock `json:"content"`
	Source  agentMessageSource `json:"source"`
}

// recordsOf lists one session's user-role messages.
func recordsOf(events []session.SessionEvent) []userMessageRecord {
	records := []userMessageRecord{}
	for _, event := range events {
		if event.Type != session.EventUserMessage {
			continue
		}
		data, err := session.DecodeData[siblingUserMessage](event)
		if err != nil {
			continue
		}
		text := ""
		for _, block := range data.Content {
			if block.Type == llm.BlockText {
				text += block.Text
			}
		}
		records = append(records, userMessageRecord{Text: text, Source: data.Source})
	}
	return records
}

// storedUserMessages reads a child's stored user-role messages after it
// settles.
func storedUserMessages(t *testing.T, h *host, id session.SessionID) []userMessageRecord {
	t.Helper()
	_, events := h.openStored(t, id)
	return recordsOf(events)
}

// TestSiblingMessagesKeepsDuplicateDescriptionsAndNamesSiblingsUniquely proves
// two children with the same description keep it as display text while their
// names stay unique, and that a relayed message carries the sender's name.
func TestSiblingMessagesKeepsDuplicateDescriptionsAndNamesSiblingsUniquely(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 16})
	router := newMarkerRouter(map[string][]string{"b": {"done", "resumed"}}, map[string]bool{"a": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-duplicates", t.TempDir())

	a, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "shared responsibility",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:a")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	sender, ok := h.agents.Get(a.ChildID)
	if !ok || !waitFor(t, 10*time.Second, func() bool { return sender.Status() == coreagent.StatusRunning }) {
		t.Fatal("the sender never started")
	}
	b, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "shared responsibility",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:b")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(b.ChildID); return !live }) {
		t.Fatal("the second child never settled")
	}
	if a.ChildID == b.ChildID {
		t.Fatal("two children must have distinct identities")
	}
	if a.Name != "agent-1" || b.Name != "agent-2" {
		t.Fatalf("names = %q / %q", a.Name, b.Name)
	}
	children, err := subagent.ListDescendants(h.root, parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	labels := map[session.SessionID]string{}
	for _, row := range children {
		labels[row.ID] = row.Label
	}
	if labels[a.ChildID] != "shared responsibility" || labels[b.ChildID] != "shared responsibility" {
		t.Fatalf("labels = %+v", labels)
	}
	// The durable catalog records each child at the current format version.
	versions := catalogVersions(t, h, parent)
	if len(versions) != 2 || versions[0] != subagent.SUBAGENT_DESCRIPTOR_VERSION || versions[1] != subagent.SUBAGENT_DESCRIPTOR_VERSION {
		t.Fatalf("catalog versions = %v", versions)
	}

	if _, err := h.runtime.SendMessage(sender, b.ChildID,
		[]llm.ContentBlock{llm.TextBlock("hello")}, subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("sibling delivery: %v", err)
	}
	relayedFrom := func(records []userMessageRecord) (userMessageRecord, bool) {
		for _, record := range records {
			if record.Source.Kind == subagent.SourceAgentMessage && record.Source.SenderSessionID == string(a.ChildID) {
				return record, true
			}
		}
		return userMessageRecord{}, false
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, ok := relayedFrom(storedUserMessages(t, h, b.ChildID))
		return ok
	}) {
		t.Fatal("the sibling message was never stored")
	}
	delivered, _ := relayedFrom(storedUserMessages(t, h, b.ChildID))
	if delivered.Text != "Agent agent-1 sent a message: hello" {
		t.Fatalf("relayed text = %q", delivered.Text)
	}
	if delivered.Source.Form != "relay" || delivered.Source.SenderSessionID != string(a.ChildID) {
		t.Fatalf("relayed source = %+v", delivered.Source)
	}
	if err := h.runtime.Interrupt(a.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(a.ChildID); return !live }) {
		t.Fatal("the sender never settled")
	}
}

// catalogVersions lists the catalog fact versions the parent's own session
// recorded.
func catalogVersions(t *testing.T, h *host, parent coreagent.Agent) []int {
	t.Helper()
	versions := []int{}
	for _, event := range parent.Session().Events() {
		if event.Type != subagent.EventCatalog {
			continue
		}
		var payload struct {
			Version int `json:"version"`
		}
		if data, err := json.Marshal(event.Data); err == nil {
			if err := json.Unmarshal(data, &payload); err == nil {
				versions = append(versions, payload.Version)
			}
		}
	}
	return versions
}

// TestSiblingMessagesRejectsUnrelatedParents proves a child of another tree is
// not a delivery target.
func TestSiblingMessagesRejectsUnrelatedParents(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 16})
	router := newMarkerRouter(map[string][]string{"b": {"done", "reply"}}, map[string]bool{"a": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-parent", t.TempDir())
	other := h.createAgent(t, "session-siblings-other", t.TempDir())

	a, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task a",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:a")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	sender, ok := h.agents.Get(a.ChildID)
	if !ok || !waitFor(t, 10*time.Second, func() bool {
		return sender.Status() == coreagent.StatusRunning && router.countFor("a") > 0
	}) {
		t.Fatal("the sender never started")
	}
	b, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task b",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:b")},
		Parent: other, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The second child runs its one scripted turn; whether it is still
	// resident or already settled, the cross-tree address is refused.
	if !waitFor(t, 10*time.Second, func() bool { return router.countFor("b") > 0 }) {
		t.Fatal("the second child never called the model")
	}
	_, err = h.runtime.SendMessage(sender, b.ChildID,
		[]llm.ContentBlock{llm.TextBlock("denied")}, subagent.SendMessageOptions{Signal: context.Background()})
	if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodeUnauthorized {
		t.Fatalf("cross-tree delivery error = %v", err)
	}
	if err := h.runtime.Interrupt(a.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("interrupt first child: %v", err)
	}
	if err := h.runtime.Interrupt(b.ChildID, subagent.AncestorInterruptAuthority(other)); err != nil {
		t.Fatalf("interrupt second child: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, liveA := h.agents.Get(a.ChildID)
		_, liveB := h.agents.Get(b.ChildID)
		return !liveA && !liveB
	}) {
		_, liveA := h.agents.Get(a.ChildID)
		_, liveB := h.agents.Get(b.ChildID)
		status := func(live bool, id session.SessionID) string {
			if !live {
				return "settled"
			}
			if handle, ok := h.agents.Get(id); ok {
				return fmt.Sprintf("%s(nextStep=%d,nextTurn=%d)", handle.Status(),
					len(handle.Inbox().NextStep()), len(handle.Inbox().NextTurn()))
			}
			return "unknown"
		}
		types := func(id session.SessionID) []string {
			if live, ok := h.sessions.Get(id); ok {
				return eventTypes(live)
			}
			return nil
		}
		t.Fatalf("the children never settled (a=%v b=%v callsA=%d callsB=%d eventsA=%v eventsB=%v)",
			status(liveA, a.ChildID), status(liveB, b.ChildID),
			router.countFor("a"), router.countFor("b"), types(a.ChildID), types(b.ChildID))
	}
}

// TestSiblingMessagesDeliverAcrossBranchesAndBackToTheLead proves tree-wide
// addressing: a cousin, a grandchild, and the Lead itself, each named by path.
func TestSiblingMessagesDeliverAcrossBranchesAndBackToTheLead(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 16})
	router := newMarkerRouter(nil, map[string]bool{"a": true, "b": true, "leaf": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-tree", t.TempDir())

	startChild := func(owner coreagent.Agent, marker string) *subagent.Activation {
		t.Helper()
		started, err := h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: "spawn", Label: "branch " + marker,
			Prompt:   []llm.ContentBlock{llm.TextBlock("TASK:" + marker)},
			Parent:   owner,
			Signal:   context.Background(),
			Delivery: subagent.DeliveryCaller,
		})
		if err != nil {
			t.Fatalf("start %s: %v", marker, err)
		}
		live, ok := h.agents.Get(started.ChildID)
		if !ok || !waitFor(t, 10*time.Second, func() bool { return live.Status() == coreagent.StatusRunning }) {
			t.Fatalf("%s never started", marker)
		}
		return started
	}
	a := startChild(parent, "a")
	sender, _ := h.agents.Get(a.ChildID)
	b := startChild(parent, "b")
	branch, _ := h.agents.Get(b.ChildID)
	leaf := startChild(branch, "leaf")
	leafAgent, _ := h.agents.Get(leaf.ChildID)

	type received struct {
		Target session.SessionID
		Sender string
		Text   string
	}
	var mu sync.Mutex
	var inbox []received
	if _, err := coreagent.OnInboxInserted(h.root, func(payload coreagent.InboxInsertedPayload) error {
		if payload.Message.Source.Kind != subagent.SourceAgentMessage {
			return nil
		}
		var source agentMessageSource
		if len(payload.Message.Source.Raw) > 0 {
			_ = json.Unmarshal(payload.Message.Source.Raw, &source)
		}
		text := ""
		for _, block := range payload.Message.Content {
			if block.Type == llm.BlockText {
				text += block.Text
			}
		}
		mu.Lock()
		inbox = append(inbox, received{Target: payload.Agent.ID(), Sender: source.SenderSessionID, Text: text})
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send := func(from coreagent.Agent, to session.SessionID) {
		t.Helper()
		if _, err := h.runtime.SendMessage(from, to, []llm.ContentBlock{llm.TextBlock("note")},
			subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
			t.Fatalf("send to %q: %v", to, err)
		}
	}
	_ = leafAgent
	send(sender, leaf.ChildID)
	send(parent, leaf.ChildID)
	send(leafAgent, parent.ID())
	mu.Lock()
	got := append([]received(nil), inbox...)
	mu.Unlock()
	want := []received{
		{Target: leaf.ChildID, Sender: string(a.ChildID), Text: "Agent agent-1 sent a message: note"},
		{Target: leaf.ChildID, Sender: string(parent.ID()), Text: "Agent lead sent a message: note"},
		{Target: parent.ID(), Sender: string(leaf.ChildID), Text: "Agent agent-2/agent-1 sent a message: note"},
	}
	if len(got) != len(want) {
		t.Fatalf("deliveries = %+v", got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("delivery %d = %+v, want %+v", index, got[index], want[index])
		}
	}
	// A non-ancestor cannot interrupt, and a member cannot address itself.
	if err := h.runtime.Interrupt(leaf.ChildID, subagent.AncestorInterruptAuthority(sender)); err == nil {
		t.Fatal("a cousin is not an ancestor authority")
	} else if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodeUnauthorized {
		t.Fatalf("interrupt error = %v", err)
	}
	if _, err := h.runtime.SendMessage(sender, a.ChildID, nil,
		subagent.SendMessageOptions{Signal: context.Background()}); err == nil {
		t.Fatal("a member must not message itself")
	}
	_ = h.runtime.Interrupt(a.ChildID, subagent.AncestorInterruptAuthority(parent))
	_ = h.runtime.Interrupt(b.ChildID, subagent.AncestorInterruptAuthority(parent))
	_ = h.runtime.Interrupt(leaf.ChildID, subagent.AncestorInterruptAuthority(parent))
}

// storedUserMessagesOfLiveOrStored reads the target's user messages from the
// live session when it is resident, else from its durable log.
func storedUserMessagesOfLiveOrStored(t *testing.T, h *host, id session.SessionID) []userMessageRecord {
	t.Helper()
	if live, ok := h.sessions.Get(id); ok {
		return recordsOf(live.Events())
	}
	return storedUserMessages(t, h, id)
}

// TestSiblingMessagesNamesNestedMembersByPath proves nested members are named
// by path, names resolve without granting authority, and an unmatched path is a
// looked-up name rather than a Session id.
func TestSiblingMessagesNamesNestedMembersByPath(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 16})
	router := newMarkerRouter(nil, map[string]bool{"branch": true, "leaf": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-nested", t.TempDir())

	branch, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "branch task", Name: "reviewer",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:branch")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	branchAgent, ok := h.agents.Get(branch.ChildID)
	if !ok || !waitFor(t, 10*time.Second, func() bool { return router.countFor("branch") > 0 }) {
		t.Fatal("the branch child never started")
	}
	leaf, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "leaf task", Name: "checker",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:leaf")},
		Parent: branchAgent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	leafAgent, ok := h.agents.Get(leaf.ChildID)
	if !ok || !waitFor(t, 10*time.Second, func() bool { return router.countFor("leaf") > 0 }) {
		t.Fatal("the leaf child never started")
	}
	if leaf.Name != "reviewer/checker" {
		t.Fatalf("leaf name = %q", leaf.Name)
	}
	names, err := h.runtime.NamesOf(parent)
	if err != nil || names.Self != subagent.ROOT_AGENT_NAME || names.Parent != "" {
		t.Fatalf("root names = %+v (%v)", names, err)
	}
	names, err = h.runtime.NamesOf(branchAgent)
	if err != nil || names.Self != "reviewer" || names.Parent != subagent.ROOT_AGENT_NAME {
		t.Fatalf("branch names = %+v (%v)", names, err)
	}
	names, err = h.runtime.NamesOf(leafAgent)
	if err != nil || names.Self != "reviewer/checker" || names.Parent != "reviewer" {
		t.Fatalf("leaf names = %+v (%v)", names, err)
	}
	resolve := func(name string) (session.SessionID, error) {
		return h.runtime.ResolveName(leafAgent, name, context.Background())
	}
	cases := []struct {
		name string
		want session.SessionID
	}{
		{subagent.ROOT_AGENT_NAME, parent.ID()},
		{"reviewer", branch.ChildID},
		{"reviewer/checker", leaf.ChildID},
		{"missing", session.SessionID("missing")},
		{"Not a name", session.SessionID("Not a name")},
		{string(leaf.ChildID), leaf.ChildID},
	}
	for _, test := range cases {
		got, err := resolve(test.name)
		if err != nil || got != test.want {
			t.Fatalf("resolve %q = %q (%v), want %q", test.name, got, err, test.want)
		}
	}
	for _, name := range []string{"reviewer/missing", "reviewer/checker/deeper"} {
		if _, err := resolve(name); err == nil {
			t.Fatalf("the unmatched path %q must fail", name)
		} else if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodeAgentNameNotFound {
			t.Fatalf("path error = %v", err)
		}
	}
	paths := []string{}
	rows, err := subagent.ListDescendants(h.root, parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Path != nil {
			paths = append(paths, *row.Path)
		}
	}
	if strings.Join(paths, ",") != "reviewer,reviewer/checker" {
		t.Fatalf("paths = %v", paths)
	}
	_ = h.runtime.Interrupt(leaf.ChildID, subagent.AncestorInterruptAuthority(parent))
	_ = h.runtime.Interrupt(branch.ChildID, subagent.AncestorInterruptAuthority(parent))
}

// TestSiblingMessagesRecordsNamesAndRejectsInvalidOnes proves a requested name
// and a generated default are both reported, duplicates and malformed names are
// refused before any child starts, and the catalog keeps those names.
func TestSiblingMessagesRecordsNamesAndRejectsInvalidOnes(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 16})
	router := newMarkerRouter(nil, map[string]bool{"a": true, "b": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-names", t.TempDir())

	startNamed := func(marker string, name string) (*subagent.Activation, error) {
		return h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: "spawn", Label: "task " + marker, Name: name,
			Prompt: []llm.ContentBlock{llm.TextBlock("TASK:" + marker)},
			Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		})
	}
	reviewer, err := startNamed("a", "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	unnamed, err := startNamed("b", "")
	if err != nil {
		t.Fatal(err)
	}
	if reviewer.Name != "reviewer" || unnamed.Name != "agent-1" {
		t.Fatalf("names = %q / %q", reviewer.Name, unnamed.Name)
	}
	for _, name := range []string{"reviewer", "agent-1"} {
		if _, err := startNamed("c", name); err == nil {
			t.Fatalf("the duplicate name %q must be refused", name)
		} else if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodeDuplicateAgentName {
			t.Fatalf("duplicate error = %v", err)
		}
	}
	for _, name := range []string{"lead", "Reviewer", "1st", strings.Repeat("a", 33), "review/er", ""} {
		if name == "" {
			continue // the empty name means "generate one"
		}
		if _, err := startNamed("c", name); err == nil {
			t.Fatalf("the invalid name %q must be refused", name)
		} else if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodeInvalidAgentName {
			t.Fatalf("invalid name error for %q = %v", name, err)
		}
	}
	if router.countFor("c") != 0 {
		t.Fatal("a refused name must not start a child")
	}
	rows, err := subagent.ListDescendants(h.root, parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, row := range rows {
		if row.Path != nil {
			names = append(names, *row.Path)
		}
	}
	if strings.Join(names, ",") != "reviewer,agent-1" {
		t.Fatalf("catalog names = %v", names)
	}
	for _, started := range []*subagent.Activation{reviewer, unnamed} {
		_ = h.runtime.Interrupt(started.ChildID, subagent.AncestorInterruptAuthority(parent))
	}
}

// TestSiblingMessagesRestoresAColdMembersPath proves a cold-resumed member
// recovers its path from the catalogs along its creation chain.
func TestSiblingMessagesRestoresAColdMembersPath(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 16})
	router := newMarkerRouter(map[string][]string{"leaf": {"first"}}, map[string]bool{"branch": true, "leaf": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-cold-path", t.TempDir())

	branch, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "branch task", Name: "reviewer",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:branch")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	branchAgent, ok := h.agents.Get(branch.ChildID)
	if !ok || !waitFor(t, 10*time.Second, func() bool { return router.countFor("branch") > 0 }) {
		t.Fatal("the branch child never started")
	}
	leaf, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "leaf task", Name: "checker",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:leaf")},
		Parent: branchAgent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(leaf.ChildID); return !live }) {
		live, ok := h.agents.Get(leaf.ChildID)
		status := "settled"
		if ok {
			status = fmt.Sprintf("%s(nextStep=%d,nextTurn=%d)", live.Status(), len(live.Inbox().NextStep()), len(live.Inbox().NextTurn()))
		}
		events := []string{}
		if sess, ok := h.sessions.Get(leaf.ChildID); ok {
			events = eventTypes(sess)
		}
		t.Fatalf("the leaf never settled (%s calls=%d events=%v)", status, router.countFor("leaf"), events)
	}
	if err := h.runtime.Interrupt(branch.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(branch.ChildID); return !live }) {
		t.Fatal("the branch never settled")
	}
	if _, err := h.runtime.SendMessage(parent, leaf.ChildID,
		[]llm.ContentBlock{llm.TextBlock("resume")}, subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("cold resume: %v", err)
	}
	var resumed coreagent.Agent
	if !waitFor(t, 20*time.Second, func() bool {
		live, ok := h.agents.Get(leaf.ChildID)
		resumed = live
		return ok
	}) {
		t.Fatal("the leaf never resumed")
	}
	names, err := h.runtime.NamesOf(resumed)
	if err != nil || names.Self != "reviewer/checker" || names.Parent != "reviewer" {
		t.Fatalf("resumed names = %+v (%v)", names, err)
	}
	_ = h.runtime.Interrupt(leaf.ChildID, subagent.AncestorInterruptAuthority(parent))
}
