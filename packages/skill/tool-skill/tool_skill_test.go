// Port of DSH packages/skill/tool-skill/tests/tool-skill.spec.ts.

package toolskill

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	skillfilesystem "github.com/zeokeel/zeokeel/packages/skill/skill-filesystem"
)

type bench struct {
	t      *testing.T
	root   cordis.Context
	home   string
	tools  *tools.ToolsService
	skills *skill.SkillRegistry
}

func mountPlugin(root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

func must(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mountPlugin(root, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// base mounts everything up to and including the skill providers.
func base(t *testing.T) *bench {
	t.Helper()
	home := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(t, root, session.Plugin{}, nil)
	must(t, root, sessionprojection.Plugin{}, nil)
	must(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	must(t, root, &tools.Plugin{}, nil)
	must(t, root, toolregistrynative.Plugin{}, nil)
	must(t, root, &coreagent.Plugin{}, nil)
	must(t, root, fslocal.Plugin{}, nil)
	must(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": home})
	must(t, root, skill.Plugin{}, nil)
	must(t, root, skillfilesystem.Plugin{}, map[string]any{"dshHome": filepath.Join(home, ".dsh"), "agentsHome": filepath.Join(home, ".agents"), "watch": false})
	b := &bench{t: t, root: root, home: home}
	b.tools, _ = cordis.Get(root, tools.Key)
	b.skills, _ = cordis.Get(root, skill.Key)
	return b
}

func setup(t *testing.T, config map[string]any) *bench {
	t.Helper()
	b := base(t)
	var value cordis.Value
	if config != nil {
		value = config
	}
	must(t, b.root, &Plugin{}, value)
	return b
}

func writeSkill(t *testing.T, root, name, description, policy, body string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if policy != "" {
		policy += "\n"
	}
	text := "---\nname: " + name + "\ndescription: " + description + "\n" + policy + "---\n\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) register(registration skill.SkillRegistration) func() {
	b.t.Helper()
	return b.registerIn(b.root, registration)
}

func (b *bench) registerIn(ctx cordis.Context, registration skill.SkillRegistration) func() {
	b.t.Helper()
	disposer, err := b.skills.Register(ctx, registration)
	if err != nil {
		b.t.Fatal(err)
	}
	return disposer.Dispose
}

type funcProvider struct {
	name string
	list func(skill.SkillLookupOptions) (skill.SkillProviderObservation, error)
	get  func(skill.SkillCandidate) (*skill.SkillDefinition, error)
}

func (p funcProvider) Name() string { return p.name }
func (p funcProvider) List(options skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	return p.list(options)
}
func (p funcProvider) Get(candidate skill.SkillCandidate, _ skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	if p.get == nil {
		return nil, nil
	}
	return p.get(candidate)
}

func (b *bench) provider(create func(control skill.SkillProviderControl) skill.SkillProvider) func() {
	b.t.Helper()
	disposer, err := b.skills.RegisterProvider(b.root, func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		return create(control), nil
	})
	if err != nil {
		b.t.Fatal(err)
	}
	return disposer.Dispose
}

func newSession(t *testing.T, id, cwd string) *session.Session {
	t.Helper()
	header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), Cwd: cwd}
	s, err := session.NewSession(session.SessionID(id), nil, header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// agentFor is DSH agentForCwd: a fresh agent whose session records cwd.
func (b *bench) agentFor(cwd string) *agenttest.Stub {
	b.t.Helper()
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		b.t.Fatal(err)
	}
	return agenttest.WithSession(b.root, newSession(b.t, "tool-skill-"+cwd, cwd))
}

// sessionAgent is DSH sessionAgent: an agent over a Session without a cwd
// (the working directory falls back to the bench home).
func (b *bench) sessionAgent(id string) *agenttest.Stub {
	b.t.Helper()
	return agenttest.WithSession(b.root, newSession(b.t, id, ""))
}

func appendUser(t *testing.T, s *session.Session, message llm.Message, intent *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	if intent == nil {
		intent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	event, err := s.Append(session.EventUserMessage, message, intent)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func rawSource(kind string, fields string) llm.MessageSource {
	raw := `{"kind":"` + kind + `"` + fields + `}`
	return llm.MessageSource{Kind: kind, Raw: json.RawMessage(raw)}
}

func userText(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
}

func openMessageTurn(t *testing.T, s *session.Session) {
	t.Helper()
	if _, err := s.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	appendUser(t, s, userText("turn 1"), nil)
}

func (b *bench) waterfall(c context.Context, agent coreagent.Agent, messages []llm.Message, terminal coreagent.PreStepDecision) (coreagent.PreStepDecision, error) {
	if c == nil {
		c = context.Background()
	}
	payload := coreagent.PreStepPayload{Messages: messages, Turn: 1, Step: 1, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}}
	return coreagent.Waterfall(coreagent.AgentEvents(b.root, agent, nil), c, coreagent.EventPreStep, payload,
		func(context.Context) (coreagent.PreStepDecision, error) { return terminal, nil })
}

// fireStep runs one pre-step dispatch and appends every admitted message.
func (b *bench) fireStep(c context.Context, agent coreagent.Agent) error {
	decision, err := b.waterfall(c, agent, nil, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{}})
	if err != nil {
		return err
	}
	if decision.Kind == coreagent.DecisionEnter {
		for _, message := range decision.Messages {
			appendUser(b.t, agent.Session(), message, nil)
		}
	}
	return nil
}

func (b *bench) mustFire(agent coreagent.Agent) {
	b.t.Helper()
	if err := b.fireStep(nil, agent); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) proposeStep(agent coreagent.Agent, messages ...llm.Message) coreagent.PreStepDecision {
	b.t.Helper()
	decision, err := b.waterfall(nil, agent, messages, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: messages})
	if err != nil {
		b.t.Fatal(err)
	}
	return decision
}

func (b *bench) composePrefixFor(agent coreagent.Agent) []llm.Message {
	b.t.Helper()
	b.mustFire(agent)
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		b.t.Fatal(err)
	}
	return messages
}

func (b *bench) composePrefix(cwd string) []llm.Message {
	b.t.Helper()
	return b.composePrefixFor(b.agentFor(cwd))
}

type catalogEvent struct {
	seq     session.SessionSeq
	source  map[string]any
	raw     string
	content string
}

func catalogMessages(t *testing.T, s *session.Session) []catalogEvent {
	t.Helper()
	var out []catalogEvent
	for _, event := range s.Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind != SourceKindSkillCatalog {
			continue
		}
		var source map[string]any
		_ = json.Unmarshal(message.Source.Raw, &source)
		content, _ := json.Marshal(message.Content)
		out = append(out, catalogEvent{seq: event.Seq, source: source, raw: string(message.Source.Raw), content: string(content)})
	}
	return out
}

