// Port of DSH packages/api/session-controller/tests/session-presets.host.spec.ts
// (36 cases): Session creation, blank-Session reuse, and Agent preset identity
// through `session.create`.
//
// The fixture differences are structural (PARITY):
//   - DSH stubs `ctx.agentPresets` and `ctx.sessionPersistence`; here the real
//     `agent-preset-registry`, a real Loader row declaring each preset, the real
//     Agent Loop factory and the scripted `specPersistence` run instead.
//   - DSH's `agentPresets.select` spy is a Go seam
//     (`ApiSessionAgentController.selectPreset`) because the concrete Go
//     registry cannot be substituted for: the spec's `locked` option answers
//     `agent-preset/locked` through it, and every other case forwards to the
//     real registry, whose `agent-preset/selected` event is the `selections`
//     record.
//   - DSH's `workspaceRegistry` provide fixture is the Go seam
//     (`SessionCommandController.workspaceTarget`) for the same reason.
//   - `resumed` records the write opens the real resume performs, which is the
//     only externally visible trace of the fixture's `resume()`.

package sessioncontroller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	presets "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// presetCall is one recorded `agentPresets.select` invocation.
type presetCall struct {
	sessionID   session.SessionID
	agentPreset string
}

// presetOptions are DSH's `HarnessOptions`.
type presetOptions struct {
	// roster is the declared preset set; the first is the default. Nil
	// composes no roster.
	roster []string
	// broken names declared presets whose composition cannot activate.
	broken []string
	// locked names live Sessions whose preset switch the roster refuses as
	// already started.
	locked []session.SessionID
	// persistence is the scripted store the cold path reads.
	persistence *specPersistence
	// workspace overrides the Workspace served to `workspaceId` requests.
	workspace *presetWorkspace
}

// presetHost is DSH's `harness()`: the real Host with a roster, a recorded
// selection list and the cold-path traces.
type presetHost struct {
	*loopHost
	roster   []string
	store    *specPersistence
	presets  *presets.AgentPresetRegistry
	dir      string
	locked   map[session.SessionID]bool
	mu       sync.Mutex
	resumed  []session.SessionID
	selected []presetCall

	// selectGate runs before every preset switch; the concurrency cases hold
	// one switch open through it.
	selectGate func(target string)
	// openHook replaces the scripted store's open behaviour for one case.
	openHook func(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error)
}

// presetRoster composes the fixture: the model-loop Host, a real Loader and
// Agent preset registry, and one declared preset per roster entry.
func presetRoster(t *testing.T, options presetOptions) *presetHost {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := options.persistence
	if store == nil {
		store = newSpecPersistence()
	}
	h := &presetHost{loopHost: newLoopHost(t, testImageLimits, store), roster: options.roster, store: store, dir: dir,
		locked: map[session.SessionID]bool{}}
	for _, id := range options.locked {
		h.locked[id] = true
	}
	h.controller.commands.defaultCwd = dir
	// DSH's harness records every resume the fixture performs; the only
	// externally visible trace of the real resume is its write open.
	h.store.openHook = func(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
		if h.openHook != nil {
			return h.openHook(ctx, id, access)
		}
		if access == sessionpersistence.AccessWrite {
			h.mu.Lock()
			h.resumed = append(h.resumed, id)
			h.mu.Unlock()
		}
		return h.store.openStored(id, access)
	}
	if options.workspace != nil {
		target := options.workspace
		h.controller.commands.workspaceTarget = func(id string) (apiSessionWorkspaceTarget, bool) {
			if string(target.id) != id {
				return apiSessionWorkspaceTarget{}, false
			}
			return apiSessionWorkspaceTarget{Workspace: target, Archived: target.archived}, true
		}
	}
	if len(h.roster) == 0 {
		return h
	}
	if _, _, err := loader.Start(h.root, loader.Options{
		Lookup:   func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	}); err != nil {
		t.Fatal(err)
	}
	mount(t, h.root, &presets.Plugin{}, map[string]any{"default": h.roster[0]})
	service, ok := cordis.Get(h.root, presets.Key)
	if !ok || service == nil {
		t.Fatal("agentPresets service is missing")
	}
	h.presets = service
	for _, id := range h.roster {
		var plugins any = []any{}
		for _, broken := range options.broken {
			if broken == id {
				// A composition that is not a top-level list is the
				// registry's own activation failure.
				plugins = map[string]any{}
			}
		}
		// The Go seam for DSH's `presets.select` spy: the `locked` set answers
		// the registry's own refusal, everything else runs the real selection.
		mount(t, h.root, &declarePreset{definition: presets.PresetDefinition{ID: id, Plugins: plugins}}, nil)
	}
	h.controller.agents.selectPreset = func(live agent.Agent, target string) (string, error) {
		if h.selectGate != nil {
			h.selectGate(target)
		}
		if h.locked[live.ID()] {
			return "", gateway.NewRemoteError(presets.ErrLocked, "This session has already started",
				map[string]any{"sessionId": string(live.ID()), "agentPreset": target})
		}
		selected, err := h.presets.Select(live, target)
		if err != nil {
			return "", err
		}
		h.mu.Lock()
		h.selected = append(h.selected, presetCall{sessionID: live.ID(), agentPreset: selected})
		h.mu.Unlock()
		return selected, nil
	}
	return h
}

