// Port of DSH packages/team/agent-team/tests/task-graph and the pure parts of
// projection-events.spec.ts: dependency validation, write-scope
// normalization, and the `agentTeam` fold.

package agentteam_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/team/agent-team"
)

// mustJSON parses one JSON value as session event data.
func mustJSON(t *testing.T, raw string) sf.Value {
	t.Helper()
	value, err := sf.ParseJSON([]byte(raw))
	if err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}
	return value
}

// event builds one synthetic committed event.
func event(t *testing.T, kind string, seq int, raw string) session.SessionEvent {
	t.Helper()
	return session.SessionEvent{Type: kind, Seq: session.SessionSeq(seq), Time: int64(seq), Data: mustJSON(t, raw)}
}

// header builds one Session header.
func header(id string) session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id)}
}

func TestWriteScopeNormalization(t *testing.T) {
	for _, valid := range []struct{ in, want string }{
		{"src", "src"},
		{"./src", "src"},
		{"src/", "src"},
		{"src\\feature", "src/feature"},
		{"a/b/c", "a/b/c"},
	} {
		got, err := agentteam.NormalizeWriteScope(valid.in)
		if err != nil {
			t.Fatalf("%q: %v", valid.in, err)
		}
		if got != valid.want {
			t.Fatalf("%q = %q, want %q", valid.in, got, valid.want)
		}
	}
	for _, invalid := range []string{"", ".", "..", "/root", `C:\root`, "C:root", "a//b", "a/../b"} {
		_, err := agentteam.NormalizeWriteScope(invalid)
		if err == nil {
			t.Fatalf("%q must be rejected", invalid)
		}
		if !strings.Contains(err.Error(), "invalid workspace-relative write scope") {
			t.Fatalf("%q error = %v", invalid, err)
		}
	}
}

func TestRequiredText(t *testing.T) {
	if _, err := agentteam.NormalizeRequiredText("  ", "subject", 200); err == nil {
		t.Fatal("blank text must be rejected")
	}
	if got, err := agentteam.NormalizeRequiredText("  ok  ", "subject", 200); err != nil || got != "ok" {
		t.Fatalf("trim = %q (%v)", got, err)
	}
	// JS `string.length` counts UTF-16 code units: 100 emoji are 200 units.
	if _, err := agentteam.NormalizeRequiredText(strings.Repeat("\U0001F600", 101), "subject", 200); err == nil {
		t.Fatal("astral characters must count as two units each")
	}
}

func TestAssertTaskGraphCandidate(t *testing.T) {
	one := agentteam.TeamTaskSnapshot{ID: "task-1", Revision: 1, Status: agentteam.TaskPending}
	two := agentteam.TeamTaskSnapshot{ID: "task-2", Revision: 1, Status: agentteam.TaskPending, BlockedBy: []agentteam.TeamTaskID{"task-1"}}
	cases := []struct {
		name      string
		current   []agentteam.TeamTaskSnapshot
		candidate agentteam.TeamTaskSnapshot
		violation string
		message   string
	}{
		{"missing blocker", []agentteam.TeamTaskSnapshot{one},
			agentteam.TeamTaskSnapshot{ID: "task-3", Revision: 1, BlockedBy: []agentteam.TeamTaskID{"missing"}},
			agentteam.GraphMissing, `blocker task "missing" for "task-3" is missing or deleted`},
		{"self block", nil,
			agentteam.TeamTaskSnapshot{ID: "task-1", Revision: 1, BlockedBy: []agentteam.TeamTaskID{"task-1"}},
			agentteam.GraphCycle, `team task "task-1" cannot block itself`},
		{"duplicate blocker", []agentteam.TeamTaskSnapshot{one},
			agentteam.TeamTaskSnapshot{ID: "task-2", Revision: 1, BlockedBy: []agentteam.TeamTaskID{"task-1", "task-1"}},
			agentteam.GraphDuplicate, `team task "task-2" repeats blocker "task-1"`},
		{"cycle", []agentteam.TeamTaskSnapshot{one, two},
			agentteam.TeamTaskSnapshot{ID: "task-1", Revision: 2, BlockedBy: []agentteam.TeamTaskID{"task-2"}},
			agentteam.GraphCycle, `task dependency cycle includes "task-1"`},
		{"deleted blocker", []agentteam.TeamTaskSnapshot{
			{ID: "task-1", Revision: 2, Status: agentteam.TaskDeleted},
		}, agentteam.TeamTaskSnapshot{ID: "task-3", Revision: 1, BlockedBy: []agentteam.TeamTaskID{"task-1"}},
			agentteam.GraphMissing, `blocker task "task-1" for "task-3" is missing or deleted`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := agentteam.AssertTaskGraphCandidate(test.current, test.candidate)
			if err == nil {
				t.Fatal("expected a graph violation")
			}
			graphError, ok := err.(*agentteam.TeamTaskGraphError)
			if !ok {
				t.Fatalf("error type %T", err)
			}
			if graphError.Violation != test.violation || graphError.Message != test.message {
				t.Fatalf("violation = %q %q", graphError.Violation, graphError.Message)
			}
		})
	}
	if err := agentteam.AssertTaskGraphCandidate([]agentteam.TeamTaskSnapshot{one, two}, two); err != nil {
		t.Fatalf("a valid DAG must pass: %v", err)
	}
}