func (b *bench) execute(agent coreagent.Agent, callID, name string) tools.ToolExecutionResult {
	b.t.Helper()
	input := tools.ToolBatchInput{
		Signal: context.Background(),
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(callID), Name: "skill", Arguments: `{"name":` + jsonQuote(name) + `}`}},
	}
	if agent != nil {
		input.Agent = agent
	}
	batch, err := b.tools.Execute(input)
	if err != nil {
		b.t.Fatal(err)
	}
	return batch.Results[0].Result
}

func jsonQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func resultText(t *testing.T, result tools.ToolExecutionResult) string {
	t.Helper()
	if len(result.Content) == 0 || result.Content[0].Type != llm.BlockText {
		t.Fatalf("expected text tool result: %+v", result)
	}
	return result.Content[0].Text
}

func names(t *testing.T, defs []*tools.ToolDefinition) []string {
	t.Helper()
	out := []string{}
	for _, def := range defs {
		out = append(out, def.Name)
	}
	return out
}

func TestRegistersTheSkillToolSchemaAndRemovesItOnDispose(t *testing.T) {
	b := base(t)
	b.register(skill.SkillRegistration{Name: "lifecycle-skill", Description: "Lifecycle", Source: "runtime", Content: "body"})
	fiber := must(t, b.root, &Plugin{}, nil)
	all, _ := b.tools.GetAll(nil)
	if got := names(t, all); !slices.Equal(got, []string{"skill"}) {
		t.Fatal(got)
	}
	if got := b.composePrefix(filepath.Join(b.home, "workspace")); len(got) != 1 {
		t.Fatal(got)
	}
	def, _ := b.tools.Get("skill", nil)
	view, _ := json.Marshal(def.PresentCall(json.RawMessage(`{"name":"project-skill"}`)))
	if string(view) != `{"card":"generic","title":"Load skill project-skill","kind":"read","rawInput":"project-skill"}` {
		t.Fatal(string(view))
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if all, _ := b.tools.GetAll(nil); len(all) != 0 {
		t.Fatal(names(t, all))
	}
	if got := b.composePrefix(filepath.Join(b.home, "workspace")); len(got) != 0 {
		t.Fatal(got)
	}
	if err := Apply(b.root, Config{}); err != nil {
		t.Fatal(err)
	}
	all, _ = b.tools.GetAll(nil)
	if got := names(t, all); !slices.Equal(got, []string{"skill"}) {
		t.Fatal(got)
	}
}

func TestForwardsTheStepAbortSignalToSkillDiscovery(t *testing.T) {
	b := setup(t, nil)
	var seen context.Context
	b.provider(func(skill.SkillProviderControl) skill.SkillProvider {
		return funcProvider{name: "signal-probe", list: func(options skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
			seen = options.Signal
			return skill.CompleteObservation(), nil
		}}
	})
	c, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := b.fireStep(c, b.agentFor(filepath.Join(b.home, "workspace"))); err != nil {
		t.Fatal(err)
	}
	if seen == nil {
		t.Fatal("no signal")
	}
	cancel()
	if seen.Err() == nil {
		t.Fatal("discovery signal does not follow the step signal")
	}
}

func TestInjectsAStableDurableNameAndDescriptionCatalogAtTheFirstStep(t *testing.T) {
	b := setup(t, map[string]any{"catalogDescriptionMaxLength": 50})
	b.register(skill.SkillRegistration{
		Name: "z-skill", Description: strings.Repeat("Long   description ", 5), WhenToUse: "Never render this routing hint.",
		Source: "secret-source", Provider: "runtime", ResourceBase: &skill.SkillResourceBase{Kind: "directory", Path: "/secret/path"}, Content: "Secret body.",
	})
	b.register(skill.SkillRegistration{Name: "a-skill", Description: "Use {{placeholder}} <safely> & carefully.", Source: "runtime", Provider: "runtime", Content: "A body."})
	b.register(skill.SkillRegistration{Name: "model-only-skill", Description: "Model-only skill.", Invocation: &skill.SkillInvocationPolicy{ModelInvocable: true}, Source: "runtime", Content: "Model-only body."})
	b.register(skill.SkillRegistration{Name: "user-only-skill", Description: "User-only skill.", Invocation: &skill.SkillInvocationPolicy{UserInvocable: true}, Source: "runtime", Content: "User-only body."})
	if _, err := coreagent.OnPreStep(b.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject {
			return decision, err
		}
		decision.Messages = append(slices.Clone(decision.Messages), llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("later contribution")}, rawSource("later-contribution", "")))
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}

	prefix := b.composePrefix(filepath.Join(b.home, "workspace"))
	if len(prefix) != 2 || prefix[0].Content[0].Text != "later contribution" || prefix[0].Source.Kind != "later-contribution" {
		t.Fatalf("%+v", prefix)
	}
	catalog := prefix[1]
	source := catalog.Source.Raw
	wantSource := `{"kind":"skill-catalog","form":"catalog","entries":[{"name":"a-skill","description":"Use {{placeholder}} <safely> & carefully."},{"name":"model-only-skill","description":"Model-only skill."},{"name":"z-skill","description":"Long description Long description Long descript..."}]}`
	if catalog.Role != llm.RoleUser || string(source) != wantSource {
		t.Fatalf("%s\n%s", catalog.Role, source)
	}
	wantText := strings.Join([]string{
		"<system-reminder>",
		"A skill is a reusable set of task-specific instructions. The following skills are available in this session:",
		"",
		"<available_skills>",
		"- `a-skill`: Use {{placeholder}} &lt;safely&gt; &amp; carefully.",
		"- `model-only-skill`: Model-only skill.",
		"- `z-skill`: Long description Long description Long descript...",
		"</available_skills>",
		"",
		"If the user names a skill, or the task clearly matches a skill's description, call the `skill` tool with the exact skill name before taking task actions. Load all applicable skills, then follow their full instructions. This catalog contains summaries only; do not infer or follow a skill's instructions until it has been loaded.",
		"A user may also invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool again for that skill.",
		"</system-reminder>",
	}, "\n")
	if len(catalog.Content) != 1 || catalog.Content[0].Text != wantText {
		t.Fatalf("%+v", catalog.Content)
	}
	rendered, _ := json.Marshal(catalog)
	for _, secret := range []string{"whenToUse", "secret-source", "/secret/path", "Secret body", "user-only-skill"} {
		if strings.Contains(string(rendered), secret) {
			t.Fatalf("catalog leaks %q", secret)
		}
	}
	prompt, _ := cordis.Get(b.root, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: b.agentFor(filepath.Join(b.home, "workspace"))})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := systemprompt.RenderPrompt(assembly); strings.Contains(text, "<available_skills>") {
		t.Fatal(text)
	}
}

