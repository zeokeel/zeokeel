// Port of tests/session-fork.host.spec.ts (24 cases): fork boundaries,
// lineage, workspace attachment, cold repairs and inherited model routing.
//
// The workspace fixture is a Go seam (`SessionCommandController.workspaces`,
// nil = the composed Workspace service) and the creation factory is
// `specFactory`, the shape of DSH's `composed()` fixture.

package sessioncontroller

import (
	"context"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	compactionbasic "github.com/zeokeel/zeokeel/packages/compaction/compaction-basic"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// forkLiveAgent is DSH's `liveAgent`: one live Session with the given completed
// turns and an optional open or aborted tail, with an idle Agent attached.
func forkLiveAgent(
	t *testing.T, h interface {
		createSession(t *testing.T, id string, meta *session.SessionHeaderMeta) *session.Session
		registerAgent(t *testing.T, s *session.Session, status agent.AgentStatus) *stubAgent
	}, id string, turns int, tail string, lineage *session.SessionHeaderMeta,
) *session.Session {
	t.Helper()
	meta := &session.SessionHeaderMeta{Cwd: "/proj"}
	if lineage != nil {
		*meta = *lineage
		if meta.Cwd == "" {
			meta.Cwd = "/proj"
		}
	}
	s := h.createSession(t, id, meta)
	for turn := 1; turn <= turns; turn++ {
		if _, err := s.Append("turn/start", map[string]any{"turn": turn}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append("user/message", llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("prompt " + itoa(turn))},
			llm.MessageSource{Kind: llm.SourceUser},
		), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append("turn/end", map[string]any{
			"turn": turn, "reason": map[string]any{"kind": "completed"},
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if tail != "none" {
		if _, err := s.Append("turn/start", map[string]any{"turn": turns + 1}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append("user/message", llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("open prompt")},
			llm.MessageSource{Kind: llm.SourceUser},
		), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			t.Fatal(err)
		}
		if tail == "aborted" {
			if _, err := s.Append("turn/end", map[string]any{
				"turn": turns + 1, "reason": map[string]any{
					"kind": "aborted", "reason": map[string]any{"kind": "user"},
				},
			}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	h.registerAgent(t, s, agent.StatusIdle)
	return s
}

// itoa renders one small integer.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	out := []byte{}
	for value > 0 {
		out = append([]byte{byte('0' + value%10)}, out...)
		value /= 10
	}
	return string(out)
}

// forkAt calls the Remote fork directly with one request.
func forkAt(h *testHost, request SessionForkRequest) (SessionForkValue, error) {
	return h.controller.Fork(nil, request)
}

// forkEvents lists the child's event types.
func forkEvents(s *session.Session) []string {
	events := s.SnapshotEvents(0, session.SessionLogOffset(s.Seq()))
	out := make([]string, len(events))
	for index, event := range events {
		out[index] = event.Type
	}
	return out
}

// forkIntPtr boxes one int for a request field.
func forkIntPtr(value int) *int { return &value }

// forkBoolPtr boxes one bool for a request field.
func forkBoolPtr(value bool) *bool { return &value }

// TestForkColdHistoryHonoursAllowMigrationAndFormat ports "forks cold history
// with allowMigration=$allowMigration and format=$status" (all five
// combinations).
func TestForkColdHistoryHonoursAllowMigrationAndFormat(t *testing.T) {
	cases := []struct {
		name           string
		allowMigration *bool
		status         string
	}{
		{"undefined/current", nil, "current"},
		{"false/current", forkBoolPtr(false), "current"},
		{"false/absent", forkBoolPtr(false), ""},
		{"undefined/migration-required", nil, "migration-required"},
		{"true/migration-required", forkBoolPtr(true), "migration-required"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			h := newTestHost(t, Options{})
			composeSpecFactory(t, h)
			store := newSpecPersistence()
			provideScriptedPersistence(t, h.root, store)
			store.put(specHeader("current-cold", 100), coldEvents(t,
				`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
				`{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
			)).setStatus("current-cold", sessionpersistenceStatus(testCase.status))
			result, err := forkAt(h, SessionForkRequest{
				SessionID: "current-cold", AllowMigration: testCase.allowMigration,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, opens, _, _ := store.calls(); opens != 1 {
				t.Fatalf("opens = %d, want 1", opens)
			}
			if _, ok := h.sessions.Get("current-cold"); ok {
				t.Fatal("the cold source stayed attached")
			}
			child, ok := h.sessions.Get(result.SessionID)
			if !ok || child.InheritedEventCount() != 2 {
				t.Fatalf("child inherited = %d, want 2", child.InheritedEventCount())
			}
		})
	}
}

// TestForkReportsRequiredMigrationBeforeCreating ports "reports required
// migration before creating a fork when the caller disallows it".
func TestForkReportsRequiredMigrationBeforeCreating(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("requires-migration", 100), nil).setStatus("requires-migration", "migration-required")
	_, err := forkAt(h, SessionForkRequest{
		SessionID: "requires-migration", AllowMigration: forkBoolPtr(false),
	})
	remote := remoteErrorOf(t, err)
	if remote.Code != "session/migration-required" {
		t.Fatalf("error = %#v", remote)
	}
	if got := remote.Details["sessionId"]; got != "requires-migration" {
		t.Fatalf("details = %#v", remote.Details)
	}
	_, statNs, opens, creates, _ := store.calls()
	if statNs != 1 || opens != 0 || creates != 0 {
		t.Fatalf("storage reads = stat %d open %d create %d", statNs, opens, creates)
	}
}

// TestForkSharesTheWholeLivePrefix ports "shares the whole selected prefix of a
// live observation, which carries no persisted count".
func TestForkSharesTheWholeLivePrefix(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	// DSH's fixture appends exactly the two events of one completed turn, so
	// the shared prefix is 2 events (the live observation reports no persisted
	// count, and the whole prefix is shared).
	source := h.createSession(t, "unreported-source", &session.SessionHeaderMeta{Cwd: "/proj"})
	if _, err := source.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	h.registerAgent(t, source, agent.StatusIdle)
	result, err := forkAt(h, SessionForkRequest{SessionID: source.ID(), AllowMigration: forkBoolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	options := factory.createOptions(0)
	if options.ParentSource == nil || options.ParentSource.EndSeq != 2 {
		t.Fatalf("parent source = %#v", options.ParentSource)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok || child.InheritedEventCount() != 2 {
		t.Fatalf("child inherited = %v", child)
	}
}

// TestForkResidentSessionSkipsDiskMetadata ports "forks a resident Session
// without consulting disk metadata or requiring a live Agent".
func TestForkResidentSessionSkipsDiskMetadata(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.statHook = func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		t.Error("unexpected metadata read")
		return nil, nil
	}
	source := h.createSession(t, "resident-source", &session.SessionHeaderMeta{Cwd: "/proj"})
	if _, err := source.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	result, err := forkAt(h, SessionForkRequest{SessionID: source.ID(), AllowMigration: forkBoolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	_, statNs, _, _, _ := store.calls()
	if statNs != 0 {
		t.Fatalf("stats = %d, want 0", statNs)
	}
	if _, live := h.agents.Get(source.ID()); live {
		t.Fatal("the source unexpectedly has a live Agent")
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok || child.InheritedEventCount() != 2 {
		t.Fatalf("child inherited = %v", child)
	}
}

// TestForkSourceAttachedDuringPendingStat ports "forks a source attached while
// its historical format stat is pending".
func TestForkSourceAttachedDuringPendingStat(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("attached-during-stat", 100), nil).
		setStatus("attached-during-stat", "migration-required")
	entered := make(chan struct{})
	finish := make(chan struct{})
	store.statHook = func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		close(entered)
		<-finish
		snapshot := specSnapshot(specHeader("attached-during-stat", 100), "migration-required")
		return &snapshot, nil
	}
	type outcome struct {
		value SessionForkValue
		err   error
	}
	forked := make(chan outcome, 1)
	go func() {
		value, err := forkAt(h, SessionForkRequest{
			SessionID: "attached-during-stat", AllowMigration: forkBoolPtr(false),
		})
		forked <- outcome{value, err}
	}()
	<-entered
	live := h.createSession(t, "attached-during-stat", &session.SessionHeaderMeta{Cwd: "/proj"})
	if _, err := live.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := live.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	close(finish)
	result := <-forked
	if result.err != nil {
		t.Fatal(result.err)
	}
	_, statNs, _, _, _ := store.calls()
	if statNs != 1 {
		t.Fatalf("stats = %d, want 1", statNs)
	}
	child, ok := h.sessions.Get(result.value.SessionID)
	if !ok || child.InheritedEventCount() != 2 {
		t.Fatalf("child inherited = %v", child)
	}
}

// TestForkReportsStatFailure ports "reports a stat failure without treating it
// as required migration or opening the source".
func TestForkReportsStatFailure(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.statHook = func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return nil, errString("source metadata unavailable")
	}
	_, err := forkAt(h, SessionForkRequest{SessionID: "failed-source-stat", AllowMigration: forkBoolPtr(false)})
	remote := remoteErrorOf(t, err)
	if remote.Code != "gateway/internal" || !strings.Contains(remote.Message, "source metadata unavailable") {
		t.Fatalf("error = %#v", remote)
	}
	_, statNs, opens, creates, _ := store.calls()
	if statNs != 1 || opens != 0 || creates != 0 {
		t.Fatalf("storage reads = stat %d open %d create %d", statNs, opens, creates)
	}
}

// TestForkCutsAtACompletedTurn ports "cuts exactly at a completed turn and
// retains cwd without source lineage".
func TestForkCutsAtACompletedTurn(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-source", 2, "none", nil)
	result, err := forkAt(h, SessionForkRequest{SessionID: source.ID(), AtSeq: forkIntPtr(2)})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	want := []string{"turn/start", "user/message", "turn/end", "session/end-seed"}
	if got := forkEvents(child); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("child events = %v, want %v", got, want)
	}
	header := child.Header()
	if header.ParentSession != "" || header.Cwd != "/proj" || header.Origin != "" {
		t.Fatalf("child header = %#v", header)
	}
}

// TestForkRecordsSideOrigin ports "records a requested side origin and its
// source on the child header".
func TestForkRecordsSideOrigin(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-source", 2, "none", nil)
	result, err := forkAt(h, SessionForkRequest{
		SessionID: source.ID(), AtSeq: forkIntPtr(2), Origin: "side",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	header := child.Header()
	if header.Origin != session.OriginSide || header.ParentSession != source.ID() || !header.IsSeeded {
		t.Fatalf("child header = %#v", header)
	}
}

// specWorkspace is DSH's `attachingWorkspace` stub: it reports the Sessions it
// accounts for and records attachments.
type specWorkspace struct {
	mu         sync.Mutex
	sessionIDs []session.SessionID
	attached   []session.SessionID
}

func (w *specWorkspace) ID() workspace.WorkspaceID                  { return "spec-workspace" }
func (w *specWorkspace) Path() string                               { return "/proj" }
func (w *specWorkspace) Title() string                              { return "Spec workspace" }
func (w *specWorkspace) CreatedAt() string                          { return "2026-01-01T00:00:00.000Z" }
func (w *specWorkspace) UpdatedAt() string                          { return "2026-01-01T00:00:00.000Z" }
func (w *specWorkspace) GetSessionHeaders() []session.SessionHeader { return nil }
func (w *specWorkspace) SetTitle(string) error                      { return nil }
func (w *specWorkspace) InsertSessionBefore(session.SessionID, session.SessionID) error {
	return nil
}
func (w *specWorkspace) DetachSession(session.SessionID) error { return nil }
func (w *specWorkspace) Status() workspace.Status              { return workspace.StatusOK }

func (w *specWorkspace) SessionIDs() []session.SessionID {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]session.SessionID(nil), w.sessionIDs...)
}

func (w *specWorkspace) AttachSession(id session.SessionID) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.attached = append(w.attached, id)
	return nil
}

// attachCount reports the recorded attachments.
func (w *specWorkspace) attachCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.attached)
}

// TestForkAttachesASubagentToItsWorkspaceOwner ports "attaches a subagent fork
// to its nearest workspace-owning ancestor".
func TestForkAttachesASubagentToItsWorkspaceOwner(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	ws := &specWorkspace{}
	h.controller.commands.workspaces = func() ([]workspace.Workspace, error) {
		return []workspace.Workspace{ws}, nil
	}
	owner := forkLiveAgent(t, h, "session-owner", 1, "none", nil)
	ws.sessionIDs = []session.SessionID{owner.ID()}
	forkLiveAgent(t, h, "session-child", 1, "none", &session.SessionHeaderMeta{
		Cwd: "/proj", ParentSession: owner.ID(), Origin: session.OriginSubagent,
	})
	grandchild := forkLiveAgent(t, h, "session-grandchild", 1, "none", &session.SessionHeaderMeta{
		Cwd: "/proj", ParentSession: "session-child", Origin: session.OriginSubagent,
	})
	result, err := forkAt(h, SessionForkRequest{SessionID: grandchild.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if ws.attachCount() != 1 || ws.attached[0] != result.SessionID {
		t.Fatalf("attachments = %#v", ws.attached)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	header := child.Header()
	if header.Cwd != "/proj" || header.Origin != "" || header.ParentSession != "" {
		t.Fatalf("child header = %#v", header)
	}
}

// TestForkAttachesAnUnattachedSideConversation ports "attaches a fork of an
// unattached side conversation to its source workspace".
func TestForkAttachesAnUnattachedSideConversation(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	ws := &specWorkspace{}
	h.controller.commands.workspaces = func() ([]workspace.Workspace, error) {
		return []workspace.Workspace{ws}, nil
	}
	owner := forkLiveAgent(t, h, "session-owner", 1, "none", nil)
	ws.sessionIDs = []session.SessionID{owner.ID()}
	side := forkLiveAgent(t, h, "session-side", 1, "none", &session.SessionHeaderMeta{
		Cwd: "/proj", ParentSession: owner.ID(), Origin: session.OriginSide,
	})
	result, err := forkAt(h, SessionForkRequest{SessionID: side.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if ws.attachCount() != 1 || ws.attached[0] != result.SessionID {
		t.Fatalf("attachments = %#v", ws.attached)
	}
}

// TestForkPersistedSubagentWithoutResuming ports "forks a persisted subagent
// without resuming its Agent".
func TestForkPersistedSubagentWithoutResuming(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	header := specHeader("session-cold-subagent", 1, func(h *session.SessionHeader) {
		h.ParentSession = "session-cold-parent"
		h.Origin = session.OriginSubagent
	})
	store.put(header, coldEvents(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1,"trigger":{"kind":"message","source":{"kind":"user"}}}}`,
		`{"type":"user/message","surfaceOp":"append","seq":1,"time":2,"data":{"id":"user-1","role":"user",`+
			`"content":[{"type":"text","text":"work"}],"source":{"kind":"user"}}}`,
		`{"type":"turn/end","seq":2,"time":3,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	))
	result, err := forkAt(h, SessionForkRequest{SessionID: "session-cold-subagent"})
	if err != nil {
		t.Fatal(err)
	}
	if factory.resumeCount() != 0 {
		t.Fatalf("resumes = %d, want 0", factory.resumeCount())
	}
	if _, live := h.agents.Get("session-cold-subagent"); live {
		t.Fatal("the cold source was resumed")
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	childHeader := child.Header()
	if childHeader.Cwd != "/proj" || childHeader.Origin != "" || childHeader.ParentSession != "" {
		t.Fatalf("child header = %#v", childHeader)
	}
}

// TestForkUsesLatestCompletedPrefixOnlyWhenOmitted ports "uses the latest
// completed prefix only when atSeq is omitted".
func TestForkUsesLatestCompletedPrefixOnlyWhenOmitted(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-tail", 2, "open", nil)
	omitted, err := forkAt(h, SessionForkRequest{SessionID: source.ID()})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(omitted.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	want := []string{
		"turn/start", "user/message", "turn/end",
		"turn/start", "user/message", "turn/end",
		"session/end-seed",
	}
	if got := forkEvents(child); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("child events = %v, want %v", got, want)
	}
	_, err = forkAt(h, SessionForkRequest{SessionID: source.ID(), AtSeq: forkIntPtr(999)})
	remote := remoteErrorOf(t, err)
	if remote.Code != "session/fork-unavailable" || remote.Details["sessionId"] != string(source.ID()) {
		t.Fatalf("past-end error = %#v", remote)
	}
	if !strings.Contains(remote.Message, "does not exist") {
		t.Fatalf("past-end message = %q", remote.Message)
	}
}

// TestForkRejectsAnOmittedBoundaryWithoutCompletedTurn ports "rejects an
// omitted boundary when no turn has completed".
func TestForkRejectsAnOmittedBoundaryWithoutCompletedTurn(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-never-completed", 0, "open", nil)
	_, err := forkAt(h, SessionForkRequest{SessionID: source.ID()})
	remote := remoteErrorOf(t, err)
	if remote.Code != "session/fork-unavailable" || remote.Details["sessionId"] != string(source.ID()) {
		t.Fatalf("error = %#v", remote)
	}
	if !strings.Contains(remote.Message, "no completed turn") {
		t.Fatalf("message = %q", remote.Message)
	}
}

// TestForkInheritsStandaloneTailEvents ports "inherits standalone tail events
// with the next turn open" (both branches).
func TestForkInheritsStandaloneTailEvents(t *testing.T) {
	for _, openNextTurn := range []bool{false, true} {
		name := "closed"
		if openNextTurn {
			name = "open"
		}
		t.Run(name, func(t *testing.T) {
			h := newTestHost(t, Options{})
			composeSpecFactory(t, h)
			source := forkLiveAgent(t, h, "session-standalone-tail", 1, "none", nil)
			if _, err := source.Append("session/title", map[string]any{
				"title": "After the turn", "messageSeqs": []any{}, "source": map[string]any{"kind": "user"},
			}, nil); err != nil {
				t.Fatal(err)
			}
			inherited := source.SnapshotEvents(0, session.SessionLogOffset(source.Seq()))
			if openNextTurn {
				if _, err := source.Append("turn/start", map[string]any{"turn": 2}, nil); err != nil {
					t.Fatal(err)
				}
			}
			result, err := forkAt(h, SessionForkRequest{SessionID: source.ID()})
			if err != nil {
				t.Fatal(err)
			}
			child, ok := h.sessions.Get(result.SessionID)
			if !ok {
				t.Fatal("the fork published no child")
			}
			if child.InheritedEventCount() != session.SessionLogOffset(len(inherited)) {
				t.Fatalf("inherited = %d, want %d", child.InheritedEventCount(), len(inherited))
			}
			events := child.SnapshotEvents(0, session.SessionLogOffset(child.Seq()))
			if len(events) != len(inherited)+1 || events[len(events)-1].Type != "session/end-seed" {
				t.Fatalf("child events = %#v", forkEvents(child))
			}
		})
	}
}

// TestForkRefusesASideConversationOfASubagent ports "refuses a side
// conversation of a subagent Session without creating a child".
func TestForkRefusesASideConversationOfASubagent(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-subagent-source", 1, "none", &session.SessionHeaderMeta{
		Cwd: "/proj", ParentSession: "session-parent", Origin: session.OriginSubagent,
	})
	before := len(h.sessions.List())
	_, err := forkAt(h, SessionForkRequest{SessionID: source.ID(), Origin: "side"})
	remote := remoteErrorOf(t, err)
	if remote.Code != "gateway/bad-request" {
		t.Fatalf("error = %#v", remote)
	}
	if got := len(h.sessions.List()); got != before {
		t.Fatalf("sessions = %d, want %d", got, before)
	}
}

// TestForkValidatesBeforeTheMigrationPreflight ports "validates the request
// before the migration preflight reads storage". The numeric half of DSH's
// second request (`atSeq: 0.5`) is not expressible on the typed Go request
// (PARITY 偏差: an integral `*int` field), so the negative anchor is the sentinel.
func TestForkValidatesBeforeTheMigrationPreflight(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.statHook = func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		t.Error("unexpected metadata read")
		return nil, nil
	}
	for _, request := range []SessionForkRequest{
		{SessionID: "cold", AllowMigration: forkBoolPtr(false), Origin: "subagent"},
		{SessionID: "cold", AllowMigration: forkBoolPtr(false), AtSeq: forkIntPtr(-1)},
	} {
		_, err := forkAt(h, request)
		if remote := remoteErrorOf(t, err); remote.Code != "gateway/bad-request" {
			t.Fatalf("error = %#v", remote)
		}
	}
	if _, statNs, _, _, _ := store.calls(); statNs != 0 {
		t.Fatalf("stats = %d, want 0", statNs)
	}
}

// TestForkRejectsInvalidAnchorsBeforeReading ports "rejects invalid fork
// anchors before reading or creating a Session".
func TestForkRejectsInvalidAnchorsBeforeReading(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	for _, request := range []SessionForkRequest{
		{SessionID: "missing", AtSeq: forkIntPtr(-1)},
		{SessionID: "missing", Origin: "subagent"},
	} {
		_, err := forkAt(h, request)
		if remote := remoteErrorOf(t, err); remote.Code != "gateway/bad-request" {
			t.Fatalf("error = %#v", remote)
		}
	}
	if got := len(h.sessions.List()); got != 0 {
		t.Fatalf("sessions = %d, want 0", got)
	}
}

// TestForkCutsBeforeAnAbortedTurnEnd ports "cuts before an aborted turn/end and
// synthesizes a forked closer".
func TestForkCutsBeforeAnAbortedTurnEnd(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-aborted", 1, "aborted", nil)
	anchor := int(source.Seq()) - 2
	result, err := forkAt(h, SessionForkRequest{SessionID: source.ID(), AtSeq: &anchor})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	want := []string{
		"turn/start", "user/message", "turn/end",
		"turn/start", "user/message", "session/end-seed", "turn/end",
	}
	if got := forkEvents(child); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("child events = %v, want %v", got, want)
	}
	events := child.SnapshotEvents(0, session.SessionLogOffset(child.Seq()))
	closer := events[len(events)-1]
	var data map[string]any
	if err := closer.DecodeData(&data); err != nil {
		t.Fatal(err)
	}
	if reason, _ := data["reason"].(map[string]any); reason["kind"] != "forked" {
		t.Fatalf("closer = %s", jsonOf(t, data))
	}
}

// TestForkCutsInsideALiveOpenTurn ports "cuts exactly inside a live open turn
// and preserves the source".
func TestForkCutsInsideALiveOpenTurn(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-open", 1, "open", nil)
	boundary := int(source.Seq()) - 1
	result, err := forkAt(h, SessionForkRequest{SessionID: source.ID(), AtSeq: &boundary})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	want := []string{
		"turn/start", "user/message", "turn/end",
		"turn/start", "user/message", "session/end-seed", "turn/end",
	}
	if got := forkEvents(child); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("child events = %v, want %v", got, want)
	}
	events := child.SnapshotEvents(0, session.SessionLogOffset(child.Seq()))
	closer := events[len(events)-1]
	var data map[string]any
	if err := closer.DecodeData(&data); err != nil {
		t.Fatal(err)
	}
	if reason, _ := data["reason"].(map[string]any); reason["kind"] != "forked" {
		t.Fatalf("closer = %s", jsonOf(t, data))
	}
	if child.InheritedEventCount() != session.SessionLogOffset(boundary+1) {
		t.Fatalf("inherited = %d, want %d", child.InheritedEventCount(), boundary+1)
	}
	sourceTail := source.SnapshotEvents(0, session.SessionLogOffset(source.Seq()))
	if sourceTail[len(sourceTail)-1].Type != "user/message" {
		t.Fatalf("source tail = %s", sourceTail[len(sourceTail)-1].Type)
	}
}

// TestForkDoesNotExtendAnExplicitBoundary ports "does not extend an explicit
// boundary through standalone tail events".
func TestForkDoesNotExtendAnExplicitBoundary(t *testing.T) {
	h := newTestHost(t, Options{})
	composeSpecFactory(t, h)
	source := forkLiveAgent(t, h, "session-exact", 1, "none", nil)
	boundary := int(source.Seq()) - 1
	if _, err := source.Append("session/title", map[string]any{
		"title": "after boundary", "messageSeqs": []any{}, "source": map[string]any{"kind": "fallback"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	result, err := forkAt(h, SessionForkRequest{SessionID: source.ID(), AtSeq: &boundary})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	want := []string{"turn/start", "user/message", "turn/end", "session/end-seed"}
	if got := forkEvents(child); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("child events = %v, want %v", got, want)
	}
}

// TestForkRepairsAColdOpenStepCut ports "repairs a cold open-step cut without
// resuming its Agent".
func TestForkRepairsAColdOpenStepCut(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-cold-mid-turn", 1), coldEvents(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`,
		`{"type":"user/message","surfaceOp":"append","seq":2,"time":3,"data":{"id":"user-1","role":"user",`+
			`"content":[{"type":"text","text":"work"}],"source":{"kind":"user"}}}`,
		`{"type":"assistant/message","surfaceOp":"append","seq":3,"time":4,"data":{"stream":[],"turn":1,"step":1,`+
			`"message":{"id":"assistant-1","role":"assistant","content":[{"type":"tool-call","id":"cold-dangling",`+
			`"name":"read","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`,
		`{"type":"tool/call","seq":4,"time":5,"data":{"turn":1,"step":1,"callId":"cold-dangling","name":"read","arguments":"{}"}}`,
		`{"type":"step/end","seq":5,"time":6,"data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","seq":6,"time":7,"data":{"turn":1,"reason":{"kind":"error",`+
			`"error":{"message":"scheduler failed","code":"UNKNOWN"}}}}`,
	))
	result, err := forkAt(h, SessionForkRequest{SessionID: "session-cold-mid-turn", AtSeq: forkIntPtr(4)})
	if err != nil {
		t.Fatal(err)
	}
	if factory.resumeCount() != 0 {
		t.Fatalf("resumes = %d, want 0", factory.resumeCount())
	}
	child, ok := h.sessions.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child")
	}
	want := []string{
		"turn/start", "step/start", "user/message", "assistant/message",
		"tool/call", "session/end-seed", "tool/result", "step/end", "turn/end",
	}
	if got := forkEvents(child); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("child events = %v, want %v", got, want)
	}
	if child.InheritedEventCount() != 5 {
		t.Fatalf("inherited = %d, want 5", child.InheritedEventCount())
	}
	events := child.SnapshotEvents(0, session.SessionLogOffset(child.Seq()))
	resultEvent := events[len(events)-3]
	var data map[string]any
	if err := resultEvent.DecodeData(&data); err != nil {
		t.Fatal(err)
	}
	encoded := jsonOf(t, data)
	if !strings.Contains(encoded, `"code":"`+session.ToolOutcomeUnknown+`"`) ||
		!strings.Contains(encoded, `"callId":"cold-dangling"`) {
		t.Fatalf("tool result = %s", encoded)
	}
	if len(resultEvent.SourceEventSeqs) != 1 || resultEvent.SourceEventSeqs[0] != 4 {
		t.Fatalf("tool result sources = %v", resultEvent.SourceEventSeqs)
	}
	closer := events[len(events)-1]
	var closerData map[string]any
	if err := closer.DecodeData(&closerData); err != nil {
		t.Fatal(err)
	}
	if reason, _ := closerData["reason"].(map[string]any); reason["kind"] != "forked" {
		t.Fatalf("closer = %s", jsonOf(t, closerData))
	}
	messages, err := child.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	last := messages[len(messages)-1]
	if last.Source.Kind != llm.SourceTool || last.Source.CallID != "cold-dangling" {
		t.Fatalf("last derived message = %#v", last.Source)
	}
}

// forkUserMessage is DSH's `message(text)`.
func forkUserMessage(text string) llm.Message {
	return llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser},
	)
}

