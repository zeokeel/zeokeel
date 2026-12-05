// Acceptance: the bundle's patch rows, mounted through the real Loader over
// a host that provides the base services, resolve to Go implementations,
// keep `sessionQuery` private to the group, and register five working tools.

package sessionsearch_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sessionsearch "github.com/zeokeel/zeokeel/packages/experimental/session-search"
	_ "github.com/zeokeel/zeokeel/packages/experimental/tool-session-query"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	_ "github.com/zeokeel/zeokeel/packages/session-query/session-query-sqlite"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

type callerAgent struct {
	agent.Agent
	session *session.Session
}

func (a *callerAgent) ID() session.SessionID     { return a.session.ID() }
func (a *callerAgent) Session() *session.Session { return a.session }

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
}

func user(t *testing.T, s *session.Session, text string) {
	t.Helper()
	if _, err := s.Append("user/message", llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)},
		llm.MessageSource{Kind: llm.SourceUser}), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
}

func TestThePatchMountsAndItsToolsSearchTheWorkspaceHistory(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &agent.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, map[string]any{})
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)

	l, _, err := loader.Start(ctx, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := []loader.EntryOptions{}
	for _, entry := range sessionsearch.Entries() {
		entries = append(entries, entry)
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	for _, id := range []string{"optional-session-search", "optional-session-query-sqlite", "optional-tool-session-query"} {
		entry, err := l.Resolve(id)
		if err != nil || !entry.Active() {
			t.Fatalf("row %s is not active: %v", id, err)
		}
	}
	if unresolved := l.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows: %v", unresolved)
	}
	if engine, ok := cordis.Get(ctx, sq.Key); ok && engine != nil {
		t.Fatal("the isolated sessionQuery service leaked to the root")
	}
	registry, _ := cordis.Get(ctx, tools.Key)
	all, err := registry.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, definition := range all {
		names = append(names, definition.Name)
	}
	if strings.Join(names, ",") != "session_search,session_event_search,session_trace,session_event_trace,session_event_read" {
		t.Fatalf("tools = %v", names)
	}

	store, _ := cordis.Get(ctx, session.Key)
	createdAt := int64(1)
	prior, err := store.Create(ctx, "prior", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	user(t, prior, "composed bundle needle")
	createdAt = 2
	caller, err := store.Create(ctx, "caller", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	call := func(name, arguments string) string {
		t.Helper()
		result, err := tooltestkit.ExecuteToolFixture(ctx, tools.ToolExecutionInput{
			Name: name, Arguments: json.RawMessage(arguments), CallID: llm.ToolCallID("composition-" + name),
			Signal: context.Background(), Agent: &callerAgent{session: caller},
		})
		if err != nil || result.IsError {
			t.Fatalf("%s: %v %+v", name, err, result)
		}
		return result.Content[0].Text
	}
	if output := call("session_search", `{"query":"composed bundle needle"}`); !strings.Contains(output, "Session prior") {
		t.Fatalf("session_search = %s", output)
	}
	if output := call("session_event_read", `{"session_id":"prior","seq":0}`); !strings.Contains(output, "composed bundle needle") {
		t.Fatalf("session_event_read = %s", output)
	}
}