// openStored is the scripted store's default open for one access mode.
func (p *specPersistence) openStored(id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	p.mu.Lock()
	stored := p.sessions[id]
	p.mu.Unlock()
	if stored == nil {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return &specHandle{store: p, id: id, access: access}, nil
}

// presetLiveAgent is the plain Agent shape a fixture-published Agent needs:
// identity, Session, status and a scoped context the preset can bind to.
type presetLiveAgent struct {
	id      session.SessionID
	session *session.Session
	status  agent.AgentStatus
	ctx     cordis.Context
}

func (a *presetLiveAgent) ID() session.SessionID          { return a.id }
func (a *presetLiveAgent) Session() *session.Session      { return a.session }
func (a *presetLiveAgent) Status() agent.AgentStatus      { return a.status }
func (a *presetLiveAgent) Options() *agent.AgentOptions   { return &agent.AgentOptions{} }
func (a *presetLiveAgent) Model() agent.Model             { return nil }
func (a *presetLiveAgent) Inbox() agent.Inbox             { return nil }
func (a *presetLiveAgent) Ctx() cordis.Context            { return a.ctx }
func (a *presetLiveAgent) WhenIdle(context.Context) error { return nil }
func (a *presetLiveAgent) Cancel(session.AgentCancelCause, *agent.CancelOptions) error {
	return nil
}
func (a *presetLiveAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, errors.New("unexpected maintenance")
}
func (a *presetLiveAgent) Send(llm.Message, agent.InboxTarget, bool) error { return nil }
func (a *presetLiveAgent) Followup(llm.Message) error                      { return nil }
func (a *presetLiveAgent) Steer(llm.Message) error                         { return nil }
func (a *presetLiveAgent) Inject(llm.Message) error                        { return nil }

// presetWorkspace is DSH's `{id, path, sessionIds, attachSession}` fixture: a
// Workspace whose members and archived set the spec controls.
type presetWorkspace struct {
	id       workspace.WorkspaceID
	path     string
	members  []session.SessionID
	archived []session.SessionID
	attached []session.SessionID
	mu       sync.Mutex
}

func (w *presetWorkspace) ID() workspace.WorkspaceID { return w.id }
func (w *presetWorkspace) Path() string              { return w.path }
func (w *presetWorkspace) Title() string             { return string(w.id) }
func (w *presetWorkspace) CreatedAt() string         { return "2026-01-01T00:00:00.000Z" }
func (w *presetWorkspace) UpdatedAt() string         { return "2026-01-01T00:00:00.000Z" }
func (w *presetWorkspace) SessionIDs() []session.SessionID {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]session.SessionID(nil), w.members...)
}
func (w *presetWorkspace) GetSessionHeaders() []session.SessionHeader { return nil }
func (w *presetWorkspace) SetTitle(string) error                      { return nil }
func (w *presetWorkspace) AttachSession(id session.SessionID) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.attached = append(w.attached, id)
	return nil
}
func (w *presetWorkspace) InsertSessionBefore(session.SessionID, session.SessionID) error { return nil }
func (w *presetWorkspace) DetachSession(session.SessionID) error                          { return nil }
func (w *presetWorkspace) Status() workspace.Status                                       { return workspace.StatusOK }

// create runs one `session/create` request.
func (h *presetHost) create(request SessionCreateRequest) (SessionCreateValue, error) {
	return h.controller.Create(nil, request)
}

// createAt runs one `session/create` for the fixture directory.
func (h *presetHost) createAt(id, agentPreset string) (SessionCreateValue, error) {
	cwd := h.dir
	return h.create(SessionCreateRequest{SessionID: session.SessionID(id), Cwd: &cwd, AgentPreset: agentPreset})
}

// presetOf reads the preset a Session currently runs ("" = none, ok=false the
// Session is not attached).
func (h *presetHost) presetOf(id string) (string, bool) {
	s, ok := h.sessions.Get(session.SessionID(id))
	if !ok {
		return "", false
	}
	if h.presets == nil {
		return "", true
	}
	if value := h.presets.PresetForSession(s); value != nil {
		return *value, true
	}
	return "", true
}

// selectedEvents lists the `agent-preset/selected` payloads of one Session.
func (h *presetHost) selectedEvents(id string) []string {
	s, ok := h.sessions.Get(session.SessionID(id))
	if !ok {
		return nil
	}
	out := []string{}
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type != presets.SelectedEventType {
			continue
		}
		data, err := session.DecodeData[presets.SelectedData](event)
		if err != nil {
			continue
		}
		out = append(out, data.AgentPreset)
	}
	return out
}

// selections lists the recorded `agentPresets.select` calls.
func (h *presetHost) selectionCalls() []presetCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]presetCall(nil), h.selected...)
}

// resumedIDs lists the identities whose writer the fixture acquired.
func (h *presetHost) resumedIDs() []session.SessionID {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]session.SessionID(nil), h.resumed...)
}