func TestProjectionModeAndTasks(t *testing.T) {
	definition := agentteam.TeamProjectionDefinition()
	state := definition.Init(header("team-root"), 0)
	view := agentteam.TeamProjectionView(state)
	if view.Enabled || len(view.Tasks) != 0 {
		t.Fatalf("initial view = %+v", view)
	}
	// A legacy task event enables the board implicitly.
	state = definition.Apply(state, event(t, agentteam.EventTask, 0,
		`{"version":2,"teamId":"team-root","task":{"id":"task-1","revision":1,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}}`))
	view = agentteam.TeamProjectionView(state)
	if !view.Enabled || len(view.Tasks) != 1 || !view.Tasks[0].Ready {
		t.Fatalf("legacy task view = %+v", view)
	}
	tasks := state.Tasks
	// An explicit selection preserves the task collection reference.
	state = definition.Apply(state, event(t, agentteam.EventMode, 1, `{"enabled":false}`))
	if &state.Tasks[0] != &tasks[0] {
		t.Fatal("mode changes must preserve the task collection")
	}
	if agentteam.TeamProjectionView(state).Enabled {
		t.Fatal("selection must be off")
	}
	// Identity: the same state yields the same view.
	if agentteam.TeamProjectionView(state) != agentteam.TeamProjectionView(state) {
		t.Fatal("view identity must be stable")
	}
	// An invalid mode payload is recorded as a visible failure.
	failed := definition.Apply(state, event(t, agentteam.EventMode, 2, `{"enabled":"yes"}`))
	view = agentteam.TeamProjectionView(failed)
	if view.Failure != "persisted Agent Teams team/mode payload is invalid" {
		t.Fatalf("failure = %q", view.Failure)
	}
	if view.Enabled {
		t.Fatal("the rejected selection must not apply")
	}
	// A later valid selection still applies and keeps the failure.
	recovered := definition.Apply(failed, event(t, agentteam.EventMode, 3, `{"enabled":true}`))
	view = agentteam.TeamProjectionView(recovered)
	if !view.Enabled || view.Failure == "" {
		t.Fatalf("recovered view = %+v", view)
	}
	// Replaying the same bad payload does not replace the recorded failure.
	again := definition.Apply(recovered, event(t, agentteam.EventMode, 4, `{"enabled":"yes"}`))
	if agentteam.TeamProjectionView(again).Failure != view.Failure {
		t.Fatal("the first failure must win")
	}
}

