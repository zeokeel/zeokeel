// Port of DSH tests/sqlite-integration.spec.ts: the tools over the real
// JSONL persistence and SQLite session-query provider.

package toolsessionquery

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sqlitequery "github.com/zeokeel/zeokeel/packages/session-query/session-query-sqlite"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

type sqliteHost struct {
	t     *testing.T
	ctx   cordis.Context
	store *session.SessionStore
	calls int
}

func mountSQLite(t *testing.T) *sqliteHost {
	t.Helper()
	root := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mustMount(t, ctx, session.Plugin{}, nil)
	mustMount(t, ctx, sessionprojection.Plugin{}, nil)
	mustMount(t, ctx, &agent.Plugin{}, nil)
	mustMount(t, ctx, &systemprompt.Plugin{}, map[string]any{})
	mustMount(t, ctx, &tools.Plugin{}, nil)
	mustMount(t, ctx, toolregistrynative.Plugin{}, nil)
	mustMount(t, ctx, jsonl.Plugin{}, map[string]any{"root": root, "compression": "none"})
	mustMount(t, ctx, &sqlitequery.Plugin{}, map[string]any{"path": filepath.Join(root, "session-query.db")})
	mustMount(t, ctx, &Plugin{}, nil)
	store, _ := cordis.Get(ctx, session.Key)
	return &sqliteHost{t: t, ctx: ctx, store: store}
}

// persist writes one complete persisted log of user messages
// (`[seq, time, text]` rows).
func (h *sqliteHost) persist(id string, createdAt int64, rows ...[3]any) {
	h.t.Helper()
	backend, _ := cordis.Get(h.ctx, persistence.Key)
	meta := persistencetest.Meta(id, "/work")
	meta.CreatedAt = createdAt
	writer, err := backend.Create(context.Background(), meta, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	lines := make([]string, len(rows))
	for index, row := range rows {
		lines[index] = fmt.Sprintf(`{"type":"user/message","seq":%d,"time":%d,"data":{"id":"u%d","role":"user","content":[{"type":"text","text":%q}],"source":{"kind":"user"}},"surfaceOp":"append"}`,
			row[0], row[1], index, row[2])
	}
	if err := writer.Append(context.Background(), persistencetest.Events(h.t, lines...)); err != nil {
		h.t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		h.t.Fatal(err)
	}
}

func (h *sqliteHost) execute(caller *session.Session, name, arguments string) string {
	h.t.Helper()
	h.calls++
	result, err := tooltestkit.ExecuteToolFixture(h.ctx, tools.ToolExecutionInput{
		Name: name, Arguments: json.RawMessage(arguments), CallID: llm.ToolCallID("integration-" + itoa(h.calls)),
		Signal: context.Background(), Agent: &fakeAgent{session: caller},
	})
	if err != nil || result.IsError {
		h.t.Fatalf("%s %s: %v %s", name, arguments, err, text(result))
	}
	return text(result)
}

func TestSearchesLivePriorStepHistoryAndAPersistedSameWorkspaceLog(t *testing.T) {
	h := mountSQLite(t)
	h.persist("persisted", 1, [3]any{0, 2, "persisted integration needle"})
	createdAt := int64(10)
	caller, err := h.store.Create(h.ctx, "caller", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	openStep(t, caller, "live integration needle")
	if output := h.execute(caller, "session_search", `{"query":"persisted integration needle"}`); !strings.Contains(output, "Session persisted") {
		t.Fatalf("sessions = %s", output)
	}
	if output := h.execute(caller, "session_event_search", `{"session_id":"persisted","query":"persisted integration needle"}`); !strings.Contains(output, "seq 0") {
		t.Fatalf("persisted events = %s", output)
	}
	if output := h.execute(caller, "session_event_search", `{"query":"live integration needle"}`); !strings.Contains(output, "seq 1") {
		t.Fatalf("live events = %s", output)
	}
}

func TestPassesFiniteFractionalEpochMillisecondBoundsThroughSQLiteComparisons(t *testing.T) {
	h := mountSQLite(t)
	base := time.Date(2026, 7, 24, 0, 0, 0, 0, time.UTC).UnixMilli()
	h.persist("fractional-persisted", base,
		[3]any{0, base + 123, "fractional integration needle"},
		[3]any{1, base + 124, "fractional integration needle"},
		[3]any{2, -124, "pre-epoch fractional needle"},
		[3]any{3, -123, "pre-epoch fractional needle"},
	)
	createdAt := base + 1000
	caller, err := h.store.Create(h.ctx, "fractional-caller", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	search := func(extra string) string {
		return h.execute(caller, "session_event_search", `{"session_id":"fractional-persisted",`+extra+`}`)
	}
	for _, c := range []struct {
		args, has, lacks string
	}{
		{`"query":"fractional integration needle","time_from":"2026-07-24T00:00:00.12300001Z"`, "seq 1", "seq 0"},
		{`"query":"fractional integration needle","time_to":"2026-07-24T08:00:00.1239999+08:00"`, "seq 0", "seq 1"},
		{`"query":"fractional integration needle","time_from":"2026-07-24T00:00:00.12300001Z","time_to":"2026-07-24T08:00:00.1239999+08:00"`, "No prior event matches found.", "seq "},
		{`"query":"pre-epoch fractional needle","time_from":"1969-12-31T23:59:59.87600001Z"`, "seq 3", "seq 2"},
		{`"query":"pre-epoch fractional needle","time_to":"1969-12-31T19:59:59.8769999-04:00"`, "seq 2", "seq 3"},
	} {
		output := search(c.args)
		if !strings.Contains(output, c.has) || strings.Contains(output, c.lacks) {
			t.Fatalf("%s:\n%s", c.args, output)
		}
	}
}