// agentIDs lists the live Agent identities.
func (h *presetHost) agentIDs() []string {
	out := []string{}
	for _, live := range h.agents.List() {
		out = append(out, string(live.ID()))
	}
	return out
}

// headerCwd reads one live Session's recorded directory.
func (h *presetHost) headerCwd(id string) (string, bool) {
	live, ok := h.agents.Get(session.SessionID(id))
	if !ok {
		return "", false
	}
	return live.Session().Header().Cwd, true
}

// presetSelectionEvent builds one stored `agent-preset/selected` event.
func presetSelectionEvent(seq int, agentPreset string) session.SessionEvent {
	return storedEvent(seq, "agent-preset/selected", `{"agentPreset":"`+agentPreset+`"}`)
}

// storedEvent builds one stored event line with its sequence and payload.
func storedEvent(seq int, eventType, data string) session.SessionEvent {
	line := `{"type":"` + eventType + `","seq":` + strconv.Itoa(seq) + `,"time":1,"data":` + data + `}`
	value, err := sf.ParseJSON([]byte(line))
	if err != nil {
		panic(err)
	}
	event, err := session.EventFromValue(value)
	if err != nil {
		panic(err)
	}
	return event
}

// storedModelSelection is DSH's `modelSelection(seq)` fixture event.
func storedModelSelection(seq int) session.SessionEvent {
	return storedEvent(seq, "model/selection", `{"provider":"test","model":"test-model"}`)
}

// storedCompletedTurn is DSH's `completedTurn(seq)` fixture: one completed turn.
func storedCompletedTurn(seq int) []session.SessionEvent {
	return []session.SessionEvent{
		storedEvent(seq, "turn/start", `{"turn":1}`),
		storedEvent(seq+1, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
	}
}

// storedHeaderOf is DSH's `storedHeader(id, cwd, extra)`.
func storedHeaderOf(id, cwd string, agentPreset string) session.SessionHeader {
	header := session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 1,
		Cwd: cwd, IsSeeded: false,
	}
	if agentPreset != "" {
		header.AgentPreset = agentPreset
	}
	return header
}

// putStored stores one Session body the cold path serves.
func (h *presetHost) putStored(id, cwd, agentPreset string, events ...session.SessionEvent) {
	h.store.put(storedHeaderOf(id, cwd, agentPreset), events)
}

// presetErrorCode reads the Remote failure code of one error.
func presetErrorCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected a failure, got nil")
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("expected a Remote failure, got %v", err)
	}
	return remote.Code
}

