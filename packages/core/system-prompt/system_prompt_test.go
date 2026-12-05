// Port of DSH packages/core/system-prompt/tests/{system-prompt,admission,
// tool-order,scoped}.spec.ts (selected cases; see PARITY.md).

package systemprompt

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type h struct {
	t       *testing.T
	ctx     cordis.Context
	prompt  *SystemPrompt
	session *session.Session
}

func harness(t *testing.T, config map[string]any) *h {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(sp.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if config == nil {
		config = map[string]any{"includeHarnessIdentity": false}
	}
	fiber, err := root.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	prompt, ok := root.Get(Key)
	if !ok {
		t.Fatalf("systemPrompt missing: %v %v", fiber.State(), fiber.ErrorDetail())
	}
	store, _ := root.Get(session.Key)
	s, err := store.Create(root, "sections", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	mustAppend(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	return &h{t: t, ctx: root, prompt: prompt, session: s}
}

func mustAppend(t *testing.T, s *session.Session, eventType string, data any, intent *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, intent)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func (h *h) assemble(actx *AssembleContext) *PromptAssembly {
	h.t.Helper()
	if actx == nil {
		actx = &AssembleContext{}
	}
	if actx.Session == nil {
		actx.Session = h.session
	}
	assembly, err := h.prompt.Assemble(context.Background(), actx)
	if err != nil {
		h.t.Fatal(err)
	}
	return assembly
}

func admitted(t *testing.T, assembly *PromptAssembly) []llm.Message {
	t.Helper()
	updates, err := assembly.SystemUpdates(false)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]llm.Message, len(updates))
	for i, update := range updates {
		out[i] = update.Message
	}
	return out
}

func joined(message llm.Message) string {
	var texts []string
	for _, block := range message.Content {
		if block.Type == "text" && block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

// commit assembles (or takes accepted), admits its updates, and returns the admitted texts.
func (h *h) commit(accepted *PromptAssembly) []string {
	h.t.Helper()
	assembly := accepted
	if assembly == nil {
		assembly = h.assemble(nil)
	}
	updates, err := assembly.SystemUpdates(false)
	if err != nil {
		h.t.Fatal(err)
	}
	out := []string{}
	for _, update := range updates {
		intent := update.Intent
		mustAppend(h.t, h.session, session.EventSystemMessage, session.SystemMessageData{Turn: 1, Step: 1, Message: update.Message}, &intent)
		out = append(out, joined(update.Message))
	}
	return out
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func sectionsJSON(t *testing.T, message llm.Message) string {
	t.Helper()
	data, err := json.Marshal(message.Source.Sections)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func strPtr(s string) *string { return &s }

func TestEmptyInitialHead(t *testing.T) {
	h := harness(t, nil)
	discarded := admitted(t, h.assemble(nil))
	if len(discarded) != 1 || len(discarded[0].Content) != 0 {
		t.Fatalf("%+v", discarded)
	}
	eq(t, h.commit(nil), []string{""})
	eq(t, h.commit(nil), []string{})
	if _, err := h.prompt.Section(h.ctx, PromptSection{Name: "late", Order: 1, Text: "Later instructions."}); err != nil {
		t.Fatal(err)
	}
	eq(t, h.commit(nil), []string{"Later instructions."})
	eq(t, h.commit(nil), []string{})
}

func TestIntroducesSectionsAndSendsChangedText(t *testing.T) {
	h := harness(t, nil)
	directory := "/first"
	_, _ = h.prompt.Variable(h.ctx, "directory", func(*AssembleContext) (string, bool) { return directory, true })
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "stable", Order: 1, Text: "Stable instructions."})
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "directory", Order: 2, Text: "Directory: {{directory}}", Replacement: strPtr("The directory has changed.")})
	prepared := admitted(t, h.assemble(nil))
	eq(t, sectionsJSON(t, prepared[0]), `[{"name":"stable","state":"active","order":1,"contentIndex":0},{"name":"directory","state":"active","order":2,"contentIndex":1}]`)
	eq(t, h.commit(nil), []string{"Stable instructions.\n\nDirectory: /first"})
	eq(t, h.commit(nil), []string{})
	directory = "/second"
	changed := admitted(t, h.assemble(nil))
	eq(t, joined(changed[0]), "The directory has changed.\n\nDirectory: /second")
	eq(t, sectionsJSON(t, changed[0]), `[{"name":"directory","noticeIndex":[0],"state":"active","order":2,"contentIndex":1}]`)
	eq(t, h.commit(nil), []string{"The directory has changed.\n\nDirectory: /second"})
	eq(t, h.commit(nil), []string{})
}

func TestRetirementThroughDisposal(t *testing.T) {
	h := harness(t, nil)
	first, _ := h.prompt.Section(h.ctx, PromptSection{Name: "first", Order: 1, Text: "First.", Retirement: strPtr("First retired.")})
	second, _ := h.prompt.Section(h.ctx, PromptSection{Name: "second", Order: 2, Text: "Second."})
	eq(t, h.commit(nil), []string{"First.\n\nSecond."})
	first.Dispose()
	second.Dispose()
	retired := admitted(t, h.assemble(nil))
	eq(t, joined(retired[0]), "First retired.\n\nThe earlier instructions from second no longer apply.")
	eq(t, sectionsJSON(t, retired[0]), `[{"name":"first","noticeIndex":[0],"state":"retired"},{"name":"second","noticeIndex":[1],"state":"retired"}]`)
	h.commit(nil)
	eq(t, h.commit(nil), []string{})
}

func TestTrimsAndOmitsWhitespaceSections(t *testing.T) {
	h := harness(t, nil)
	text := " \n{{literal}}\t "
	literal := false
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "blank", Order: 0, Text: "\n"})
	leave, _ := h.prompt.Section(h.ctx, PromptSection{
		Name: "literal", Order: 1, TextFunc: func(*AssembleContext) string { return text }, Interpolate: &literal,
		Replacement: strPtr(" \nUpdated.\t "), Retirement: strPtr(" \nRetired.\t "),
	})
	eq(t, h.commit(nil), []string{"{{literal}}"})
	text = " changed "
	eq(t, h.commit(nil), []string{"Updated.\n\nchanged"})
	leave.Dispose()
	eq(t, h.commit(nil), []string{"Retired."})
}

