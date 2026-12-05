// Port of DSH packages/preset/persona/tests/persona.spec.ts.

package persona

import (
	"context"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type scopeKey struct{ name string }

func harness(t *testing.T, config map[string]any) (cordis.Context, *systemprompt.SystemPrompt) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, config)
	prompt, _ := cordis.Get(root, systemprompt.Key)
	return root, prompt
}

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func scoped(t *testing.T, ctx cordis.Context, key scope.ScopeKey) cordis.Context {
	t.Helper()
	s, err := scope.CreateScope(ctx, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s.Ctx
}

func assemble(t *testing.T, prompt *systemprompt.SystemPrompt, key scope.ScopeKey) *systemprompt.PromptAssembly {
	t.Helper()
	assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: key})
	if err != nil {
		t.Fatal(err)
	}
	return assembly
}

func render(t *testing.T, prompt *systemprompt.SystemPrompt, key scope.ScopeKey) string {
	t.Helper()
	text, err := systemprompt.RenderPrompt(assemble(t, prompt, key))
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func sectionText(t *testing.T, prompt *systemprompt.SystemPrompt, key scope.ScopeKey, name string) (string, bool) {
	t.Helper()
	for _, section := range assemble(t, prompt, key).Sections {
		if section.Name == name {
			return section.Text, true
		}
	}
	return "", false
}

func personaText(t *testing.T, prompt *systemprompt.SystemPrompt, key scope.ScopeKey) string {
	t.Helper()
	text, _ := sectionText(t, prompt, key, PersonaPrefixSection)
	return text
}

const identity = "You are an AI agent powered by DeepSeek Harness."

func TestShadowsAndInterpolatesTheEnvironmentPerScopeRestoringBothDefaultsOnDisposal(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "Deployment.", "personaSuffix": "Global workspace."})
	must(prompt.Variable(ctx, "cwd", func(*systemprompt.AssembleContext) (string, bool) { return "/local", true }))
	must(prompt.Section(ctx, systemprompt.PromptSection{Name: "guidance", Order: 100, Text: "Use tools."}))
	key := &scopeKey{"environment"}
	fiber := mount(t, scoped(t, ctx, key), &Plugin{}, map[string]any{"prefix": "Preset.", "suffix": "Workspace {{cwd}}."})
	if text, _ := sectionText(t, prompt, key, PersonaSuffixSection); text != "Workspace {{cwd}}." {
		t.Fatal(text)
	}
	if got := render(t, prompt, key); got != identity+"\n\nPreset.\n\nUse tools.\n\nWorkspace /local." {
		t.Fatalf("%q", got)
	}
	if got := render(t, prompt, nil); !strings.Contains(got, "Global workspace.") {
		t.Fatalf("%q", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	restored := render(t, prompt, key)
	if !strings.Contains(restored, "Deployment.") || !strings.Contains(restored, "Global workspace.") || strings.Contains(restored, "Workspace /local.") {
		t.Fatalf("%q", restored)
	}
}

func TestShadowsTheDefaultEnvironmentWithAnOmittedOrEmptyValue(t *testing.T) {
	for _, environment := range []map[string]any{{}, {"suffix": ""}} {
		ctx, prompt := harness(t, map[string]any{"personaSuffix": "Global workspace."})
		key := &scopeKey{"empty-environment"}
		config := map[string]any{"prefix": "Preset."}
		for k, v := range environment {
			config[k] = v
		}
		mount(t, scoped(t, ctx, key), &Plugin{}, config)
		if got := render(t, prompt, key); strings.Contains(got, "Global workspace.") {
			t.Fatalf("%v: %q", environment, got)
		}
		if text, ok := sectionText(t, prompt, key, PersonaSuffixSection); !ok || text != "" {
			t.Fatalf("%v: %q %v", environment, text, ok)
		}
	}
}

func TestOverridesDeploymentDefaultsGloballyAndRestoresThemOnDisposal(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "deployment identity"})
	fiber := mount(t, ctx, &Plugin{}, map[string]any{"prefix": "composition identity"})
	if got := personaText(t, prompt, nil); got != "composition identity" {
		t.Fatal(got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := personaText(t, prompt, nil); got != "deployment identity" {
		t.Fatal(got)
	}
}

type sectionPlugin struct {
	name, text string
}

func (sectionPlugin) Name() string     { return "section" }
func (sectionPlugin) Inject() []string { return []string{systemprompt.ServiceName} }
func (p sectionPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	order := "DEPLOYMENT_PERSONA_PREFIX"
	if p.name == PersonaSuffixSection {
		order = "DEPLOYMENT_PERSONA_SUFFIX"
	}
	_, err := prompt.Section(ctx, systemprompt.PromptSection{Name: p.name, Order: prompt.GetSectionOrder(order), Text: p.text})
	return err
}

func TestResolvesTheNearestPrefixAndModeIndependentlyOfSuffixAndRegistrationOrder(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "Deployment."})
	parentKey, childKey := &scopeKey{"parent"}, &scopeKey{"child"}
	parent := scoped(t, ctx, parentKey)
	child := scoped(t, ctx, childKey)
	if _, err := scope.BindScopeParent(childKey, parentKey); err != nil {
		t.Fatal(err)
	}
	childPersona := mount(t, child, sectionPlugin{PersonaPrefixSection, "Child."}, nil)
	mount(t, parent, &Plugin{}, map[string]any{"prefix": "Parent only.", "suffix": "Inherited policy.", "complete": true})
	must(prompt.Section(ctx, systemprompt.PromptSection{Name: "guidance", Order: 100, Text: "Use tools."}))
	if got := render(t, prompt, childKey); got != identity+"\n\nChild.\n\nUse tools.\n\nInherited policy." {
		t.Fatalf("%q", got)
	}
	if got := render(t, prompt, parentKey); got != "Parent only." {
		t.Fatalf("%q", got)
	}
	if err := childPersona.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := render(t, prompt, childKey); got != "Parent only." {
		t.Fatalf("%q", got)
	}
}