// TestPresetCreateRecordsTheCanonicalProjectDirectory ports "session.create
// Agent preset identity records the canonical spelling of the requested project
// directory".
func TestPresetCreateRecordsTheCanonicalProjectDirectory(t *testing.T) {
	h := presetRoster(t, presetOptions{roster: []string{"standard"}})
	real := filepath.Join(h.dir, "real")
	link := filepath.Join(h.dir, "link")
	if err := os.Mkdir(real, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := h.create(SessionCreateRequest{
		SessionID: "canonical", Cwd: &link,
	}); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := h.headerCwd("canonical"); !ok || got != want {
		t.Fatalf("header cwd = %q ok=%v, want %q", got, ok, want)
	}
	// The same request names that Session again; another directory does not,
	// whether or not it exists.
	again, err := h.create(SessionCreateRequest{SessionID: "canonical", Cwd: &link})
	if err != nil || again.SessionID != "canonical" {
		t.Fatalf("second create = %+v err=%v", again, err)
	}
	missing := filepath.Join(h.dir, "missing")
	if _, err := h.create(SessionCreateRequest{SessionID: "canonical", Cwd: &missing}); err == nil {
		t.Fatal("another directory was accepted")
	} else {
		remote := remoteErrorOf(t, err)
		if remote.Code != "session/conflict" || remote.Details["existingCwd"] != want {
			t.Fatalf("error = %#v", remote)
		}
	}
	if ids := h.agentIDs(); len(ids) != 1 || ids[0] != "canonical" {
		t.Fatalf("agents = %v", ids)
	}
}

// TestPresetCreateRecordsTheRequestedPreset ports "records the requested preset
// on the Session header", "records the roster default when the caller names no
// preset", "rejects an unknown preset" and "leaves the header preset-less when
// no roster is composed".
func TestPresetCreateRecordsTheRequestedPreset(t *testing.T) {
	h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
	if _, err := h.createAt("s1", "minimal"); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.presetOf("s1"); got != "minimal" {
		t.Fatalf("s1 preset = %q, want minimal", got)
	}
	if _, err := h.createAt("s2", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.presetOf("s2"); got != "standard" {
		t.Fatalf("s2 preset = %q, want the roster default", got)
	}
	if _, err := h.createAt("s3", "nope"); presetErrorCode(t, err) != presets.ErrNotFound {
		t.Fatalf("unknown preset error = %v", err)
	}
}

// TestPresetCreateLeavesTheHeaderPresetLessWithoutARoster ports "leaves the
// header preset-less when no roster is composed".
func TestPresetCreateLeavesTheHeaderPresetLessWithoutARoster(t *testing.T) {
	h := presetRoster(t, presetOptions{})
	if _, err := h.createAt("s6", ""); err != nil {
		t.Fatal(err)
	}
	live, ok := h.agents.Get("s6")
	if !ok {
		t.Fatal("the Session is not live")
	}
	if live.Session().Header().AgentPreset != "" {
		t.Fatalf("header preset = %q, want none", live.Session().Header().AgentPreset)
	}
}

// TestPresetReuseRecomposesABlankSession ports "recomposes a blank Session under
// the default when the caller names no preset", "recomposes a blank Session
// under the named preset", "keeps a blank Session that already runs the
// requested preset", "validates the requested preset before touching the blank
// Session" and "keeps the blank Session unchanged when the requested preset
// fails to activate".
func TestPresetReuseRecomposesABlankSession(t *testing.T) {
	t.Run("under the default", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		if _, err := h.createAt("draft", "minimal"); err != nil {
			t.Fatal(err)
		}
		reused, err := h.createAt("draft", "")
		if err != nil {
			t.Fatal(err)
		}
		if reused.SessionID != "draft" || reused.AgentPreset != "standard" {
			t.Fatalf("reuse = %+v", reused)
		}
		if calls := h.selectionCalls(); len(calls) != 1 || calls[0].agentPreset != "standard" {
			t.Fatalf("selections = %+v", calls)
		}
		if got, _ := h.presetOf("draft"); got != "standard" {
			t.Fatalf("preset = %q", got)
		}
	})
	t.Run("under the named preset", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		if _, err := h.createAt("draft", ""); err != nil {
			t.Fatal(err)
		}
		reused, err := h.createAt("draft", "minimal")
		if err != nil {
			t.Fatal(err)
		}
		if reused.AgentPreset != "minimal" {
			t.Fatalf("reuse = %+v", reused)
		}
		if calls := h.selectionCalls(); len(calls) != 1 || calls[0].agentPreset != "minimal" {
			t.Fatalf("selections = %+v", calls)
		}
	})
	t.Run("keeps one already running the preset", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		if _, err := h.createAt("draft", ""); err != nil {
			t.Fatal(err)
		}
		live, ok := h.agents.Get("draft")
		if !ok {
			t.Fatal("the Session is not live")
		}
		if _, err := live.Session().Append("agent-preset/selected",
			map[string]any{"agentPreset": "minimal"}, nil); err != nil {
			t.Fatal(err)
		}
		reused, err := h.createAt("draft", "minimal")
		if err != nil {
			t.Fatal(err)
		}
		if reused.AgentPreset != "minimal" {
			t.Fatalf("reuse = %+v", reused)
		}
		if calls := h.selectionCalls(); len(calls) != 0 {
			t.Fatalf("selections = %+v, want none", calls)
		}
	})
	t.Run("validates before touching", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		if _, err := h.createAt("draft", "minimal"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.createAt("draft", "deleted"); presetErrorCode(t, err) != presets.ErrNotFound {
			t.Fatalf("error = %v", err)
		}
		if calls := h.selectionCalls(); len(calls) != 0 {
			t.Fatalf("selections = %+v, want none", calls)
		}
		if got, _ := h.presetOf("draft"); got != "minimal" {
			t.Fatalf("preset = %q, want minimal", got)
		}
	})
	t.Run("keeps the Session when activation fails", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "broken"}, broken: []string{"broken"}})
		if _, err := h.createAt("draft", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.createAt("draft", "broken"); presetErrorCode(t, err) != presets.ErrInvalid {
			t.Fatalf("error = %v, want agent-preset/invalid", err)
		}
		if calls := h.selectionCalls(); len(calls) != 0 {
			t.Fatalf("selections = %+v, want none", calls)
		}
		if got, _ := h.presetOf("draft"); got != "standard" {
			t.Fatalf("preset = %q, want standard", got)
		}
	})
}

// TestPresetReuseCreatesInsteadOfReusingAStartedSession ports "creates a new
// Session instead of reusing one that has started" and "creates a new Session
// when a turn starts before the preset switch".
func TestPresetReuseCreatesInsteadOfReusingAStartedSession(t *testing.T) {
	t.Run("already started", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		if _, err := h.createAt("talk", "minimal"); err != nil {
			t.Fatal(err)
		}
		live, ok := h.agents.Get("talk")
		if !ok {
			t.Fatal("the Session is not live")
		}
		if _, err := live.Session().Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := live.Session().Append("turn/end", map[string]any{
			"turn": 1, "reason": map[string]any{"kind": "completed"},
		}, nil); err != nil {
			t.Fatal(err)
		}
		created, err := h.createAt("talk", "")
		if err != nil {
			t.Fatal(err)
		}
		if created.SessionID == "talk" || created.AgentPreset != "standard" {
			t.Fatalf("create = %+v", created)
		}
		if calls := h.selectionCalls(); len(calls) != 0 {
			t.Fatalf("selections = %+v, want none", calls)
		}
		if got, _ := h.presetOf("talk"); got != "minimal" {
			t.Fatalf("original preset = %q, want minimal", got)
		}
	})
	t.Run("turn starts before the switch", func(t *testing.T) {
		h := presetRoster(t, presetOptions{
			roster: []string{"standard", "minimal"}, locked: []session.SessionID{"racing"},
		})
		if _, err := h.createAt("racing", "minimal"); err != nil {
			t.Fatal(err)
		}
		created, err := h.createAt("racing", "")
		if err != nil {
			t.Fatal(err)
		}
		if created.SessionID == "racing" {
			t.Fatalf("create = %+v, want a minted identity", created)
		}
	})
}