// forkUserTexts lists the derived user text blocks of one Session.
func forkUserTexts(t *testing.T, s *session.Session) []string {
	t.Helper()
	messages, err := s.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, message := range messages {
		if message.Role != llm.RoleUser {
			continue
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				out = append(out, block.Text)
			}
		}
	}
	return out
}

// TestForkExcludesTheNextUserInput ports "excludes the next user input when
// forking at %s" (a completed turn end, and the omitted default).
func TestForkExcludesTheNextUserInput(t *testing.T) {
	for _, anchor := range []string{"turn-end", "omitted"} {
		t.Run(anchor, func(t *testing.T) {
			h := newLoopHost(t, testImageLimits, nil)
			adapter := agentlooptestkit.NewMockAdapter(
				agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("reply")),
				agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("reply")),
				agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("reply")),
				agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("reply")),
			)
			if _, err := h.llm.RegisterAdapter(h.root, []string{"mock"}, adapter); err != nil {
				t.Fatal(err)
			}
			source, err := h.loop.Create("source",
				&agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := source.Followup(forkUserMessage("A")); err != nil {
				t.Fatal(err)
			}
			if err := source.WhenIdle(context.Background()); err != nil {
				t.Fatal(err)
			}
			sourceEvents := source.Session().SnapshotEvents(0, session.SessionLogOffset(source.Session().Seq()))
			boundary := int(sourceEvents[len(sourceEvents)-1].Seq)
			if anchor == "turn-end" {
				if err := source.Followup(forkUserMessage("B")); err != nil {
					t.Fatal(err)
				}
				if err := source.WhenIdle(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := source.Inbox().Append(agent.NextTurn, forkUserMessage("B")); err != nil {
					t.Fatal(err)
				}
			}
			original := source.Session().SnapshotEvents(0, session.SessionLogOffset(source.Session().Seq()))
			request := SessionForkRequest{SessionID: source.ID()}
			if anchor == "turn-end" {
				request.AtSeq = &boundary
			}
			result, err := forkAt(h.testHost, request)
			if err != nil {
				t.Fatal(err)
			}
			child, ok := h.agents.Get(result.SessionID)
			if !ok {
				t.Fatal("the fork published no child Agent")
			}
			requestCount := len(adapter.Requests())
			if err := child.Followup(forkUserMessage("C")); err != nil {
				t.Fatal(err)
			}
			if err := child.WhenIdle(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := forkUserTexts(t, child.Session()); strings.Join(got, ",") != "A,C" {
				t.Fatalf("child user texts = %v, want [A C]", got)
			}
			if got := len(adapter.Requests()) - requestCount; got != 1 {
				t.Fatalf("child requests = %d, want 1", got)
			}
			if child.Session().InheritedEventCount() != session.SessionLogOffset(boundary+1) {
				t.Fatalf("inherited = %d, want %d", child.Session().InheritedEventCount(), boundary+1)
			}
			after := source.Session().SnapshotEvents(0, session.SessionLogOffset(source.Session().Seq()))
			if len(after) != len(original) {
				t.Fatalf("source events = %d, want %d", len(after), len(original))
			}
			for index := range original {
				if after[index].Type != original[index].Type || after[index].Seq != original[index].Seq {
					t.Fatalf("source event %d changed", index)
				}
			}
		})
	}
}