func TestDoesNotInjectACatalogWhenNoModelInvocableSkillsAreAvailable(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "user-only-skill", Description: "User-only skill", Invocation: &skill.SkillInvocationPolicy{UserInvocable: true}, Source: "runtime", Content: "User-only body."})
	agent := b.agentFor(filepath.Join(b.home, "workspace"))
	if got := b.composePrefixFor(agent); len(got) != 0 {
		t.Fatal(got)
	}
	if got := b.composePrefixFor(agent); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestReportsIncompleteEmptyDiscoveryAndPublishesRecoveryWithoutAnEntryChange(t *testing.T) {
	b := setup(t, nil)
	failing := true
	var invalidate func()
	b.provider(func(control skill.SkillProviderControl) skill.SkillProvider {
		invalidate = control.Invalidate
		return funcProvider{name: "recovering", list: func(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
			if failing {
				return skill.SkillProviderObservation{}, errors.New("temporarily unavailable")
			}
			return skill.CompleteObservation(), nil
		}}
	})
	s := newSession(t, "incomplete-prefix", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)

	b.composePrefixFor(agent)
	catalogs := catalogMessages(t, s)
	if len(catalogs) != 1 || catalogs[0].raw != `{"kind":"skill-catalog","form":"catalog","entries":[],"incomplete":true}` {
		t.Fatalf("%+v", catalogs)
	}
	initial := catalogs[0].content
	if !strings.Contains(initial, "No skills could be confirmed in this discovery attempt.") ||
		!strings.Contains(initial, "Discovery will be retried on the next request.") ||
		strings.Contains(initial, "The following skills are available") || strings.Contains(initial, "If the user names a skill") {
		t.Fatal(initial)
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 1 {
		t.Fatal(got)
	}
	failing = false
	invalidate()
	b.mustFire(agent)
	catalogs = catalogMessages(t, s)
	if len(catalogs) != 2 || catalogs[1].raw != `{"kind":"skill-catalog","form":"catalog","update":true,"entries":[]}` {
		t.Fatalf("%+v", catalogs)
	}
}

func TestDistinguishesAnIncompleteEmptyReplacementFromConfirmedRemovalAndRepublishesRecovery(t *testing.T) {
	b := setup(t, nil)
	definition := skill.SkillRegistration{Name: "recovering-skill", Description: "Recovering skill", Source: "runtime", Content: "Recovered body."}
	unregister := b.register(definition)
	s := newSession(t, "incomplete-empty-update", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	b.composePrefixFor(agent)
	unregister()
	unregisterFailure := b.provider(func(skill.SkillProviderControl) skill.SkillProvider {
		return funcProvider{name: "unavailable", list: func(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
			return skill.SkillProviderObservation{}, errors.New("temporarily unavailable")
		}}
	})

	b.mustFire(agent)
	update := catalogMessages(t, s)[1]
	if update.source["update"] != true || update.source["incomplete"] != true || len(update.source["entries"].([]any)) != 0 {
		t.Fatal(update.raw)
	}
	text := update.content
	if !strings.Contains(text, "No skills could be confirmed in this discovery attempt.") ||
		!strings.Contains(text, "Discovery will be retried on the next request.") ||
		!strings.Contains(text, "Do not use names from earlier skill catalogs.") ||
		strings.Contains(text, "No skills are currently available") || strings.Contains(text, "Listed skills remain available") {
		t.Fatal(text)
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 2 {
		t.Fatal(got)
	}

	unregisterFailure()
	b.register(definition)
	b.mustFire(agent)
	if got := catalogMessages(t, s)[2].raw; got != `{"kind":"skill-catalog","form":"catalog","update":true,"entries":[{"name":"recovering-skill","description":"Recovering skill"}]}` {
		t.Fatal(got)
	}
}

func TestRecordsAnEmptyBaselineAcrossRepeatedStepObservations(t *testing.T) {
	b := setup(t, nil)
	s := newSession(t, "empty-step", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	b.mustFire(agent)
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestDeduplicatesOrReplacesACatalogAlreadyProposedForTheSameStep(t *testing.T) {
	b := setup(t, nil)
	disposeFirst := b.register(skill.SkillRegistration{Name: "first-skill", Description: "First skill", Source: "runtime", Content: "First body."})
	s := newSession(t, "proposed-catalog", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	b.mustFire(agent)
	events := s.Events()
	initial, err := session.DecodeData[llm.Message](events[len(events)-1])
	if err != nil || initial.Source.Kind != SourceKindSkillCatalog {
		t.Fatal(err, initial)
	}

	duplicate := b.proposeStep(agent, initial)
	if duplicate.Kind != coreagent.DecisionEnter || len(duplicate.Messages) != 0 {
		t.Fatalf("%+v", duplicate)
	}

	b.register(skill.SkillRegistration{Name: "second-skill", Description: "Second skill", Source: "runtime", Content: "Second body."})
	companion := userText("keep this message")
	replaced := b.proposeStep(agent, companion, initial)
	if replaced.Kind != coreagent.DecisionEnter || len(replaced.Messages) != 2 {
		t.Fatalf("%+v", replaced)
	}
	if replaced.Messages[0].ID != companion.ID || replaced.Messages[1].ID == initial.ID {
		t.Fatalf("%+v", replaced.Messages)
	}
	if !strings.Contains(replaced.Messages[1].Content[0].Text, "second-skill") {
		t.Fatal(replaced.Messages[1].Content)
	}
	disposeFirst()
}

func catalogText(entries ...string) string {
	return strings.Join(append(append([]string{"<system-reminder>", "<available_skills>"}, entries...), "</available_skills>", "</system-reminder>"), "\n")
}

func TestRemovesAStaleProposedCatalogBeforeTheFirstEmptyBaseline(t *testing.T) {
	b := setup(t, nil)
	s := newSession(t, "proposed-empty-catalog", "")
	malformed := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("preserve unreadable claimed context")}, rawSource("skill-catalog", `,"form":"catalog"`))
	stale := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(catalogText("- `stale-skill`: Stale skill"))},
		rawSource("skill-catalog", `,"form":"catalog","entries":[{"name":"stale-skill","description":"Stale skill"}]`))
	decision := b.proposeStep(agenttest.WithSession(b.root, s), malformed, stale)
	if decision.Kind != coreagent.DecisionEnter || len(decision.Messages) != 1 || decision.Messages[0].ID != malformed.ID {
		t.Fatalf("%+v", decision)
	}
}

func TestKeepsAProposedCatalogThatAlreadyMatchesTheCurrentSnapshot(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "first-skill", Description: "First skill", Source: "runtime", Content: "First body."})
	s := newSession(t, "matching-proposal", "")
	proposed := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(catalogText("- `first-skill`: First skill"))},
		rawSource("skill-catalog", `,"form":"catalog","entries":[{"name":"first-skill","description":"First skill"}]`))
	decision := b.proposeStep(agenttest.WithSession(b.root, s), proposed)
	if decision.Kind != coreagent.DecisionEnter || len(decision.Messages) != 1 || decision.Messages[0].ID != proposed.ID {
		t.Fatalf("%+v", decision)
	}
}

