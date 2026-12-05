// Port of DSH packages/context/harness-dev-context/tests/harness-dev-context.spec.ts
// (selected cases over the system-prompt registry instead of a full agent
// loop) plus Go-only fold tests.

package harnessdevcontext

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	webapp "github.com/zeokeel/zeokeel/packages/bundle/web-app"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

const legacySourceParagraph = "The DeepSeek Harness implementation checkout is at /old/checkout/. The checkout location and current working directory are separate values and may differ; never infer the working directory from this path. Use pwd to determine the current working directory. Use this checkout only to inspect or extend DSH itself."

var legacyWebParagraph = "You are interacting with the user through the DeepSeek Harness Web GUI at http://127.0.0.1:3100" + legacyWebSurface.suffix

type bench struct {
	t      *testing.T
	root   cordis.Context
	prompt *systemprompt.SystemPrompt
	store  *session.SessionStore
	port   string
}

func mount(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, root: cordis.Root(), port: "4567"}
	t.Cleanup(func() { _ = b.root.DisposeAll() })
	previous := advertisedURL
	advertisedURL = func(cordis.Context) (string, error) { return "http://127.0.0.1:" + b.port, nil }
	t.Cleanup(func() { advertisedURL = previous })
	if _, err := b.root.Provide(webapp.WebAppKey, &webapp.WebApp{}); err != nil {
		t.Fatal(err)
	}
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sessionprojection.Plugin{}, &systemprompt.Plugin{}, &Plugin{}} {
		var config cordis.Value
		if _, ok := plugin.(*systemprompt.Plugin); ok {
			config = map[string]any{"includeHarnessIdentity": false}
		}
		fiber, err := b.root.Plugin(plugin, config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", plugin.Name(), err)
		}
	}
	b.prompt, _ = cordis.Get(b.root, systemprompt.Key)
	b.store, _ = cordis.Get(b.root, session.Key)
	return b
}

func (b *bench) session(id string) *session.Session {
	s, err := b.store.Create(b.root, session.SessionID(id), nil)
	if err != nil {
		b.t.Fatal(err)
	}
	return s
}

// texts are the section and context texts of one assembly by name.
func (b *bench) texts(s *session.Session) (map[string]string, map[string]string) {
	b.t.Helper()
	assembly, err := b.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Session: s})
	if err != nil {
		b.t.Fatal(err)
	}
	sections, contexts := map[string]string{}, map[string]string{}
	for _, section := range assembly.Sections {
		sections[section.Name] = section.Text
	}
	for _, entry := range assembly.Contexts {
		contexts[entry.Name] = entry.Text
	}
	return sections, contexts
}