// TestForkInheritsModelSelectionThroughTheCompletedTurn ports "inherits model
// selection through the completed turn and excludes later changes".
func TestForkInheritsModelSelectionThroughTheCompletedTurn(t *testing.T) {
	h := newLoopHost(t, testImageLimits, nil)
	source, err := h.loop.Create("session-routed",
		&agent.AgentOptions{Provider: "fixture", Model: "fixture-model"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := source.Session()
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("request/header", map[string]any{
		"header": map[string]any{"config": map[string]any{
			"provider": "inherited-provider", "model": "inherited-model", "reasoningEffort": "high",
		}},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	boundary, err := s.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	inherited := s.SnapshotEvents(0, session.SessionLogOffset(s.Seq()))
	if _, err := s.Append("session/title", map[string]any{
		"title": "Title after the selected turn", "messageSeqs": []any{}, "source": map[string]any{"kind": "user"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 2}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("request/header", map[string]any{
		"header": map[string]any{"config": map[string]any{
			"provider": "later-provider", "model": "later-model",
		}},
		"reason": "change",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("turn/end", map[string]any{
		"turn": 2, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	result, err := forkAt(h.testHost, SessionForkRequest{
		SessionID: source.ID(), AtSeq: forkIntPtr(int(boundary.Seq)),
	})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.agents.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork did not publish the child Agent")
	}
	prefix := child.Session().SnapshotEvents(0, child.Session().InheritedEventCount())
	if len(prefix) != len(inherited) {
		t.Fatalf("child prefix = %d events, want %d", len(prefix), len(inherited))
	}
	for index := range inherited {
		if prefix[index].Type != inherited[index].Type || prefix[index].Seq != inherited[index].Seq {
			t.Fatalf("child prefix %d = %s/%d", index, prefix[index].Type, prefix[index].Seq)
		}
	}
	current := child.Model().Current()
	if current == nil || current.Provider != "inherited-provider" ||
		current.Model != "inherited-model" || string(current.ReasoningEffort) != "high" {
		t.Fatalf("child model = %#v", current)
	}
}

// specWindowAdapter is the compaction fixture's routed adapter: the mock
// script plus the provider context window compaction resolves budgets from.
type specWindowAdapter struct {
	*agentlooptestkit.MockAdapter
	windows map[string]int
}

// ResolveModel echoes the model metadata with the provider window.
func (a *specWindowAdapter) ResolveModel(
	c context.Context, provider, model string,
) (llm.LlmResolvedModelInfo, error) {
	info, err := a.MockAdapter.ResolveModel(c, provider, model)
	if err != nil {
		return info, err
	}
	if window, ok := a.windows[provider]; ok {
		info.Context = &llm.LlmModelContext{ContextWindow: window}
	}
	return info, nil
}

// PrepareCall resolves the routed model so the window reaches the call.
func (a *specWindowAdapter) PrepareCall(
	c context.Context, provider, model string,
) (llm.PreparedAdapterCall, error) {
	if a.BeforePrepare != nil {
		a.BeforePrepare()
	}
	info, err := a.ResolveModel(c, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: a.Stream}, nil
}

// manualCompactionAgent is DSH's `command-compact` view of a live agent.
func manualCompactionAgent(live agent.Agent) compaction.ManualCompactAgentContext {
	options := compaction.CompactionAgentOptions{}
	if current := live.Options(); current != nil {
		options.Provider, options.Model = current.Provider, current.Model
	}
	return compaction.ManualCompactAgentContext{
		CompactionAgentContext: compaction.CompactionAgentContext{
			Session: live.Session(), Options: options,
		},
		RunMaintenance: live.RunMaintenance,
	}
}

// TestForkKeepsTheCompletedCompactionCheckpoint ports "keeps the completed
// manual compaction checkpoint when atSeq is omitted": the fork inherits the
// compacted prefix, its derived conversation matches the source, and the next
// request carries the checkpoint instead of the pre-compaction history.
func TestForkKeepsTheCompletedCompactionCheckpoint(t *testing.T) {
	h := newLoopHost(t, testImageLimits, nil)
	mount(t, h.root, tokenmeter.Plugin{}, nil)
	mount(t, h.root, &compactionbasic.Plugin{}, map[string]any{"auto": false})
	adapter := &specWindowAdapter{
		MockAdapter: agentlooptestkit.NewMockAdapter(
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("reply")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("continued")),
		),
		windows: map[string]int{"mock": 100000},
	}
	if _, err := h.llm.RegisterAdapter(h.root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	source, err := h.loop.Create("manual-compaction-source",
		&agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	originalPrompt := strings.Repeat("older conversation history ", 60)
	if err := source.Followup(forkUserMessage(originalPrompt)); err != nil {
		t.Fatal(err)
	}
	if err := source.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(h.root, compaction.Key)
	if !ok || service == nil {
		t.Fatal("the compaction service is unavailable")
	}
	engine, ok := service.(*compactionbasic.BasicCompactionEngine)
	if !ok {
		t.Fatalf("ctx.compaction is %T", service)
	}
	compactResult, err := engine.CompactNow(manualCompactionAgent(source), context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if compactResult == nil {
		t.Fatal("manual compaction returned no result")
	}
	compacted := source.Session().SnapshotEvents(0, session.SessionLogOffset(source.Session().Seq()))
	last := compacted[len(compacted)-1]
	if last.Type != "compaction/end" {
		t.Fatalf("last event = %s", last.Type)
	}
	var endData map[string]any
	if err := last.DecodeData(&endData); err != nil {
		t.Fatal(err)
	}
	if endData["turn"] != nil {
		t.Fatalf("compaction end turn = %#v", endData["turn"])
	}
	if err := source.Inbox().Append(agent.NextTurn, forkUserMessage("queued after compaction")); err != nil {
		t.Fatal(err)
	}
	result, err := forkAt(h.testHost, SessionForkRequest{SessionID: source.ID()})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := h.agents.Get(result.SessionID)
	if !ok {
		t.Fatal("the fork published no child Agent")
	}
	if child.Session().InheritedEventCount() != session.SessionLogOffset(len(compacted)) {
		t.Fatalf("inherited = %d, want %d", child.Session().InheritedEventCount(), len(compacted))
	}
	prefix := child.Session().SnapshotEvents(0, child.Session().InheritedEventCount())
	for index := range compacted {
		if prefix[index].Type != compacted[index].Type || prefix[index].Seq != compacted[index].Seq {
			t.Fatalf("child prefix %d = %s/%d, want %s/%d", index,
				prefix[index].Type, prefix[index].Seq, compacted[index].Type, compacted[index].Seq)
		}
	}
	sourceMessages, err := source.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	childMessages, err := child.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if jsonOf(t, sourceMessages) != jsonOf(t, childMessages) {
		t.Fatal("the child derived a different conversation from the source")
	}
	if err := child.Followup(forkUserMessage("continue from checkpoint")); err != nil {
		t.Fatal(err)
	}
	if err := child.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	requests := adapter.Requests()
	requestText := jsonOf(t, requests[len(requests)-1].Messages)
	if !strings.Contains(requestText, "checkpoint") {
		t.Fatalf("request has no checkpoint: %s", requestText)
	}
	if !strings.Contains(requestText, "continue from checkpoint") {
		t.Fatal("request has no follow-up")
	}
	if strings.Contains(requestText, originalPrompt) {
		t.Fatal("request still carries the pre-compaction history")
	}
	if strings.Contains(requestText, "queued after compaction") {
		t.Fatal("request carries the queued input")
	}
}