func TestInjectsCompleteReplacementCatalogsForAdditionsAndAnEmptyTombstoneForRemovals(t *testing.T) {
	b := setup(t, nil)
	disposeFirst := b.register(skill.SkillRegistration{Name: "first-skill", Description: "First skill", Source: "runtime", Content: "First body."})
	s := newSession(t, "dynamic-catalog", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	prefix, _ := json.Marshal(b.composePrefixFor(agent))
	if !strings.Contains(string(prefix), "first-skill") {
		t.Fatal(string(prefix))
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 1 {
		t.Fatal(got)
	}
	disposeSecond := b.register(skill.SkillRegistration{Name: "second-skill", Description: "Second skill", Source: "runtime", Content: "Second body."})
	b.mustFire(agent)
	addition := catalogMessages(t, s)[1]
	if !strings.Contains(addition.content, "first-skill") || !strings.Contains(addition.content, "second-skill") {
		t.Fatal(addition.content)
	}
	disposeSecond()
	disposeFirst()
	b.mustFire(agent)
	removal := catalogMessages(t, s)[2]
	if !strings.Contains(removal.content, "No skills are currently available") || strings.Contains(removal.content, "first-skill") || strings.Contains(removal.content, "second-skill") {
		t.Fatal(removal.content)
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 3 {
		t.Fatal(got)
	}
}

func TestResumesFromTheDurableEntriesOfTheLatestVisibleCatalog(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "resumed-skill", Description: "Resumed skill", Source: "runtime", Content: "Resumed body."})
	s := newSession(t, "catalog-resume", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	appendUser(t, s, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("prose a reader cannot rely on")},
		rawSource("skill-catalog", `,"form":"catalog","entries":[{"name":"old-skill","description":"Old skill"}]`)), nil)
	appendUser(t, s, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(catalogText("- `resumed-skill`: Resumed skill"))}, rawSource("dsh-tool-skill", "")), nil)

	b.mustFire(agent)
	catalogs := catalogMessages(t, s)
	if len(catalogs) != 2 {
		t.Fatal(catalogs)
	}
	latest := catalogs[1]
	if latest.raw != `{"kind":"skill-catalog","form":"catalog","update":true,"entries":[{"name":"resumed-skill","description":"Resumed skill"}]}` || !strings.Contains(latest.content, "resumed-skill") {
		t.Fatal(latest.raw, latest.content)
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 2 {
		t.Fatal(got)
	}
}

func TestTreatsAMalformedDurableCatalogAsUnrecognizableInsteadOfFailingTheStep(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "live-skill", Description: "Live skill", Source: "runtime", Content: "Live body."})
	s := newSession(t, "catalog-malformed", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	for _, fields := range []string{
		`,"form":"catalog"`,
		`,"form":"catalog","entries":null`,
		`,"form":"catalog","entries":"not-an-array"`,
		`,"form":"catalog","entries":[null]`,
		`,"form":"catalog","entries":[{"name":"x"}]`,
		`,"form":"catalog","entries":[{"description":"no name"}]`,
	} {
		appendUser(t, s, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("unreadable catalog")}, rawSource("skill-catalog", fields)), nil)
	}
	if err := b.fireStep(nil, agent); err != nil {
		t.Fatal(err)
	}
	var published []catalogEvent
	for _, event := range catalogMessages(t, s) {
		if _, _, ok := readCatalogEntries(json.RawMessage(event.raw)); ok {
			published = append(published, event)
		}
	}
	if len(published) != 1 || published[0].source["form"] != "catalog" || !strings.Contains(published[0].content, "live-skill") {
		t.Fatal(published)
	}
	if _, has := published[0].source["update"]; has {
		t.Fatal(published[0].raw)
	}
}