// TestPresetReuseSerializesConcurrentCalls ports "serializes concurrent reuse of
// one Session in request order", "claims one Session in arrival order when an
// earlier preset resolves later" and "shares one creation between concurrent
// callers of a new identity".
func TestPresetReuseSerializesConcurrentCalls(t *testing.T) {
	t.Run("request order", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		if _, err := h.createAt("draft", ""); err != nil {
			t.Fatal(err)
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		h.selectGate = func(target string) {
			if target == "minimal" {
				once.Do(func() { close(entered) })
				<-release
			}
		}
		type outcome struct {
			value SessionCreateValue
			err   error
		}
		firstDone := make(chan outcome, 1)
		secondDone := make(chan outcome, 1)
		go func() {
			value, err := h.createAt("draft", "minimal")
			firstDone <- outcome{value, err}
		}()
		<-entered
		go func() {
			value, err := h.createAt("draft", "")
			secondDone <- outcome{value, err}
		}()
		close(release)
		first, second := <-firstDone, <-secondDone
		if first.err != nil || first.value.SessionID != "draft" {
			t.Fatalf("first = %+v err=%v", first.value, first.err)
		}
		if second.err != nil || second.value.SessionID != "draft" || second.value.AgentPreset != "standard" {
			t.Fatalf("second = %+v err=%v", second.value, second.err)
		}
		calls := h.selectionCalls()
		if len(calls) != 2 || calls[0].agentPreset != "minimal" || calls[1].agentPreset != "standard" {
			t.Fatalf("selections = %+v", calls)
		}
		if got, _ := h.presetOf("draft"); got != "standard" {
			t.Fatalf("preset = %q", got)
		}
	})
	t.Run("arrival order when a preset resolves later", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		if _, err := h.createAt("draft", ""); err != nil {
			t.Fatal(err)
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		real := h.presets.Resolve
		h.controller.agents.resolvePreset = func(id string) (presets.AgentPreset, error) {
			if id == "minimal" {
				once.Do(func() { close(entered) })
				<-release
			}
			return real(id)
		}
		type outcome struct {
			value SessionCreateValue
			err   error
		}
		firstDone := make(chan outcome, 1)
		secondDone := make(chan outcome, 1)
		go func() {
			value, err := h.createAt("draft", "minimal")
			firstDone <- outcome{value, err}
		}()
		<-entered
		go func() {
			value, err := h.createAt("draft", "")
			secondDone <- outcome{value, err}
		}()
		time.Sleep(20 * time.Millisecond)
		close(release)
		first, second := <-firstDone, <-secondDone
		if first.err != nil || first.value.AgentPreset != "minimal" {
			t.Fatalf("first = %+v err=%v", first.value, first.err)
		}
		if second.err != nil || second.value.AgentPreset != "standard" {
			t.Fatalf("second = %+v err=%v", second.value, second.err)
		}
		calls := h.selectionCalls()
		if len(calls) != 2 || calls[0].agentPreset != "minimal" || calls[1].agentPreset != "standard" {
			t.Fatalf("selections = %+v", calls)
		}
		if got, _ := h.presetOf("draft"); got != "standard" {
			t.Fatalf("preset = %q", got)
		}
	})
	t.Run("shared creation", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		results := make(chan SessionCreateValue, 2)
		failures := make(chan error, 2)
		for range 2 {
			go func() {
				value, err := h.createAt("fresh", "")
				results <- value
				failures <- err
			}()
		}
		for range 2 {
			if err := <-failures; err != nil {
				t.Fatal(err)
			}
			if value := <-results; value.SessionID != "fresh" {
				t.Fatalf("create = %+v", value)
			}
		}
		if ids := h.agentIDs(); len(ids) != 1 || ids[0] != "fresh" {
			t.Fatalf("agents = %v", ids)
		}
	})
}