func TestProjectionTaskValidation(t *testing.T) {
	definition := agentteam.TeamProjectionDefinition()
	base := agentteam.EmptyTeamState("team-root", 0)
	cases := []struct{ name, raw, message string }{
		{"revision", `{"version":2,"teamId":"team-root","task":{"id":"task-1","revision":2,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}}`,
			`team task "task-1" must begin at revision 1`},
		{"selector team", `{"version":2,"teamId":"other","task":{"id":"task-1","revision":1,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}}`, ""},
		{"version", `{"version":3,"teamId":"team-root","task":{"id":"task-1","revision":1,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}}`,
			"unsupported Agent Teams event version 3"},
		{"unknown member", `{"version":2,"teamId":"team-root","task":{"id":"task-1","revision":1,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]},"unexpected":true}`,
			"persisted Agent Teams team/task payload is invalid"},
		{"bad blocker", `{"version":2,"teamId":"team-root","task":{"id":"task-1","revision":1,"subject":"s","description":"d","status":"pending","blockedBy":[42],"writeScopes":[]}}`,
			"persisted Agent Teams team/task payload is invalid"},
		{"unsafe numeric id", `{"version":2,"teamId":"team-root","task":{"id":"task-9007199254740992","revision":1,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}}`,
			"persisted Agent Teams team/task payload is invalid"},
		{"owner name without owner", `{"version":2,"teamId":"team-root","task":{"id":"task-1","revision":1,"subject":"s","description":"d","status":"pending","ownerName":"x","blockedBy":[],"writeScopes":[]}}`,
			"persisted Agent Teams team/task payload is invalid"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			state := definition.Apply(base, event(t, agentteam.EventTask, 0, test.raw))
			view := agentteam.TeamProjectionView(state)
			if test.message == "" {
				if view.Failure != "" || len(view.Tasks) != 0 {
					t.Fatalf("an unrelated Team event must be ignored: %+v", view)
				}
				return
			}
			if view.Failure != test.message {
				t.Fatalf("failure = %q, want %q", view.Failure, test.message)
			}
			if len(view.Tasks) != 0 {
				t.Fatalf("a rejected task must not appear: %+v", view.Tasks)
			}
		})
	}
	// A non-contiguous revision fails against the accepted task.
	first := `{"version":2,"teamId":"team-root","task":{"id":"task-1","revision":1,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}}`
	state := definition.Apply(base, event(t, agentteam.EventTask, 0, first))
	state = definition.Apply(state, event(t, agentteam.EventTask, 1,
		`{"version":2,"teamId":"team-root","task":{"id":"task-1","revision":3,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}}`))
	if got := agentteam.TeamProjectionView(state).Failure; !strings.Contains(got, "revision is not contiguous") {
		t.Fatalf("failure = %q", got)
	}
}

func TestProjectionIgnoresInheritedMode(t *testing.T) {
	definition := agentteam.TeamProjectionDefinition()
	state := definition.Init(header("fork"), 1)
	state = definition.Apply(state, event(t, agentteam.EventMode, 0, `{"enabled":true}`))
	if agentteam.TeamProjectionView(state).Enabled {
		t.Fatal("an inherited mode event must not enable the fork")
	}
	state = definition.Apply(state, event(t, agentteam.EventMode, 1, `{"enabled":true}`))
	if !agentteam.TeamProjectionView(state).Enabled {
		t.Fatal("its own selection must apply")
	}
}

func TestProjectionStateSchema(t *testing.T) {
	state := agentteam.EmptyTeamState("team-root", 0)
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := agentteam.DecodeTeamProjectionState(raw)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if decoded.ID != "team-root" || decoded.NextTaskNumber != 1 || decoded.EnabledSet {
		t.Fatalf("decoded = %+v", decoded)
	}
	for _, invalid := range []string{
		`{"id":"x","tasks":[],"nextTaskNumber":1}`,
		`{"inheritedEventCount":0,"id":"x","tasks":[],"nextTaskNumber":1,"extra":true}`,
		`{"inheritedEventCount":0,"id":"x","tasks":[],"nextTaskNumber":0}`,
		`{"inheritedEventCount":0,"id":"x","enabled":"yes","tasks":[],"nextTaskNumber":1}`,
		`{"inheritedEventCount":0,"id":"x","tasks":[{"id":"task-1","revision":0,"subject":"s","description":"d","status":"pending","blockedBy":[],"writeScopes":[]}],"nextTaskNumber":1}`,
	} {
		if _, err := agentteam.DecodeTeamProjectionState([]byte(invalid)); err == nil {
			t.Fatalf("%s must be rejected", invalid)
		}
	}
}