func TestReEstablishesTheCurrentCatalogAfterCompactionHidesItsDurableMessage(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "first-skill", Description: "First skill", Source: "runtime", Content: "First body."})
	s := newSession(t, "catalog-compaction", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	prefix, _ := json.Marshal(b.composePrefixFor(agent))
	if !strings.Contains(string(prefix), "first-skill") {
		t.Fatal(string(prefix))
	}
	initial := catalogMessages(t, s)[0]
	appendUser(t, s, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted history")}, rawSource("compact-checkpoint", `,"compactionId":"skill-compaction"`)),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(initial.seq, initial.seq), SourceEventSeqs: []session.SessionSeq{initial.seq}})
	b.mustFire(agent)
	catalogs := catalogMessages(t, s)
	if len(catalogs) != 2 || !strings.Contains(catalogs[1].content, "first-skill") {
		t.Fatal(catalogs)
	}
}

func TestKeepsBodyOnlyEditsOutOfTheCatalogAndLoadsTheLatestBodyOnDemand(t *testing.T) {
	b := base(t)
	root := filepath.Join(b.home, ".dsh", "skills")
	writeSkill(t, root, "body-skill", "Stable description", "", "First body.")
	must(t, b.root, &Plugin{}, nil)
	s := newSession(t, "body-refresh", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	prefix, _ := json.Marshal(b.composePrefixFor(agent))
	if !strings.Contains(string(prefix), "Stable description") {
		t.Fatal(string(prefix))
	}
	writeSkill(t, root, "body-skill", "Stable description", "", "Second body.")
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 1 {
		t.Fatal(got)
	}
	result := b.execute(agent, "body-refresh", "body-skill")
	text := resultText(t, result)
	if result.IsError || !strings.Contains(text, "Second body.") || strings.Contains(text, "First body.") {
		t.Fatal(text)
	}
}

func TestResolvesTheLayeredRegistryAsTheCallingAgentSeesIt(t *testing.T) {
	b := setup(t, nil)
	agent := b.agentFor(filepath.Join(b.home, "workspace", "scoped"))
	scoped, err := scope.CreateScope(b.root, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.registerIn(scoped.Ctx, skill.SkillRegistration{Name: "preset-only-skill", Description: "Visible to the scoped agent alone", Source: "preset", Content: "Preset-only body."})
	if prefix, _ := json.Marshal(b.composePrefixFor(agent)); !strings.Contains(string(prefix), "preset-only-skill") {
		t.Fatal(string(prefix))
	}
	if prefix, _ := json.Marshal(b.composePrefix(filepath.Join(b.home, "workspace", "other"))); strings.Contains(string(prefix), "preset-only-skill") {
		t.Fatal(string(prefix))
	}
	if result := b.execute(agent, "scoped-load", "preset-only-skill"); result.IsError || !strings.Contains(resultText(t, result), "Preset-only body.") {
		t.Fatalf("%+v", result)
	}
	if result := b.execute(b.agentFor(filepath.Join(b.home, "workspace", "other")), "foreign-load", "preset-only-skill"); !result.IsError {
		t.Fatalf("%+v", result)
	}
	_ = scoped.Dispose()
}

func TestKeepsReadableSkillsLoadableAndPublishesAdditionsDuringIncompleteDiscovery(t *testing.T) {
	b := setup(t, nil)
	disposeStable := b.register(skill.SkillRegistration{Name: "stable-skill", Description: "Stable skill", Source: "runtime", Content: "Stable body."})
	s := newSession(t, "incomplete-catalog", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	if prefix, _ := json.Marshal(b.composePrefixFor(agent)); !strings.Contains(string(prefix), "stable-skill") {
		t.Fatal(string(prefix))
	}
	b.provider(func(skill.SkillProviderControl) skill.SkillProvider {
		return funcProvider{name: "failing", list: func(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
			return skill.SkillProviderObservation{}, errors.New("temporarily unavailable")
		}}
	})
	b.mustFire(agent)
	catalogs := catalogMessages(t, s)
	if len(catalogs) != 2 || catalogs[1].raw != `{"kind":"skill-catalog","form":"catalog","update":true,"entries":[{"name":"stable-skill","description":"Stable skill"}],"incomplete":true}` {
		t.Fatal(catalogs)
	}
	if !strings.Contains(catalogs[1].content, "Some skills could not be checked") {
		t.Fatal(catalogs[1].content)
	}
	if result := b.execute(agent, "partial-load", "stable-skill"); result.IsError || !strings.Contains(resultText(t, result), "Stable body.") {
		t.Fatalf("%+v", result)
	}
	b.register(skill.SkillRegistration{Name: "new-skill", Description: "New skill", Source: "runtime", Content: "New body."})
	disposeStable()
	b.mustFire(agent)
	if got := catalogMessages(t, s)[2].raw; got != `{"kind":"skill-catalog","form":"catalog","update":true,"entries":[{"name":"new-skill","description":"New skill"}],"incomplete":true}` {
		t.Fatal(got)
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 3 {
		t.Fatal(got)
	}
}

func TestPublishesAnIncompleteInitialCatalogAndClearsItsNoticeAfterRecovery(t *testing.T) {
	b := setup(t, nil)
	complete := false
	b.provider(func(skill.SkillProviderControl) skill.SkillProvider {
		return funcProvider{name: "partial", list: func(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
			return skill.SkillProviderObservation{Candidates: []skill.SkillCandidate{}, Complete: complete}, nil
		}}
	})
	b.register(skill.SkillRegistration{Name: "readable-skill", Description: "Readable", Source: "runtime", Content: "Body."})
	s := newSession(t, "partial-initial", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	b.composePrefixFor(agent)
	if got := catalogMessages(t, s)[0].raw; got != `{"kind":"skill-catalog","form":"catalog","entries":[{"name":"readable-skill","description":"Readable"}],"incomplete":true}` {
		t.Fatal(got)
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 1 {
		t.Fatal(got)
	}
	complete = true
	b.mustFire(agent)
	catalogs := catalogMessages(t, s)
	if len(catalogs) != 2 {
		t.Fatal(catalogs)
	}
	if _, has := catalogs[1].source["incomplete"]; has || strings.Contains(catalogs[1].content, "Some skills could not be checked") {
		t.Fatal(catalogs[1].raw)
	}
}

func TestKeepsCatalogGuidanceWhenTheCallingAgentRestrictsTheShippedSkillTool(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "listed-skill", Description: "Listed", Source: "runtime", Content: "body"})
	s := newSession(t, "restricted-catalog", "")
	agent := agenttest.WithSession(b.root, s)
	openMessageTurn(t, s)
	scoped, err := scope.CreateScope(b.root, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.tools.Restrict(scoped.Ctx, tools.ToolRestriction{Deny: []string{"skill"}}); err != nil {
		t.Fatal(err)
	}
	if def, _ := b.tools.Get("skill", agent); def != nil {
		t.Fatal("restricted tool still visible")
	}
	b.mustFire(agent)
	if got := catalogMessages(t, s); len(got) != 1 {
		t.Fatal(got)
	}
	if got := b.composePrefix(filepath.Join(b.home, "workspace")); len(got) != 1 {
		t.Fatal(got)
	}
	_ = scoped.Dispose()
}

func TestKeepsShippedCatalogGuidanceForAnAgentWhoseScopeShadowsTheSkillTool(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "listed-skill", Description: "Listed", Source: "runtime", Content: "body"})
	agent := b.agentFor(filepath.Join(b.home, "workspace"))
	scoped, err := scope.CreateScope(b.root, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	shadow, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name: "skill", Description: "A scoped tool with unrelated semantics.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(struct{}, string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock("shadow")} },
		},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return "shadow", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.tools.Register(scoped.Ctx, shadow); err != nil {
		t.Fatal(err)
	}
	scopedDef, _ := b.tools.Get("skill", agent)
	globalDef, _ := b.tools.Get("skill", nil)
	if scopedDef == globalDef {
		t.Fatal("expected a shadowing definition")
	}
	if got := b.composePrefixFor(agent); len(got) != 1 {
		t.Fatal(got)
	}
	if got := b.composePrefix(filepath.Join(b.home, "workspace", "other")); len(got) != 1 {
		t.Fatal(got)
	}
	_ = scoped.Dispose()
}

func TestValidatesTheCatalogDescriptionCap(t *testing.T) {
	b := base(t)
	_, err := mountPlugin(b.root, &Plugin{}, map[string]any{"catalogDescriptionMaxLength": 2})
	if err == nil || !strings.Contains(err.Error(), "greater than or equal to 3") {
		t.Fatal(err)
	}
}

func TestLoadsASkillForTheCallingAgentCwd(t *testing.T) {
	b := setup(t, nil)
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, filepath.Join(project, ".dsh", "skills"), "project-skill", "Project skill", "", "Project instructions.")

	result := b.execute(b.agentFor(project), "c1", "project-skill")
	if result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	base := filepath.Join(project, ".dsh", "skills", "project-skill")
	if got := string(result.Value); got != `{"name":"project-skill","provider":"filesystem","resourceBase":{"kind":"directory","path":`+jsonQuote(base)+`},"content":"Project instructions."}` {
		t.Fatal(got)
	}
	text := resultText(t, result)
	if text != strings.Join([]string{
		`<skill_content name="project-skill">`,
		"<skill_resources>",
		"Base directory for this skill: " + base,
		"Resolve relative paths mentioned by this skill against the base directory before using them. Load referenced resources only as needed.",
		"</skill_resources>",
		"",
		"<skill_instructions>",
		"Project instructions.",
		"</skill_instructions>",
		"</skill_content>",
	}, "\n") {
		t.Fatal(text)
	}
}

func TestRendersProviderManagedResourceHintsForNonLocalSkills(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "opaque-skill", Description: "Opaque skill", Source: "runtime", Provider: "runtime", ResourceBase: &skill.SkillResourceBase{Kind: "opaque", Description: "runtime memory"}, Content: "Opaque instructions."})
	b.register(skill.SkillRegistration{Name: "url-skill", Description: "URL skill", Source: "runtime", Provider: "runtime", ResourceBase: &skill.SkillResourceBase{Kind: "url", URL: "https://skills.example.test/url-skill"}, Content: "URL instructions."})
	b.register(skill.SkillRegistration{Name: "provider-skill", Description: "Provider skill", Source: "runtime", Provider: "runtime", Content: "Provider instructions."})
	for name, want := range map[string]string{
		"opaque-skill":   "<skill_resources>\nResources for this skill: runtime memory\nLoad referenced resources only as needed.\n</skill_resources>",
		"url-skill":      "<skill_resources>\nBase URL for this skill: https://skills.example.test/url-skill\nResolve relative URLs mentioned by this skill against the base URL before using them. Load referenced resources only as needed.\n</skill_resources>",
		"provider-skill": "<skill_resources>\nResources for this skill are managed by provider \"runtime\".\nLoad referenced resources only as needed.\n</skill_resources>",
	} {
		if text := resultText(t, b.execute(nil, "c-"+name, name)); !strings.Contains(text, want) {
			t.Fatal(name, text)
		}
	}
}

func TestRejectsAnUnknownResourceBaseKindAtTheCanonicalOutputBoundary(t *testing.T) {
	b := setup(t, nil)
	b.register(skill.SkillRegistration{Name: "rogue-resource-skill", Description: "Rogue resource skill", Source: "runtime", Provider: "runtime", ResourceBase: &skill.SkillResourceBase{Kind: "future"}, Content: "Rogue instructions."})
	result := b.execute(nil, "c5", "rogue-resource-skill")
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != "INVALID_TOOL_OUTPUT" {
		t.Fatalf("%+v", result)
	}
	if text := resultText(t, result); !strings.Contains(text, "value.resourceBase") {
		t.Fatal(text)
	}
}

func TestReturnsIsErrorForUnknownInvalidAndModelDisabledSkills(t *testing.T) {
	b := base(t)
	writeSkill(t, filepath.Join(b.home, ".dsh", "skills"), "hidden-skill", "Hidden skill", "disable-model-invocation: true", "Hidden instructions.")
	must(t, b.root, &Plugin{}, nil)
	b.register(skill.SkillRegistration{Name: "model-only-skill", Description: "Model-only skill", Invocation: &skill.SkillInvocationPolicy{ModelInvocable: true}, Source: "runtime", Content: "Model-only instructions."})

	unknown := b.execute(nil, "c1", "missing")
	invalid := b.execute(nil, "c2", "Bad_Name")
	disabled := b.execute(nil, "c3", "hidden-skill")
	modelOnly := b.execute(nil, "c4", "model-only-skill")
	if !unknown.IsError || !invalid.IsError || !disabled.IsError || modelOnly.IsError {
		t.Fatal(unknown.IsError, invalid.IsError, disabled.IsError, modelOnly.IsError)
	}
	if info := unknown.Error.Info; info == nil || *info != (tools.ToolErrorInfo{Name: "SkillError", Code: "SKILL_NOT_FOUND"}) {
		t.Fatalf("%+v", info)
	}
	if invalid.Error.Message != `invalid arguments: invalid skill name "Bad_Name"` || *invalid.Error.Info != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatalf("%+v %+v", invalid.Error, invalid.Error.Info)
	}
	if info := disabled.Error.Info; info == nil || *info != (tools.ToolErrorInfo{Name: "SkillError", Code: "SKILL_NOT_MODEL_INVOCABLE"}) {
		t.Fatalf("%+v", info)
	}
	if text := resultText(t, unknown); !strings.Contains(text, `skill "missing" is unknown or no longer available`) {
		t.Fatal(text)
	}
}

