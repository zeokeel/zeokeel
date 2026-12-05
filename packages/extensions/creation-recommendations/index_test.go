// Port of the cases of DSH packages/extensions/creation-recommendations/tests
// that do not need the agent-loop testkit: the page-planning skill, the
// generated-bundle validator, the card kind's location rules, and the
// reconciliation of recorded phases against the installed profile.

package creationrecommendations

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// managerKey stands in for the plugin manager service.
var managerKey = cordis.NewServiceKey[Manager]("pluginManager")

// creatorKey stands in for the subagent runtime.
var creatorKey = cordis.NewServiceKey[Creators]("subagents")

// unavailableCreators refuses every activation: these cases never run one.
type unavailableCreators struct{}

func (unavailableCreators) StartActivation(subagent.ActivationSpec) (*subagent.Activation, error) {
	return nil, errors.New("no creator in this fixture")
}

// fakeManager is a controlled profile manager. `applies` makes installations
// and removals succeed against its bundle list (DSH's fixture pushes and
// splices `installedBundle`); the default answers the build's refusal record.
type fakeManager struct {
	bundles  []pluginmanager.BundleInfo
	installs []string
	removes  []string
	applies  bool
}

func (m *fakeManager) ListBundles() ([]pluginmanager.BundleInfo, error) {
	return append([]pluginmanager.BundleInfo(nil), m.bundles...), nil
}

func (m *fakeManager) InstallBundle(spec string, _ *pluginmanager.InstallBundleOptions) (pluginmanager.ChangeResult, error) {
	m.installs = append(m.installs, spec)
	if m.applies {
		// The generated package's name is the reserved one its manifest declares.
		if manifest, err := os.ReadFile(filepath.Join(spec, "package.json")); err == nil {
			var data struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(manifest, &data) == nil && data.Name != "" {
				m.bundles = append(m.bundles, installedBundle(data.Name))
			}
		}
		return pluginmanager.ChangeResult{Application: pluginmanager.ApplicationApplied, Changed: true,
			Stage: pluginmanager.StageInstall, Target: spec}, nil
	}
	return pluginmanager.ChangeResult{Application: pluginmanager.ApplicationFailed, Stage: pluginmanager.StageInstall,
		Target: spec, Error: &pluginmanager.ManagementError{Code: pluginmanager.CodeOperationError}}, nil
}

// installedBundle is DSH fixture's `installedBundle`.
func installedBundle(name string) pluginmanager.BundleInfo {
	return pluginmanager.BundleInfo{Name: name, Availability: "profile", Installed: true, Enabled: true,
		Removable: true, Update: "registry", Rows: []pluginmanager.BundleRowInfo{}, Overrides: []string{}}
}

func (m *fakeManager) RemoveBundle(name string) (pluginmanager.ChangeResult, error) {
	m.removes = append(m.removes, name)
	if m.applies {
		for index, bundle := range m.bundles {
			if bundle.Name == name {
				m.bundles = append(m.bundles[:index], m.bundles[index+1:]...)
				break
			}
		}
	}
	return pluginmanager.ChangeResult{Application: pluginmanager.ApplicationApplied, Stage: pluginmanager.StageRemove, Target: name}, nil
}

// harness is one composed host with the creation service.
type harness struct {
	t       *testing.T
	root    cordis.Context
	manager *fakeManager
	profile *appboot.ProfileContext
	cards   *actioncards.ActionCards
	skills  *skill.SkillRegistry
	agent   agent.Agent
	scope   *scope.Scope
	row     *cordis.Fiber
	turns   int
	// detach unregisters the harness Agent (DSH's `agentHandle.dispose()`).
	detach func()
}

func mustPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("the fiber did not activate (state " + fiber.State().String() + ")")
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// fixture mounts the host, this package's row, and one root Agent.
func fixture(t *testing.T, manager *fakeManager) *harness {
	t.Helper()
	h := hostOnly(t, manager)
	h.row = mustPlugin(t, h.root, &Plugin{}, nil)
	h.cards, _ = h.root.Get(actioncards.Key)
	h.skills, _ = h.root.Get(skill.Key)
	stub := agenttest.New(h.root, "pages", "")
	created, err := scope.CreateScope(h.root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.scope = created
	if agents, ok := h.root.Get(agent.Key); ok {
		if _, err := agents.Register(h.root, stub); err != nil {
			t.Fatal(err)
		}
	}
	h.agent = stub
	return h
}

// hostOnly mounts every service this row injects, without the row itself.
func hostOnly(t *testing.T, manager *fakeManager) *harness {
	t.Helper()
	return hostOnlyWith(t, manager, unavailableCreators{})
}

// hostOnlyWith is hostOnly with an explicit Creator implementation.
func hostOnlyWith(t *testing.T, manager *fakeManager, creators Creators) *harness {
	t.Helper()
	home := t.TempDir()
	profile := &appboot.ProfileContext{Name: "test", Dir: filepath.Join(home, "profile"),
		PatchPath:     filepath.Join(home, "profile", appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home,
		StartedBundles: []string{}, OverlayPaths: []string{}, Options: appboot.ProfileOptions{}}
	if err := os.MkdirAll(profile.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(profile.Cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &agent.Plugin{}, nil)
	mustPlugin(t, root, &skill.Plugin{}, nil)
	mustPlugin(t, root, &remoteaccess.Plugin{}, nil)
	mustPlugin(t, root, &actioncards.Plugin{}, nil)
	mustPlugin(t, root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	mustPlugin(t, root, &tools.Plugin{}, nil)
	mustPlugin(t, root, toolregistrynative.Plugin{}, nil)
	if _, err := root.Provide(appboot.ProfileContextKey, profile); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(managerKey, Manager(manager)); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(creatorKey, creators); err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, root: root, manager: manager, profile: profile}
}

// propose logs one assistant answer that ends with a page card.
func (h *harness) propose(cardID, slot string, details map[string]any) actioncards.ActionCardId {
	h.t.Helper()
	proposal := map[string]any{"action": Action, "title": "Reading list",
		"brief": "Keep a page of what you asked me to remember.", "details": details}
	body, err := json.Marshal(proposal)
	if err != nil {
		h.t.Fatal(err)
	}
	answer := "Here is a page for that.\n\n```action-card\n" + string(body) + "\n```\n"
	h.turns++
	if _, err := h.agent.Session().Append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: h.turns, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.Message{ID: llm.MessageID(cardID), Role: "assistant",
			Content: []llm.ContentBlock{llm.TextBlock(answer)}, Source: llm.MessageSource{Kind: "model"}},
	}, &session.SurfaceIntent{SurfaceOp: session.SurfaceOp{}}); err != nil {
		h.t.Fatal(err)
	}
	return actioncards.ActionCardId(cardID)
}

// ptrText is a helper for the optional localized text fields of a Meta.
func ptrText(text pm.LocalizedText) *pm.LocalizedText { return &text }

// TestRegistersThePagePlanningSkill mirrors the skill registration: an English
// catalog of the Official bundles, no tool of its own.
func TestRegistersThePagePlanningSkill(t *testing.T) {
	bundle := pluginmanager.BundleInfo{Name: "official-search", Official: true, Optional: true,
		Availability: "installation", Rows: []pluginmanager.BundleRowInfo{}, Overrides: []string{},
		Meta: &pluginmanager.Meta{Title: ptrText(pm.Translations("en", "Search", "zh", "搜索")),
			Description: ptrText(pm.PlainText("Search past conversations."))}}
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{bundle}})
	listed, err := h.skills.List(skill.SkillViewOptions{Scope: scope.ScopeOf(h.scope.Ctx)})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, summary := range listed {
		if summary.Name == SkillName {
			found = true
			if summary.Description != SkillDescription || summary.Provider != "dsh-personalized-pages" ||
				!summary.Invocation.ModelInvocable || summary.Invocation.UserInvocable {
				t.Fatalf("skill summary: %+v", summary)
			}
		}
	}
	if !found {
		t.Fatalf("no %s skill: %+v", SkillName, listed)
	}
	definition, err := h.skills.Get(SkillName, skill.SkillViewOptions{Scope: scope.ScopeOf(h.scope.Ctx)})
	if err != nil || definition == nil {
		t.Fatalf("skill body: %v", err)
	}
	if !strings.Contains(definition.Content, "## Existing capabilities to check against this page plan") ||
		!strings.Contains(definition.Content, `"name":"official-search"`) {
		t.Fatalf("skill content: %q", definition.Content)
	}
	// The page planning skill adds no model tool.
	definitions, err := h.tools().GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 0 {
		t.Fatalf("tools: %+v", definitions)
	}
}