func TestCompleteSectionRestoredAfterWaterfall(t *testing.T) {
	h := harness(t, nil)
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "ordinary", Order: 1, Text: "Ordinary."})
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "whole", Order: 2, Text: "Whole prompt.", Complete: true})
	_, _ = OnAssemble(h.ctx, func(c context.Context, assembly *PromptPresentation, _ *AssembleContext, next func() (*PromptPresentation, error)) (*PromptPresentation, error) {
		assembly.Sections = append(assembly.Sections, AssembledSection{Name: "extra", Order: 3, Text: "Extra."})
		return next()
	})
	assembly := h.assemble(nil)
	if len(assembly.Sections) != 1 || assembly.Sections[0].Name != "whole" {
		t.Fatalf("%+v", assembly.Sections)
	}
	messages := admitted(t, assembly)
	if !messages[0].Source.Reset || !messages[0].Source.Complete {
		t.Fatalf("%+v", messages[0].Source)
	}
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "whole2", Order: 3, Text: "x", Complete: true})
	if _, err := h.prompt.Assemble(context.Background(), &AssembleContext{}); err == nil || !strings.Contains(err.Error(), `multiple complete prompt sections are active: "whole", "whole2"`) {
		t.Fatal(err)
	}
}

func TestRebuildAfterCompaction(t *testing.T) {
	h := harness(t, nil)
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "policy", Order: 1, Text: "Policy."})
	eq(t, h.commit(nil), []string{"Policy."})
	mustAppend(t, h.session, "compaction/summary", map[string]any{}, nil)
	assembly := h.assemble(nil)
	updates, _ := assembly.SystemUpdates(true)
	if len(updates) != 1 || !updates[0].Message.Source.Reset || updates[0].Intent.SurfaceOp.IsAppend() {
		t.Fatalf("%+v", updates)
	}
}