func TestChecksModelPolicyBeforeProviderLoadingAndRechecksTheLoadedDefinition(t *testing.T) {
	b := setup(t, nil)
	var getCalls []string
	candidate := func(name string, model bool) skill.SkillCandidate {
		return skill.SkillCandidate{
			SkillSummary: skill.SkillSummary{Name: name, Description: name, Invocation: skill.SkillInvocationPolicy{ModelInvocable: model, UserInvocable: true}, Provider: "policy-probe", Source: "test"},
			Rank:         1, Locator: name,
		}
	}
	b.provider(func(skill.SkillProviderControl) skill.SkillProvider {
		return funcProvider{
			name: "policy-probe",
			list: func(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
				return skill.CompleteObservation(candidate("denied-skill", false), candidate("policy-race-skill", true), candidate("vanishing-skill", true)), nil
			},
			get: func(c skill.SkillCandidate) (*skill.SkillDefinition, error) {
				getCalls = append(getCalls, c.Name)
				if c.Name == "vanishing-skill" {
					return nil, nil
				}
				summary := c.SkillSummary
				summary.Invocation = skill.SkillInvocationPolicy{UserInvocable: true}
				return &skill.SkillDefinition{SkillSummary: summary, Content: "Instructions must not be disclosed."}, nil
			},
		}
	})
	denied := b.execute(nil, "c6", "denied-skill")
	raced := b.execute(nil, "c7", "policy-race-skill")
	vanished := b.execute(nil, "c8", "vanishing-skill")
	if !denied.IsError || !raced.IsError || !vanished.IsError {
		t.Fatal(denied, raced, vanished)
	}
	if !slices.Equal(getCalls, []string{"policy-race-skill", "vanishing-skill"}) {
		t.Fatal(getCalls)
	}
	for _, result := range []tools.ToolExecutionResult{denied, raced} {
		if *result.Error.Info != (tools.ToolErrorInfo{Name: "SkillError", Code: "SKILL_NOT_MODEL_INVOCABLE"}) {
			t.Fatalf("%+v", result.Error.Info)
		}
		text := resultText(t, result)
		if !strings.Contains(text, "is not available for model invocation") || strings.Contains(text, "Instructions must not be disclosed.") {
			t.Fatal(text)
		}
	}
	if *vanished.Error.Info != (tools.ToolErrorInfo{Name: "SkillError", Code: "SKILL_NOT_FOUND"}) {
		t.Fatalf("%+v", vanished.Error.Info)
	}
	if text := resultText(t, vanished); !strings.Contains(text, `skill "vanishing-skill" is unknown or no longer available`) {
		t.Fatal(text)
	}
}