// tools resolves the tools service.
func (h *harness) tools() *tools.ToolsService {
	value, _ := h.root.Get(tools.Key)
	return value
}

// TestCreatesACardThenRefusesAnInvalidLocation mirrors the location rules of
// `decide`.
func TestCreatesACardThenRefusesAnInvalidLocation(t *testing.T) {
	h := fixture(t, &fakeManager{})
	cardID := h.propose("card-page-1", SlotPage, map[string]any{"slot": SlotPage})
	// Not now carries no location: the card keeps the proposal's slot.
	result, err := h.cards.Act(nil, h.agent, cardID, "create", json.RawMessage(`{"slot":"other"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "refused" || result.Reason != "invalid-location" {
		t.Fatalf("invalid location: %+v", result)
	}
	// A human-authored placement is capped at 1,000 characters.
	long := strings.Repeat("a", 1001)
	payload, _ := json.Marshal(map[string]any{"slot": SlotPage, "customLocation": long})
	result, err = h.cards.Act(nil, h.agent, cardID, "create", payload)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "refused" || result.Reason != "invalid-location" {
		t.Fatalf("over-long placement: %+v", result)
	}
}

// TestReconcilesRecordedPhasesAgainstTheProfile mirrors `recover`: a card whose
// bundle is installed becomes `installed`, and an interrupted one is
// `interrupted`.
func TestReconcilesRecordedPhasesAgainstTheProfile(t *testing.T) {
	bundleName := ReservedPrefix + "abc"
	installed := pluginmanager.BundleInfo{Name: bundleName, Official: false, Availability: "profile", Installed: true,
		Enabled: true, Rows: []pluginmanager.BundleRowInfo{}, Overrides: []string{}}
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{installed}})
	cardID := h.propose("card-page-1", SlotPage, map[string]any{"slot": SlotPage})
	if result, err := h.cards.Act(nil, h.agent, cardID, "dismiss", nil); err != nil {
		t.Fatal(err)
	} else if result.Status != "settled" {
		t.Fatalf("dismiss: %+v", result)
	}
	// Record a started card for the installed bundle, then reconcile.
	if err := h.cards.Record(h.agent, actioncards.ActionCardDecision{
		CardID: cardID, Action: Action, Phase: PhaseInstalling,
		Data: mustData(t, PageData{Slot: SlotPage, BundleName: &bundleName}),
	}); err != nil {
		t.Fatal(err)
	}
	service := &personalizedPages{ctx: h.root, jobs: map[string]*creationJob{}, stopped: make(chan struct{})}
	if err := service.recover(h.agent); err != nil {
		t.Fatal(err)
	}
	view := h.cards.View(h.agent.Session())
	decision, ok := view.Decisions[string(cardID)]
	if !ok || decision.Phase != PhaseInstalled {
		t.Fatalf("reconciled decision: %+v", decision)
	}
	// Without the bundle in the profile the same phase is interrupted.
	empty := &fakeManager{}
	other := fixture(t, empty)
	otherCard := other.propose("card-page-2", SlotPage, map[string]any{"slot": SlotPage})
	if err := other.cards.Record(other.agent, actioncards.ActionCardDecision{
		CardID: otherCard, Action: Action, Phase: PhaseInstalling,
		Data: mustData(t, PageData{Slot: SlotPage, BundleName: &bundleName}),
	}); err != nil {
		t.Fatal(err)
	}
	otherService := &personalizedPages{ctx: other.root, jobs: map[string]*creationJob{}, stopped: make(chan struct{})}
	if err := otherService.recover(other.agent); err != nil {
		t.Fatal(err)
	}
	if got := other.cards.View(other.agent.Session()).Decisions[string(otherCard)]; got.Phase != PhaseInterrupted {
		t.Fatalf("interrupted decision: %+v", got)
	}
}

// strconvQuote quotes one YAML scalar.
func strconvQuote(value string) string { return strconv.Quote(value) }

// mustData encodes one card's recorded data.
func mustData(t *testing.T, data PageData) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// TestValidatesGeneratedBundles mirrors the generated-bundle validator.
func TestValidatesGeneratedBundles(t *testing.T) {
	name := ReservedPrefix + "abc"
	writeBundle := func(t *testing.T, mutate func(dir string)) string {
		t.Helper()
		dir := t.TempDir()
		manifest := map[string]any{
			"name": name, "version": "1.0.0", "main": "./index.js",
			"dsh": map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
		}
		encoded, _ := json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(dir, "package.json"), encoded, 0o644); err != nil {
			t.Fatal(err)
		}
		// `@` may not start a plain YAML scalar, so a generated patch quotes the
		// reserved package name.
		patch := "- insert:\n    - id: " + strconvQuote(name+":page") + "\n      name: " + strconvQuote(name) + "\n"
		if err := os.WriteFile(filepath.Join(dir, "cordis.patch.yml"), []byte(patch), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte("export default () => {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(dir)
		}
		return dir
	}
	if err := ValidateGeneratedBundle(writeBundle(t, nil), name); err != nil {
		t.Fatalf("valid bundle: %v", err)
	}
	// A row that does not belong to the package.
	foreign := writeBundle(t, func(dir string) {
		os.WriteFile(filepath.Join(dir, "cordis.patch.yml"), []byte("- insert:\n    - id: other:page\n      name: other\n"), 0o644)
	})
	if err := ValidateGeneratedBundle(foreign, name); err == nil ||
		err.Error() != "Generated bundles must add uniquely named rows from their own package." {
		t.Fatalf("foreign row: %v", err)
	}
	// A missing build.
	unbuilt := writeBundle(t, func(dir string) { os.Remove(filepath.Join(dir, "index.js")) })
	if err := ValidateGeneratedBundle(unbuilt, name); err == nil {
		t.Fatal("a missing build was accepted")
	}
	// Custom YAML tags are refused.
	tagged := writeBundle(t, func(dir string) {
		os.WriteFile(filepath.Join(dir, "cordis.patch.yml"), []byte("- insert: !custom []\n"), 0o644)
	})
	if err := ValidateGeneratedBundle(tagged, name); err == nil {
		t.Fatal("a custom tag was accepted")
	}
	// An escaping symlink is refused.
	linked := writeBundle(t, func(dir string) {
		os.Symlink("/etc/passwd", filepath.Join(dir, "escape.js"))
	})
	if err := ValidateGeneratedBundle(linked, name); err == nil {
		t.Fatal("an escaping link was accepted")
	}
}

// TestReferenceDirectoryMaterializesThePlacements mirrors DSH's resolved
// `uiReference` paths.
func TestReferenceDirectoryMaterializesThePlacements(t *testing.T) {
	dir, err := ReferenceDirectory()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main-page", "session-tab", "sidebar-entry", "sidebar-right"} {
		path, err := ReferencePath(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(path, dir) {
			t.Fatalf("%s is outside the reference directory: %s", name, path)
		}
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			t.Fatalf("%s: %v", name, err)
		}
	}
	_ = context.Background()
}