func TestRenderingAndInterpolationErrors(t *testing.T) {
	value := func(s string) *string { return &s }
	p := &PromptAssembly{PromptPresentation: PromptPresentation{
		Sections: []AssembledSection{
			{Name: "a", Order: 1, Text: "  Hello {{name}}  "},
			{Name: "b", Order: 2, Text: "   "},
			{Name: "c", Order: 3, Text: "lone {{ brace"},
			{Name: "d", Order: 4, Text: "{{sneaky_value}}"},
		},
		Variables:     map[string]*string{"name": value("world"), "sneaky_value": value("{{sneaky}}")},
		VariableNames: []string{"name", "sneaky_value"},
	}}
	got, err := RenderPrompt(p)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, got, "Hello world\n\nlone {{ brace\n\n{{sneaky}}")

	cases := map[string]string{
		"{{ name }}":  `malformed prompt variable reference "{{ name }}" in section "x" (variable names match /^[a-z][a-z0-9_]*$/)`,
		"{{missing}}": `unknown prompt variable "{{missing}}" in section "x"; registered variables: name, sneaky_value, undef`,
		"{{undef}}":   `prompt variable "{{undef}}" has no value for this assembly (section "x")`,
		"{{a b} x }}": `malformed prompt variable reference at "{{a b} x }}…" in section "x"`,
		// The preview is 16 UTF-16 code units: astral characters count twice,
		// and a cut surrogate pair leaves U+FFFD (Node's UTF-8 encoding of a
		// lone surrogate).
		"{{a}😀😀😀😀😀😀😀😀}}":  `malformed prompt variable reference at "{{a}😀😀😀😀😀😀…" in section "x"`,
		"{{a} 😀😀😀😀😀😀😀😀}}": "malformed prompt variable reference at \"{{a} 😀😀😀😀😀\uFFFD…\" in section \"x\"",
		"{{constructor}}": `unknown prompt variable "{{constructor}}"`,
	}
	p.Variables["undef"] = nil
	p.VariableNames = append(p.VariableNames, "undef")
	for text, want := range cases {
		p.Sections = []AssembledSection{{Name: "x", Text: text}}
		if _, err := RenderPrompt(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", text, err)
		}
	}
	empty := &PromptAssembly{PromptPresentation: PromptPresentation{Sections: []AssembledSection{{Name: "x", Text: "{{y}}"}}, Variables: map[string]*string{}}}
	if _, err := RenderPrompt(empty); err == nil || !strings.Contains(err.Error(), "registered variables: (none)") {
		t.Fatal(err)
	}
}

func TestContextSnapshotAndSuppression(t *testing.T) {
	h := harness(t, nil)
	literal := false
	_, _ = h.prompt.Context(h.ctx, PromptContext{Name: "cwd", Order: 100, Text: "Directory: {{x}}", Interpolate: &literal})
	_, _ = h.prompt.Context(h.ctx, PromptContext{Name: "required", Order: 50, Text: "Must stay.", Required: true})
	_, _ = h.prompt.Context(h.ctx, PromptContext{Name: "empty", Order: 200, Text: ""})
	assembly := h.assemble(&AssembleContext{})
	snapshot, err := RenderContextSnapshot(assembly)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, snapshot, "Current runtime context. This snapshot supersedes earlier runtime-context snapshots.\n\nMust stay.\n\nDirectory: {{x}}")
	if _, err := h.prompt.Context(h.ctx, PromptContext{Name: "cwd", Order: 1}); err == nil || !strings.Contains(err.Error(), `prompt context "cwd" is already registered`) {
		t.Fatal(err)
	}
	suppress, _ := h.prompt.SuppressRuntimeContext(h.ctx)
	suppressed := h.assemble(&AssembleContext{})
	if len(suppressed.Contexts) != 1 || suppressed.Contexts[0].Name != "required" {
		t.Fatalf("%+v", suppressed.Contexts)
	}
	refreshed := h.prompt.RefreshContext(assembly, nil)
	if len(refreshed.Contexts) != 1 {
		t.Fatalf("%+v", refreshed.Contexts)
	}
	suppress.Dispose()
	refreshed = h.prompt.RefreshContext(suppressed, nil)
	if len(refreshed.Contexts) != 1 || refreshed.Contexts[0].Name != "required" {
		t.Fatalf("%+v", refreshed.Contexts)
	}
}

