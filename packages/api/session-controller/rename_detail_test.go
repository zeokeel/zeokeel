// Port of the residual cases of DSH
// packages/api/session-controller/tests/session-rename.host.spec.ts: the
// empty-normalizing title (U+200B passes a client-side trim gate but normalizes
// to empty host-side) and a non-validation rename failure, which must not read
// as the user's fault.

package sessioncontroller

import (
	"encoding/json"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// renameFailure decodes one rename failure envelope.
type renameFailure struct {
	Result struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	} `json:"result"`
}

// TestRenameMapsAnEmptyNormalizingTitleToTitleInvalid is DSH's `maps only an
// empty-normalizing title to title-invalid, with a presentable message`.
func TestRenameMapsAnEmptyNormalizingTitleToTitleInvalid(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	_, body := h.Call(t, "session/rename",
		`{"request":{"sessionId":"`+sessionID+`","title":"  \u200b "}}`)
	var failure renameFailure
	if err := json.Unmarshal([]byte(body), &failure); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if failure.Result.Error.Code != "session/title-invalid" {
		t.Fatalf("code = %q (%s)", failure.Result.Error.Code, body)
	}
	// The message renders verbatim in the rename dialog's alert.
	if failure.Result.Error.Message != "session title must contain visible characters" {
		t.Fatalf("message = %q", failure.Result.Error.Message)
	}
	if details := failure.Result.Error.Details; details["sessionId"] != sessionID {
		t.Fatalf("details = %+v", details)
	}
}

// TestRenameWithoutATitleServiceIsInternal is the residual
// session-rename.host.spec.ts case "reports an unmounted title service as
// gateway/internal": renaming is a deployment defect, never the user's.
func TestRenameWithoutATitleServiceIsInternal(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "rename-no-service", &session.SessionHeaderMeta{Cwd: "/workspace"})
	_, err := h.controller.Rename(nil, SessionRenameRequest{SessionID: s.ID(), Title: "My conversation"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" {
		t.Fatalf("error = %v, want gateway/internal", err)
	}
}

// TestRenameMapsANonValidationFailureToInternal ports "maps a non-validation
// rename failure (stale session object) to internal, not title-invalid": the
// registered Agent holds a Session object from another store, so the title
// service's liveness check throws a plain error, which must not read as the
// user's fault.
func TestRenameMapsANonValidationFailureToInternal(t *testing.T) {
	h := composeConversationHost(t, t.TempDir(), &fakeStreamAdapter{})
	// A Session created in another store: the same identity is not live here.
	foreignRoot := cordis.Root()
	t.Cleanup(func() { _ = foreignRoot.DisposeAll() })
	mount(t, foreignRoot, session.Plugin{}, nil)
	foreignSessions, _ := cordis.Get(foreignRoot, session.Key)
	stale, err := foreignSessions.Create(foreignRoot, "session-rename-stale",
		&session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: "/proj"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stale.Append(session.EventUserMessage, map[string]any{
		"id": "prompt-1", "role": "user",
		"content": []any{map[string]any{"type": "text", "text": "prompt 1"}},
		"source":  map[string]any{"kind": "user"},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	agents, ok := cordis.Get(h.Root, agent.Key)
	if !ok || agents == nil {
		t.Fatal("the agents registry is unavailable")
	}
	if _, err := agents.Register(h.Root, &stubAgent{
		id: "session-rename-stale", session: stale, status: agent.StatusIdle, ctx: h.Root,
	}); err != nil {
		t.Fatal(err)
	}
	_, body := h.Call(t, "session/rename",
		`{"request":{"sessionId":"session-rename-stale","title":"name"}}`)
	var failure renameFailure
	if err := json.Unmarshal([]byte(body), &failure); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if failure.Result.Error.Code != "gateway/internal" {
		t.Fatalf("code = %q (%s)", failure.Result.Error.Code, body)
	}
}