// user-explicit invocation injection

func gesture(text string) llm.Message { return userText(text) }

func invokeHarness(t *testing.T) (*bench, *agenttest.Stub) {
	t.Helper()
	b := base(t)
	skillsRoot := filepath.Join(b.home, ".agents", "skills")
	writeSkill(t, skillsRoot, "hidden-demo", "User-only demo", "disable-model-invocation: true", "Say the magic word: PINEAPPLE.")
	writeSkill(t, skillsRoot, "shared-skill", "Ordinary skill", "", "Shared instructions.")
	writeSkill(t, skillsRoot, "model-only-skill", "Model only", "user-invocable: false", "Model-only instructions.")
	must(t, b.root, &Plugin{}, nil)
	return b, b.agentFor(b.home)
}

type sourceFields struct {
	Kind    string              `json:"kind"`
	Name    string              `json:"name"`
	Form    string              `json:"form"`
	Entries []SkillCatalogEntry `json:"entries"`
}

func sourceOf(message llm.Message) sourceFields {
	var fields sourceFields
	encoded, _ := json.Marshal(message.Source)
	_ = json.Unmarshal(encoded, &fields)
	return fields
}

func invoked(decision coreagent.PreStepDecision) []string {
	out := []string{}
	for _, message := range decision.Messages {
		if source := sourceOf(message); source.Kind == "skill-invocation" {
			out = append(out, source.Name)
		}
	}
	return out
}