func TestHarnessIdentityAndPersona(t *testing.T) {
	h := harness(t, map[string]any{"personaPrefix": "You are {{model}}."})
	_, _ = h.prompt.Variable(h.ctx, "model", func(*AssembleContext) (string, bool) { return "m1", true })
	assembly := h.assemble(&AssembleContext{})
	got, err := RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, got, "You are an AI agent powered by DeepSeek Harness.\n\nYou are m1.")
}

func TestToolOrder(t *testing.T) {
	tool := func(name string) llm.ToolSchema {
		return llm.ToolSchema{Name: name, Description: name, Parameters: json.RawMessage(`{"type":"object"}`)}
	}
	names := func(tools []llm.ToolSchema) []string {
		out := []string{}
		for _, t := range tools {
			out = append(out, t.Name)
		}
		return out
	}
	h := harness(t, nil)
	_, _ = h.prompt.Tools(h.ctx, func(*AssembleContext) ToolProviderResult {
		return ToolProviderResult{Schemas: []llm.ToolSchema{tool("write"), tool("bash"), tool("read")}}
	})
	eq(t, names(h.assemble(&AssembleContext{}).Tools), []string{"bash", "read", "write"})

	ordered := harness(t, map[string]any{"includeHarnessIdentity": false, "toolOrder": []any{"write", ToolOrderRest, "bash"}})
	_, _ = ordered.prompt.Tools(ordered.ctx, func(*AssembleContext) ToolProviderResult {
		return ToolProviderResult{Schemas: []llm.ToolSchema{tool("write"), tool("bash"), tool("read"), tool("grep")}}
	})
	eq(t, names(ordered.assemble(&AssembleContext{}).Tools), []string{"write", "grep", "read", "bash"})

	typo := harness(t, map[string]any{"includeHarnessIdentity": false, "toolOrder": []any{"nope", ToolOrderRest}})
	if _, err := typo.prompt.Assemble(context.Background(), &AssembleContext{}); err == nil || err.Error() != `toolOrder lists unregistered tool "nope"; known tools: (none)` {
		t.Fatal(err)
	}
	if _, err := validateToolOrder([]string{"a", "a"}); err == nil || err.Error() != `toolOrder lists "a" more than once` {
		t.Fatal(err)
	}
	if _, err := validateToolOrder([]string{}); err == nil || !strings.Contains(err.Error(), "rest entry") {
		t.Fatal(err)
	}
}

func TestScopedSectionsVariablesAndListeners(t *testing.T) {
	h := harness(t, nil)
	key := &struct{ name string }{"agent"}
	scoped, err := scope.CreateScope(h.ctx, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	inner := scoped.Ctx
	_, _ = h.prompt.Variable(h.ctx, "who", func(*AssembleContext) (string, bool) { return "global", true })
	_, _ = h.prompt.Section(h.ctx, PromptSection{Name: "who", Order: 1, Text: "{{who}}"})
	_, _ = h.prompt.Variable(inner, "who", func(*AssembleContext) (string, bool) { return "scoped", true })
	_, _ = h.prompt.Section(inner, PromptSection{Name: "only", Order: 2, Text: "Scoped only."})
	calls := 0
	_, _ = OnAssemble(inner, func(c context.Context, a *PromptPresentation, _ *AssembleContext, next func() (*PromptPresentation, error)) (*PromptPresentation, error) {
		calls++
		return next()
	})
	global, _ := RenderPrompt(h.assemble(&AssembleContext{}))
	eq(t, global, "global")
	eq(t, calls, 0)
	local, _ := RenderPrompt(h.assemble(&AssembleContext{Scope: key}))
	eq(t, local, "scoped\n\nScoped only.")
	eq(t, calls, 1)
	_ = scoped.Dispose()
	after, _ := RenderPrompt(h.assemble(&AssembleContext{Scope: key}))
	eq(t, after, "global")
}

type probe struct{ fn func(cordis.Context) }

func (probe) Name() string { return "probe" }
func (p probe) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.fn(ctx)
	return nil
}

func TestEmitsChange(t *testing.T) {
	h := harness(t, nil)
	changes := 0
	_, _ = h.ctx.On(EventChange, func([]cordis.Value) cordis.EventResult { changes++; return cordis.Continue() })
	d, _ := h.prompt.Tools(h.ctx, func(*AssembleContext) ToolProviderResult { return ToolProviderResult{} })
	d.Dispose()
	eq(t, changes, 2)
}