// TestPresetReuseRefusesAnotherDirectory ports "refuses a Session in another
// directory" and "refuses a Session in another directory before resolving the
// requested preset".
func TestPresetReuseRefusesAnotherDirectory(t *testing.T) {
	h := presetRoster(t, presetOptions{roster: []string{"standard"}})
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.create(SessionCreateRequest{SessionID: "other", Cwd: &elsewhere}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.createAt("other", ""); err == nil {
		t.Fatal("the other directory was accepted")
	} else {
		remote := remoteErrorOf(t, err)
		if remote.Code != "session/conflict" || remote.Details["existingCwd"] != elsewhere {
			t.Fatalf("error = %#v", remote)
		}
	}
	if _, err := h.createAt("other", "nope"); err == nil {
		t.Fatal("another directory was accepted before resolving the preset")
	} else {
		remote := remoteErrorOf(t, err)
		if remote.Code != "session/conflict" || remote.Details["sessionId"] != "other" {
			t.Fatalf("error = %#v", remote)
		}
	}
	if ids := h.agentIDs(); len(ids) != 1 || ids[0] != "other" {
		t.Fatalf("agents = %v", ids)
	}
}

// TestPresetReuseLeavesASubagentIdentityToRouting ports "leaves a subagent
// identity to subagent routing".
func TestPresetReuseLeavesASubagentIdentityToRouting(t *testing.T) {
	h := presetRoster(t, presetOptions{roster: []string{"standard"}})
	if _, err := h.sessions.Create(h.root, "child", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: h.dir, ParentSession: "parent", Origin: session.OriginSubagent},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.createAt("child", ""); presetErrorCode(t, err) != "session/agent-busy" {
		t.Fatalf("error = %v", err)
	}
}

// TestPresetReuseWithoutARoster ports "reuses a preset-less blank Session
// unchanged when no roster is composed" and "explains why a preset-less Session
// cannot be adopted under one".
func TestPresetReuseWithoutARoster(t *testing.T) {
	t.Run("reuses unchanged", func(t *testing.T) {
		h := presetRoster(t, presetOptions{})
		if _, err := h.createAt("s5", ""); err != nil {
			t.Fatal(err)
		}
		reused, err := h.createAt("s5", "")
		if err != nil {
			t.Fatal(err)
		}
		if reused.SessionID != "s5" {
			t.Fatalf("reuse = %+v", reused)
		}
		live, _ := h.agents.Get("s5")
		if live.Session().Header().AgentPreset != "" {
			t.Fatalf("header preset = %q", live.Session().Header().AgentPreset)
		}
	})
	t.Run("cannot adopt under one", func(t *testing.T) {
		h := presetRoster(t, presetOptions{})
		if _, err := h.createAt("s7", ""); err != nil {
			t.Fatal(err)
		}
		_, err := h.createAt("s7", "standard")
		remote := remoteErrorOf(t, err)
		if remote.Code != "agent-preset/conflict" {
			t.Fatalf("error = %#v", remote)
		}
		if remote.Details["sessionId"] != "s7" || remote.Details["requestedPreset"] != "standard" {
			t.Fatalf("details = %#v", remote.Details)
		}
		if _, present := remote.Details["existingPreset"]; present {
			t.Fatalf("details carry an existingPreset: %#v", remote.Details)
		}
		want := `the deployment composes no agent preset roster, so session "s7" cannot run preset "standard"`
		if remote.Message != want {
			t.Fatalf("message = %q", remote.Message)
		}
	})
}

// TestPresetStoredBlankSessionResumes ports the `session.create reuse of a
// stored blank Session` block: resume, recorded preset reconciliation, refusal
// and replacement.
func TestPresetStoredBlankSessionResumes(t *testing.T) {
	t.Run("canonical spelling of a symlinked request", func(t *testing.T) {
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		real := filepath.Join(base, "real")
		link := filepath.Join(base, "link")
		if err := os.Mkdir(real, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.putStored("linked-draft", real, "", storedModelSelection(0))
		if _, err := h.create(SessionCreateRequest{SessionID: "linked-draft", Cwd: &link}); err != nil {
			t.Fatal(err)
		}
		if resumed := h.resumedIDs(); len(resumed) != 1 || resumed[0] != "linked-draft" {
			t.Fatalf("resumed = %v", resumed)
		}
	})
	t.Run("stale recorded preset", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		h.putStored("stale-draft", h.dir, "liangshen", storedModelSelection(0))
		reused, err := h.create(SessionCreateRequest{SessionID: "stale-draft", Cwd: &h.dir})
		if err != nil {
			t.Fatal(err)
		}
		if reused.AgentPreset != "standard" {
			t.Fatalf("reuse = %+v", reused)
		}
		if events := h.selectedEvents("stale-draft"); len(events) != 1 || events[0] != "standard" {
			t.Fatalf("selected events = %v", events)
		}
	})
	t.Run("previous choice still declared", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		h.putStored("picked-draft", h.dir, "standard", presetSelectionEvent(0, "minimal"))
		reused, err := h.create(SessionCreateRequest{SessionID: "picked-draft", Cwd: &h.dir})
		if err != nil {
			t.Fatal(err)
		}
		if reused.AgentPreset != "standard" {
			t.Fatalf("reuse = %+v", reused)
		}
		if events := h.selectedEvents("picked-draft"); len(events) != 2 ||
			events[0] != "minimal" || events[1] != "standard" {
			t.Fatalf("selected events = %v", events)
		}
	})
	t.Run("named recorded preset", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		h.putStored("restored-draft", h.dir, "standard", presetSelectionEvent(0, "minimal"))
		reused, err := h.create(SessionCreateRequest{
			SessionID: "restored-draft", Cwd: &h.dir, AgentPreset: "minimal",
		})
		if err != nil {
			t.Fatal(err)
		}
		if reused.AgentPreset != "minimal" {
			t.Fatalf("reuse = %+v", reused)
		}
		if events := h.selectedEvents("restored-draft"); len(events) != 1 || events[0] != "minimal" {
			t.Fatalf("selected events = %v", events)
		}
	})
	t.Run("named preset no longer declared", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.putStored("gone-draft", h.dir, "liangshen", storedModelSelection(0))
		_, err := h.create(SessionCreateRequest{SessionID: "gone-draft", Cwd: &h.dir, AgentPreset: "liangshen"})
		remote := remoteErrorOf(t, err)
		if remote.Code != presets.ErrNotFound {
			t.Fatalf("error = %#v", remote)
		}
		if available, _ := remote.Details["available"].([]string); len(available) != 1 || available[0] != "standard" {
			t.Fatalf("details = %#v", remote.Details)
		}
		if resumed := h.resumedIDs(); len(resumed) != 0 {
			t.Fatalf("resumed = %v, want none", resumed)
		}
		if ids := h.agentIDs(); len(ids) != 0 {
			t.Fatalf("agents = %v, want none", ids)
		}
	})
	t.Run("started stored Session", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.store.put(storedHeaderOf("stored-talk", h.dir, "liangshen"), storedCompletedTurn(0))
		created, err := h.create(SessionCreateRequest{SessionID: "stored-talk", Cwd: &h.dir})
		if err != nil {
			t.Fatal(err)
		}
		if created.SessionID == "stored-talk" || created.AgentPreset != "standard" {
			t.Fatalf("create = %+v", created)
		}
		if resumed := h.resumedIDs(); len(resumed) != 0 {
			t.Fatalf("resumed = %v, want none", resumed)
		}
	})
	t.Run("held by another owner", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.store.put(storedHeaderOf("held-draft", h.dir, "standard"), []session.SessionEvent{storedModelSelection(0)})
		h.openHook = func(_ context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
			if access == sessionpersistence.AccessWrite {
				return nil, &sessionpersistence.SessionAlreadyOwnedError{SessionID: id}
			}
			return h.store.openStored(id, access)
		}
		created, err := h.create(SessionCreateRequest{SessionID: "held-draft", Cwd: &h.dir})
		if err != nil {
			t.Fatal(err)
		}
		if created.SessionID == "held-draft" {
			t.Fatalf("create = %+v, want a minted identity", created)
		}
		if _, attached := h.sessions.Get("held-draft"); attached {
			t.Fatal("the held Session was attached")
		}
	})
	t.Run("published by another resume", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		h.store.put(storedHeaderOf("contended-draft", h.dir, "minimal"), []session.SessionEvent{storedModelSelection(0)})
		h.openHook = func(_ context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
			if access != sessionpersistence.AccessWrite {
				return h.store.openStored(id, access)
			}
			// This resume publishes the Agent it builds from the stored body,
			// then loses the writer race, as DSH's `publish()` does.
			record := h.store.stored(id)
			prepared, err := h.sessions.PrepareRestored(id, session.RestoredSessionOptions{
				Seed: append([]session.SessionEvent(nil), record.events...), Meta: record.header,
				EventState: session.SeedDetached,
			})
			if err != nil {
				t.Fatalf("prepare: %v", err)
			}
			detach, err := h.sessions.Enter(prepared)
			if err != nil {
				t.Fatalf("enter: %v", err)
			}
			t.Cleanup(detach)
			if err := h.sessions.Announce(prepared); err != nil {
				t.Fatalf("announce: %v", err)
			}
			scoped, err := scope.CreateScope(h.root, prepared, nil)
			if err != nil {
				t.Fatalf("scope: %v", err)
			}
			t.Cleanup(func() { _ = scoped.Dispose() })
			if _, err := h.agents.Register(h.root, &presetLiveAgent{
				id: id, session: prepared, status: agent.StatusIdle, ctx: scoped.Ctx,
			}); err != nil {
				t.Fatalf("register: %v", err)
			}
			return nil, &sessionpersistence.SessionAlreadyOwnedError{SessionID: id}
		}
		reused, err := h.create(SessionCreateRequest{SessionID: "contended-draft", Cwd: &h.dir})
		if err != nil {
			t.Fatal(err)
		}
		if reused.AgentPreset != "standard" {
			t.Fatalf("reuse = %+v", reused)
		}
		if calls := h.selectionCalls(); len(calls) != 1 || calls[0].agentPreset != "standard" {
			t.Fatalf("selections = %+v", calls)
		}
		if got, _ := h.presetOf("contended-draft"); got != "standard" {
			t.Fatalf("preset = %q", got)
		}
	})
	t.Run("unreadable observation", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.store.statHook = func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
			return nil, errors.New("storage offline")
		}
		_, err := h.createAt("unreadable", "")
		if code := presetErrorCode(t, err); code != "gateway/internal" {
			t.Fatalf("error code = %s", code)
		}
		if ids := h.agentIDs(); len(ids) != 0 {
			t.Fatalf("agents = %v, want none", ids)
		}
	})
	t.Run("storage failure instead of another Session", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.store.put(storedHeaderOf("unreadable-draft", h.dir, "standard"), []session.SessionEvent{storedModelSelection(0)})
		h.openHook = func(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
			return nil, errors.New("test persistence cannot open Session for writing")
		}
		if _, err := h.create(SessionCreateRequest{SessionID: "unreadable-draft", Cwd: &h.dir}); err == nil {
			t.Fatal("the unreadable Session was created")
		}
		if ids := h.agentIDs(); len(ids) != 0 {
			t.Fatalf("agents = %v, want none", ids)
		}
	})
	t.Run("started after the observation", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}})
		h.store.put(storedHeaderOf("overtaken-draft", h.dir, "minimal"), []session.SessionEvent{storedModelSelection(0)})
		record := h.store.stored("overtaken-draft")
		h.openHook = func(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
			if access == sessionpersistence.AccessWrite {
				h.mu.Lock()
				h.resumed = append(h.resumed, id)
				h.mu.Unlock()
				record.events = append(record.events, storedCompletedTurn(1)...)
			}
			return h.store.openStored(id, access)
		}
		created, err := h.create(SessionCreateRequest{SessionID: "overtaken-draft", Cwd: &h.dir})
		if err != nil {
			t.Fatal(err)
		}
		if created.SessionID == "overtaken-draft" {
			t.Fatalf("create = %+v, want a minted identity", created)
		}
		if resumed := h.resumedIDs(); len(resumed) != 1 || resumed[0] != "overtaken-draft" {
			t.Fatalf("resumed = %v", resumed)
		}
		if _, attached := h.sessions.Get("overtaken-draft"); attached {
			t.Fatal("the overtaken Session stayed attached")
		}
	})
	t.Run("stored Session in another directory", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.putStored("stored-other", "/elsewhere", "", storedModelSelection(0))
		_, err := h.create(SessionCreateRequest{SessionID: "stored-other", Cwd: &h.dir})
		remote := remoteErrorOf(t, err)
		if remote.Code != "session/conflict" || remote.Details["existingCwd"] != "/elsewhere" {
			t.Fatalf("error = %#v", remote)
		}
		if resumed := h.resumedIDs(); len(resumed) != 0 {
			t.Fatalf("resumed = %v", resumed)
		}
	})
	t.Run("stored subagent identity", func(t *testing.T) {
		h := presetRoster(t, presetOptions{roster: []string{"standard"}})
		h.store.put(session.SessionHeader{
			Version: session.SessionFormatVersion, ID: "stored-child", CreatedAt: 1, Cwd: h.dir,
			ParentSession: "parent", Origin: session.OriginSubagent,
		}, []session.SessionEvent{storedModelSelection(0)})
		if _, err := h.create(SessionCreateRequest{SessionID: "stored-child", Cwd: &h.dir}); presetErrorCode(t, err) != "session/agent-busy" {
			t.Fatalf("error = %v", err)
		}
		if resumed := h.resumedIDs(); len(resumed) != 0 {
			t.Fatalf("resumed = %v", resumed)
		}
	})
}