func TestInheritsThePrefixWhenAChildConfiguresOnlyItsSuffix(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "Deployment."})
	parentKey, childKey := &scopeKey{"parent"}, &scopeKey{"child"}
	parent := scoped(t, ctx, parentKey)
	child := scoped(t, ctx, childKey)
	if _, err := scope.BindScopeParent(childKey, parentKey); err != nil {
		t.Fatal(err)
	}
	mount(t, parent, &Plugin{}, map[string]any{"prefix": "Parent.", "suffix": "Parent policy."})
	childPersona := mount(t, child, sectionPlugin{PersonaSuffixSection, "Child policy."}, nil)
	if got := render(t, prompt, childKey); got != identity+"\n\nParent.\n\nChild policy." {
		t.Fatalf("%q", got)
	}
	if err := childPersona.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := render(t, prompt, childKey); got != identity+"\n\nParent.\n\nParent policy." {
		t.Fatalf("%q", got)
	}
}

func TestStacksPersonaPluginsInTheSameScopeAndRestoresTheEarlierRegistration(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "Deployment."})
	key := &scopeKey{"stacked-persona"}
	s := scoped(t, ctx, key)
	first := mount(t, s, &Plugin{}, map[string]any{"prefix": "First.", "suffix": "First suffix."})
	second := mount(t, s, &Plugin{}, map[string]any{"prefix": "Second.", "suffix": "Second suffix."})
	if got := render(t, prompt, key); got != identity+"\n\nSecond.\n\nSecond suffix." {
		t.Fatalf("%q", got)
	}
	if err := second.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := render(t, prompt, key); got != identity+"\n\nFirst.\n\nFirst suffix." {
		t.Fatalf("%q", got)
	}
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := personaText(t, prompt, key); got != "Deployment." {
		t.Fatal(got)
	}
}

func TestShadowsTheDeploymentDefaultForOneScopeOnlyAndGivesTwoScopesIndependentPersonas(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "deployment identity"})
	first, second := &scopeKey{"a1"}, &scopeKey{"a2"}
	mount(t, scoped(t, ctx, first), &Plugin{}, map[string]any{"prefix": "first identity"})
	mount(t, scoped(t, ctx, second), &Plugin{}, map[string]any{"prefix": "second identity"})
	if personaText(t, prompt, first) != "first identity" || personaText(t, prompt, second) != "second identity" || personaText(t, prompt, nil) != "deployment identity" {
		t.Fatal("scopes are not independent")
	}
}

func TestShadowsTheDeploymentPersonaAwayEntirelyWhenItsTextIsEmpty(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "deployment identity"})
	key := &scopeKey{"a1"}
	mount(t, scoped(t, ctx, key), &Plugin{}, map[string]any{"prefix": ""})
	if text, ok := sectionText(t, prompt, key, PersonaPrefixSection); !ok || text != "" {
		t.Fatalf("%q %v", text, ok)
	}
	if got := personaText(t, prompt, nil); got != "deployment identity" {
		t.Fatal(got)
	}
}