func appendSystem(t *testing.T, s *session.Session, message llm.Message) {
	t.Helper()
	if _, err := s.Append(session.EventSystemMessage, session.SystemMessageData{Turn: 1, Step: 1, Message: message}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
}

func TestFreshSessionStatesValuesAsRuntimeContext(t *testing.T) {
	b := mount(t)
	s := b.session("fresh")
	sections, contexts := b.texts(s)
	if sections[harnessSource] != harnessSourcePrompt || sections[webSurface] != webSurfacePrompt {
		t.Fatalf("%q\n%q", sections[harnessSource], sections[webSurface])
	}
	if want := "Current DeepSeek Harness implementation checkout: " + jsonString(SourceRoot) + "."; contexts[harnessSource] != want {
		t.Fatalf("%q", contexts[harnessSource])
	}
	if contexts[webSurface] != `Current DeepSeek Harness Web GUI URL: "http://127.0.0.1:4567".` {
		t.Fatalf("%q", contexts[webSurface])
	}
	// A restarted process on another port changes only the runtime context.
	b.port = "9999"
	after, contexts := b.texts(s)
	if after[webSurface] != webSurfacePrompt || !strings.Contains(contexts[webSurface], "9999") {
		t.Fatal(after[webSurface], contexts[webSurface])
	}
	if !strings.HasSuffix(SourceRoot, "/") || strings.Contains(SourceRoot, "harness-dev-context") {
		t.Fatalf("source root %q", SourceRoot)
	}
}

func TestLegacySessionKeepsItsParagraphs(t *testing.T) {
	b := mount(t)
	s := b.session("earlier")
	appendSystem(t, s, llm.CreateSystemMessage("Identity.\n\n"+legacySourceParagraph+"\n\n"+legacyWebParagraph))
	sections, _ := b.texts(s)
	if sections[harnessSource] != legacySourceParagraph || sections[webSurface] != legacyWebParagraph {
		t.Fatalf("%q\n%q", sections[harnessSource], sections[webSurface])
	}
}

func intp(v int) *int { return &v }

func sectionsMessage(reset bool, content []string, states ...llm.SystemPromptSectionState) llm.Message {
	blocks := make([]llm.ContentBlock, len(content))
	for i, text := range content {
		blocks[i] = llm.TextBlock(text)
	}
	return llm.Message{Role: llm.RoleSystem, Content: blocks, Source: llm.MessageSource{Kind: llm.SourceSystemPrompt, Reset: reset, Sections: states}}
}

func event(t *testing.T, s *session.Session, message llm.Message) session.SessionEvent {
	t.Helper()
	committed, err := s.Append(session.EventSystemMessage, session.SystemMessageData{Turn: 1, Step: 1, Message: message}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	return committed
}

func TestFoldLegacyPrompt(t *testing.T) {
	s := mount(t).session("fold")
	start := LegacyPrompt{Source: ptr(legacySourceParagraph), Web: ptr(legacyWebParagraph)}
	// Another section's update keeps both.
	next := FoldLegacyPrompt(start, event(t, s, sectionsMessage(false, []string{"x"}, llm.SystemPromptSectionState{Name: "other", State: "active", ContentIndex: intp(0)})))
	if !sameText(next.Source, start.Source) || !sameText(next.Web, start.Web) {
		t.Fatal(next)
	}
	// Retiring the web section drops only that paragraph.
	next = FoldLegacyPrompt(start, event(t, s, sectionsMessage(false, nil, llm.SystemPromptSectionState{Name: webSurface, State: "retired"})))
	if !sameText(next.Source, start.Source) || next.Web != nil {
		t.Fatal(next)
	}
	// A changed section without the value-bearing paragraph drops it.
	next = FoldLegacyPrompt(start, event(t, s, sectionsMessage(false, []string{harnessSourcePrompt}, llm.SystemPromptSectionState{Name: harnessSource, State: "active", ContentIndex: intp(0)})))
	if next.Source != nil || !sameText(next.Web, start.Web) {
		t.Fatal(next)
	}
	// A reset clears both before applying its sections.
	next = FoldLegacyPrompt(start, event(t, s, sectionsMessage(true, []string{legacySourceParagraph}, llm.SystemPromptSectionState{Name: harnessSource, State: "active", ContentIndex: intp(0)})))
	if !sameText(next.Source, start.Source) || next.Web != nil {
		t.Fatal(next)
	}
	// A multi-line match is no paragraph; an empty prompt keeps the state.
	if legacyParagraph(legacySource.prefix+"a\nb"+legacySource.suffix, legacySource) != nil {
		t.Fatal("multi-line paragraph")
	}
	if next := FoldLegacyPrompt(start, event(t, s, llm.CreateSystemMessage(""))); !sameText(next.Source, start.Source) {
		t.Fatal(next)
	}
	// State decoding requires both nullable fields.
	if _, err := decodeLegacyPrompt([]byte(`{"source":null}`)); err == nil {
		t.Fatal("accepted a missing field")
	}
	if state, err := decodeLegacyPrompt([]byte(`{"source":"a","web":null}`)); err != nil || *state.Source != "a" || state.Web != nil {
		t.Fatal(state, err)
	}
}

func ptr(s string) *string { return &s }