// TestPresetWorkspacePlacement ports the `session.create Workspace placement`
// block.
func TestPresetWorkspacePlacement(t *testing.T) {
	t.Run("reuses a blank member", func(t *testing.T) {
		target := &presetWorkspace{id: "workspace-1", members: []session.SessionID{"member-draft"}}
		h := presetRoster(t, presetOptions{roster: []string{"standard"}, workspace: target})
		target.path = h.dir
		if _, err := h.create(SessionCreateRequest{SessionID: "member-draft", Cwd: &h.dir}); err != nil {
			t.Fatal(err)
		}
		reused, err := h.create(SessionCreateRequest{SessionID: "member-draft", WorkspaceID: "workspace-1"})
		if err != nil {
			t.Fatal(err)
		}
		if reused.SessionID != "member-draft" {
			t.Fatalf("reuse = %+v", reused)
		}
	})
	for _, testCase := range []struct {
		name     string
		members  []session.SessionID
		archived []session.SessionID
	}{
		{"outside the Workspace", nil, nil},
		{"archived", []session.SessionID{"placed-draft"}, []session.SessionID{"placed-draft"}},
	} {
		t.Run("creates a new Session instead of reusing a blank Session "+testCase.name, func(t *testing.T) {
			target := &presetWorkspace{id: "workspace-1", members: testCase.members, archived: testCase.archived}
			h := presetRoster(t, presetOptions{roster: []string{"standard", "minimal"}, workspace: target})
			target.path = h.dir
			if _, err := h.createAt("placed-draft", "minimal"); err != nil {
				t.Fatal(err)
			}
			created, err := h.create(SessionCreateRequest{SessionID: "placed-draft", WorkspaceID: "workspace-1"})
			if err != nil {
				t.Fatal(err)
			}
			if created.SessionID == "placed-draft" {
				t.Fatalf("create = %+v, want a minted identity", created)
			}
			if calls := h.selectionCalls(); len(calls) != 0 {
				t.Fatalf("selections = %+v, want none", calls)
			}
			if got, _ := h.presetOf("placed-draft"); got != "minimal" {
				t.Fatalf("preset = %q, want minimal", got)
			}
		})
	}
}