func TestInterpolatesPromptVariablesStrictly(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": ""})
	key := &scopeKey{"a1"}
	must(prompt.Variable(ctx, "model", func(*systemprompt.AssembleContext) (string, bool) { return "deepseek-v4-pro", true }))
	mount(t, scoped(t, ctx, key), &Plugin{}, map[string]any{"prefix": "You run on {{model}}."})
	if got := personaText(t, prompt, key); got != "You run on {{model}}." {
		t.Fatal(got)
	}
	if got := render(t, prompt, key); !strings.Contains(got, "You run on deepseek-v4-pro.") {
		t.Fatalf("%q", got)
	}
}

func TestMakesACompletePersonaTheExactPrompt(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "deployment identity"})
	key := &scopeKey{"a1"}
	must(prompt.Section(ctx, systemprompt.PromptSection{Name: "global:extra", Order: 100, Text: "global guidance"}))
	mount(t, scoped(t, ctx, key), &Plugin{}, map[string]any{"prefix": "Only this.", "suffix": "{{unknown}}", "complete": true})
	assembly := assemble(t, prompt, key)
	if len(assembly.Sections) != 1 || assembly.Sections[0].Name != PersonaPrefixSection || assembly.Sections[0].Text != "Only this." || !assembly.Sections[0].Complete {
		t.Fatalf("%+v", assembly.Sections)
	}
	if got, err := systemprompt.RenderPrompt(assembly); err != nil || got != "Only this." {
		t.Fatalf("%q %v", got, err)
	}
}

func TestCanSuppressRuntimeContextForItsScopeWithoutChangingTheGlobalAssembly(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "deployment identity"})
	key := &scopeKey{"a1"}
	must(prompt.Context(ctx, systemprompt.PromptContext{Name: "policy", Order: 1, Text: "global policy"}))
	fiber := mount(t, scoped(t, ctx, key), &Plugin{}, map[string]any{"prefix": "Only this.", "includeRuntimeContext": false})
	if got := assemble(t, prompt, key).Contexts; len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	want := []systemprompt.AssembledContext{{Name: "policy", Text: "global policy"}}
	if got := assemble(t, prompt, nil).Contexts; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := assemble(t, prompt, key).Contexts; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

type applyPlugin struct{ key scope.ScopeKey }

func (applyPlugin) Name() string     { return "apply" }
func (applyPlugin) Inject() []string { return []string{systemprompt.ServiceName} }
func (p applyPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	s, err := scope.CreateScope(ctx, p.key, nil)
	if err != nil {
		return err
	}
	return Apply(s.Ctx, Config{Prefix: "Scoped identity."})
}

func TestKeepsRuntimeContextByDefaultWhenApplyBypassesSchemaDefaults(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "deployment identity"})
	key := &scopeKey{"a1"}
	must(prompt.Context(ctx, systemprompt.PromptContext{Name: "policy", Order: 1, Text: "global policy"}))
	mount(t, ctx, applyPlugin{key}, nil)
	want := []systemprompt.AssembledContext{{Name: "policy", Text: "global policy"}}
	if got := assemble(t, prompt, key).Contexts; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestRejectsAConfigWithoutPrefix(t *testing.T) {
	ctx, _ := harness(t, map[string]any{})
	fiber, err := ctx.Plugin(&Plugin{}, map[string]any{})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("a persona row without prefix activated")
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func TestKeepsCapturedPersonaValuesWhenItsPluginIsDisposedDuringAssembly(t *testing.T) {
	ctx, prompt := harness(t, map[string]any{"personaPrefix": "Deployment."})
	key := &scopeKey{"captured-persona"}
	fiber := mount(t, scoped(t, ctx, key), &Plugin{}, map[string]any{"prefix": "Captured."})
	entered := make(chan struct{})
	release := make(chan struct{})
	var once bool
	must(systemprompt.OnAssemble(ctx, func(_ context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		if !once {
			once = true
			close(entered)
			<-release
		}
		return next()
	}))
	pending := make(chan string, 1)
	go func() {
		assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: key})
		if err != nil {
			t.Error(err)
		}
		text, _ := systemprompt.RenderPrompt(assembly)
		pending <- text
	}()
	<-entered
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	close(release)
	if got := <-pending; !strings.Contains(got, "Captured.") {
		t.Fatalf("%q", got)
	}
	if got := render(t, prompt, key); !strings.Contains(got, "Deployment.") {
		t.Fatalf("%q", got)
	}
}