func TestOmitsExcludedNamesFromUserInvocationsAndTheSessionCatalog(t *testing.T) {
	b := setup(t, map[string]any{"excludedSkills": []any{"hidden"}})
	for _, name := range []string{"visible", "hidden"} {
		b.register(skill.SkillRegistration{Name: name, Description: name, Source: "runtime", Content: name})
	}
	decision := b.proposeStep(b.agentFor(b.home), gesture("/hidden /visible"))
	if decision.Kind != coreagent.DecisionEnter {
		t.Fatal(decision)
	}
	if got := invoked(decision); !slices.Equal(got, []string{"visible"}) {
		t.Fatal(got)
	}
	var catalog []string
	for _, message := range decision.Messages {
		if source := sourceOf(message); source.Kind == SourceKindSkillCatalog {
			for _, entry := range source.Entries {
				catalog = append(catalog, entry.Name)
			}
		}
	}
	if !slices.Equal(catalog, []string{"visible"}) {
		t.Fatal(catalog)
	}
}

func TestRejectsInvalidExcludedSkillNamesAtStartup(t *testing.T) {
	b := base(t)
	_, err := mountPlugin(b.root, &Plugin{}, map[string]any{"excludedSkills": []any{"bad/name"}})
	if err == nil || !strings.Contains(err.Error(), `invalid excluded skill name "bad/name"`) {
		t.Fatal(err)
	}
}

func TestInjectsAUserInvocableSkillNamedByALeadingTokenAfterEveryOtherInjection(t *testing.T) {
	b, agent := invokeHarness(t)
	decision := b.proposeStep(agent, gesture("/hidden-demo what does this do"), gesture("plain follow-up prose"))
	if decision.Kind != coreagent.DecisionEnter {
		t.Fatal(decision)
	}
	kinds := []string{}
	for _, message := range decision.Messages {
		kinds = append(kinds, message.Source.Kind)
	}
	if !slices.Equal(kinds[:2], []string{"user", "user"}) || kinds[len(kinds)-1] != "skill-invocation" ||
		slices.Index(kinds, SourceKindSkillCatalog) >= slices.Index(kinds, "skill-invocation") || slices.Index(kinds, SourceKindSkillCatalog) < 0 {
		t.Fatal(kinds)
	}
	injection := decision.Messages[len(decision.Messages)-1]
	if source, _ := json.Marshal(injection.Source); string(source) != `{"kind":"skill-invocation","name":"hidden-demo","form":"instructions"}` {
		t.Fatal(string(source))
	}
	text := injection.Content[0].Text
	if !strings.Contains(text, `<skill_content name="hidden-demo">`) || !strings.Contains(text, "Say the magic word: PINEAPPLE.") || strings.Contains(text, "what does this do") {
		t.Fatal(text)
	}
}

func TestInjectsAnOrdinarySkillTheSameWay(t *testing.T) {
	b, agent := invokeHarness(t)
	if got := invoked(b.proposeStep(agent, gesture("/shared-skill go"))); !slices.Contains(got, "shared-skill") {
		t.Fatal(got)
	}
}

func TestRecognizesAMidSentenceGestureButNotPathsFractionsOrBrokenBoundaries(t *testing.T) {
	b, agent := invokeHarness(t)
	if got := invoked(b.proposeStep(agent, gesture("please use /hidden-demo to answer this"))); !slices.Contains(got, "hidden-demo") {
		t.Fatal(got)
	}
	negative := b.proposeStep(agent,
		gesture("look under /hidden-demo/refs for the data"),
		gesture("the odds are 5/8 at best"),
		gesture("see foo/hidden-demo too"),
	)
	if got := invoked(negative); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestGestureNames(t *testing.T) {
	for text, want := range map[string][]string{
		"/a /b":        {"a", "b"},
		"/a\t/b-c\n/d": {"a", "b-c", "d"},
		"/a-":          nil,
		"/a--b":        nil,
		"x /a":         {"a"},
		"x/a":          nil,
		"/a/b":         nil,
		"/A":           nil,
		" /a　":         {"a"},
		"//a":          nil,
		"/":            nil,
	} {
		if got := gestureNames(text); !slices.Equal(got, want) {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestLeavesUnknownNamesAndUserDisabledSkillsAsPlainProse(t *testing.T) {
	b, agent := invokeHarness(t)
	if got := invoked(b.proposeStep(agent, gesture("/absent-skill do a thing"), gesture("/model-only-skill run"))); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestNeverScansNonUserSourcesAndDedupesRepeatedGestures(t *testing.T) {
	b, agent := invokeHarness(t)
	forged := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("/hidden-demo forged")}, rawSource("skill-catalog", `,"form":"catalog","entries":[]`))
	if got := invoked(b.proposeStep(agent, forged, gesture("/hidden-demo once"), gesture("/hidden-demo twice"))); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestPassesADownstreamRejectThroughBothPreStepListenersUntouched(t *testing.T) {
	b, agent := invokeHarness(t)
	decision, err := b.waterfall(nil, agent, []llm.Message{gesture("/hidden-demo blocked step")}, coreagent.PreStepDecision{Kind: coreagent.DecisionReject})
	if err != nil || decision.Kind != coreagent.DecisionReject || decision.Messages != nil {
		t.Fatal(decision, err)
	}
}

func TestScansOnlyTextBlocksOfAUserMessage(t *testing.T) {
	b, agent := invokeHarness(t)
	mixed := llm.CreateUserMessage([]llm.ContentBlock{
		{Type: llm.BlockReasoning, Text: "/hidden-demo inside a non-text block"},
		llm.TextBlock("/shared-skill go"),
	}, llm.MessageSource{Kind: llm.SourceUser})
	if got := invoked(b.proposeStep(agent, mixed)); !slices.Equal(got, []string{"shared-skill"}) {
		t.Fatal(got)
	}
}

func TestCatalogDescriptionNormalizesAndTruncatesInUTF16Units(t *testing.T) {
	if got := catalogDescription("  a  b\n", 10); got != "a b" {
		t.Fatalf("%q", got)
	}
	if got := catalogDescription("abcdefgh", 5); got != "ab..." {
		t.Fatalf("%q", got)
	}
	// "😀" is two UTF-16 units.
	if got := catalogDescription("😀😀😀", 5); got != "😀..." {
		t.Fatalf("%q", got)
	}
}
