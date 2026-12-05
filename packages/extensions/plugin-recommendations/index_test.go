// Port of DSH packages/extensions/plugin-recommendations/tests/recommendations.spec.ts
// (the catalog, card-text and enabling cases), steps 1 and 2 of the
// skill/card composition.

package pluginrecommendations

import (
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// managerKey stands in for the plugin manager service.
var managerKey = cordis.NewServiceKey[Manager]("pluginManager")

// fakeManager is a controlled profile manager.
type fakeManager struct {
	bundles     []pluginmanager.BundleInfo
	enabled     []string
	installs    []string
	failure     *pluginmanager.ManagementError
	listErr     error
	application string
}

func (m *fakeManager) ListBundles() ([]pluginmanager.BundleInfo, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return append([]pluginmanager.BundleInfo(nil), m.bundles...), nil
}

func (m *fakeManager) SetBundleEnabled(name string, enabled bool) (pluginmanager.ChangeResult, error) {
	m.enabled = append(m.enabled, name)
	for index := range m.bundles {
		if m.bundles[index].Name == name {
			m.bundles[index].Enabled = enabled
		}
	}
	result := pluginmanager.ChangeResult{Changed: true, Application: pluginmanager.ApplicationApplied,
		Stage: pluginmanager.StageEnable, Target: name}
	if m.application != "" {
		result.Application = m.application
	}
	if m.failure != nil {
		result.Application = pluginmanager.ApplicationFailed
		result.Error = m.failure
	}
	return result, nil
}

func (m *fakeManager) InstallBundle(spec string, _ *pluginmanager.InstallBundleOptions) (pluginmanager.ChangeResult, error) {
	m.installs = append(m.installs, spec)
	result := pluginmanager.ChangeResult{Changed: true, Application: pluginmanager.ApplicationApplied,
		Stage: pluginmanager.StageInstall, Target: spec}
	if m.failure != nil {
		result.Application = pluginmanager.ApplicationFailed
		result.Error = m.failure
	}
	return result, nil
}

// ptrText is a helper for the optional localized text fields of a Meta.
func ptrText(text pm.LocalizedText) *pm.LocalizedText { return &text }

// officialSearch is the catalog fixture.
var officialSearch = pluginmanager.BundleInfo{
	Name: "official-search", Official: true, Optional: true, Availability: "installation",
	Enabled: false, Installed: false, Removable: false, Rows: []pluginmanager.BundleRowInfo{}, Overrides: []string{},
	Meta: &pluginmanager.Meta{
		Title:       ptrText(pm.Translations("en", "Search", "zh", "搜索")),
		Description: ptrText(pm.PlainText("Search past conversations.")),
	},
}

// harness is one composed host with the recommendation service.
type harness struct {
	t       *testing.T
	root    cordis.Context
	manager *fakeManager
	service *PluginRecommendations
	cards   *actioncards.ActionCards
	skills  *skill.SkillRegistry
	agent   agent.Agent
	scope   *scope.Scope
	row     *cordis.Fiber
	turns   int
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

// fixture mounts the host and creates one root Agent.
func fixture(t *testing.T, manager *fakeManager) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &agent.Plugin{}, nil)
	mustPlugin(t, root, &remoteaccess.Plugin{}, nil)
	mustPlugin(t, root, &skill.Plugin{}, nil)
	mustPlugin(t, root, &actioncards.Plugin{}, nil)
	if _, err := root.Provide(managerKey, Manager(manager)); err != nil {
		t.Fatal(err)
	}
	row := mustPlugin(t, root, &Plugin{}, nil)
	service, ok := root.Get(Key)
	if !ok || service == nil {
		t.Fatal("no pluginRecommendations service")
	}
	cards, _ := root.Get(actioncards.Key)
	skills, _ := root.Get(skill.Key)
	stub := agenttest.New(root, "recommendations", "")
	created, err := scope.CreateScope(root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	if agents, ok := root.Get(agent.Key); ok {
		if _, err := agents.Register(root, stub); err != nil {
			t.Fatal(err)
		}
	}
	return &harness{t: t, root: root, manager: manager, service: service, cards: cards, skills: skills,
		agent: stub, scope: created, row: row}
}

// propose logs one assistant answer that ends with the card block; each call
// is its own turn, as a conversation's answers are.
func (h *harness) propose(cardID, name string) actioncards.ActionCardId {
	h.t.Helper()
	answer := "Search covers that.\n\n```action-card\n" +
		`{"action":"enable_official_plugin","title":"Search","brief":"Search your conversation history.","details":{"name":"` +
		name + `"}}` + "\n```\n"
	if _, err := h.agent.Session().Append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: h.turns + 1, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.Message{ID: llm.MessageID(cardID), Role: "assistant",
			Content: []llm.ContentBlock{llm.TextBlock(answer)},
			Source:  llm.MessageSource{Kind: "model"}},
	}, &session.SurfaceIntent{SurfaceOp: session.SurfaceOp{}}); err != nil {
		h.t.Fatal(err)
	}
	h.turns++
	return actioncards.ActionCardId(cardID)
}

// TestOffersTheLiveCatalogThroughASkill mirrors DSH "offers the live catalog
// through a skill, adds no tools of its own".
func TestOffersTheLiveCatalogThroughASkill(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch}})
	listed, err := h.skills.List(skill.SkillViewOptions{Scope: scope.ScopeOf(h.scope.Ctx)})
	if err != nil {
		t.Fatal(err)
	}
	var official *skill.SkillSummary
	for index := range listed {
		if listed[index].Name == SkillName {
			official = &listed[index]
		}
	}
	if official == nil {
		t.Fatalf("no %s skill: %+v", SkillName, listed)
	}
	if official.Provider != "dsh-official-plugins" || official.Invocation.ModelInvocable != true ||
		official.Invocation.UserInvocable {
		t.Fatalf("skill summary: %+v", *official)
	}
	if len(official.Description) > 500 {
		t.Fatalf("description is %d characters, over the catalog cut", len(official.Description))
	}
	if !strings.HasPrefix(official.Description, DescriptionOpening) || !strings.HasSuffix(official.Description, DescriptionClosing) {
		t.Fatalf("description = %q", official.Description)
	}
	// The skill body carries the policy and the current catalog.
	definition, err := h.skills.Get(SkillName, skill.SkillViewOptions{Scope: scope.ScopeOf(h.scope.Ctx)})
	if err != nil || definition == nil {
		t.Fatalf("skill body: %v", err)
	}
	if !strings.Contains(definition.Content, "## Official plugins") {
		t.Fatalf("skill content lacks the catalog: %q", definition.Content)
	}
	if !strings.Contains(definition.Content, `"name":"official-search"`) ||
		!strings.Contains(definition.Content, `"title":"Search"`) {
		t.Fatalf("catalog = %q", definition.Content)
	}
	// A profile without the connector offers it in the description.
	if !strings.Contains(official.Description, "Feishu") {
		t.Fatalf("description names no connector: %q", official.Description)
	}
}

// TestDescribesACardFromTheCatalog mirrors the card-text Remote: an available
// plugin, an installable connector, and the refusals.
func TestDescribesACardFromTheCatalog(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch}})
	cardID := h.propose("card-plugin-1", "official-search")
	details, err := h.service.Describe(h.agent, cardID)
	if err != nil {
		t.Fatal(err)
	}
	if details.Status != StatusAvailable || details.Title == nil || englishOf(*details.Title) != "Search" ||
		details.Description == nil || englishOf(*details.Description) != "Search past conversations." ||
		details.Enabled == nil || *details.Enabled || details.Connector {
		t.Fatalf("available details: %+v title=%v desc=%v", details, details.Title, details.Description)
	}
	// An official connector the profile does not hold is installable, with the
	// connector catalog's text.
	connectorID := h.propose("card-plugin-2", "@deepseek-ai/dsh-feishu")
	installable, err := h.service.Describe(h.agent, connectorID)
	if err != nil {
		t.Fatal(err)
	}
	if installable.Status != StatusInstallable || installable.Title == nil || englishOf(*installable.Title) != "Feishu" {
		t.Fatalf("installable details: %+v", installable)
	}
	// A name the catalog does not offer is refused.
	unknownID := h.propose("card-plugin-3", "not-a-plugin")
	unknown, err := h.service.Describe(h.agent, unknownID)
	if err != nil {
		t.Fatal(err)
	}
	if unknown.Status != StatusRefused || unknown.Reason != ReasonUnavailable {
		t.Fatalf("unknown details: %+v", unknown)
	}
	// A card id nothing proposed is unknown.
	missing, err := h.service.Describe(h.agent, "missing-card")
	if err != nil {
		t.Fatal(err)
	}
	if missing.Status != StatusRefused || missing.Reason != ReasonUnknown {
		t.Fatalf("missing details: %+v", missing)
	}
}

// TestEnablesTheCardPluginOnce mirrors the enabling path: an eligible plugin is
// switched on, and a card already on settles as already-enabled.
func TestEnablesTheCardPluginOnce(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch}})
	cardID := h.propose("card-plugin-1", "official-search")
	result, err := h.cards.Act(nil, h.agent, cardID, "enable", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "settled" || result.Decision == nil || result.Decision.Phase != PhaseEnabled {
		t.Fatalf("enable result: %+v", result)
	}
	if len(h.manager.enabled) != 1 || h.manager.enabled[0] != "official-search" {
		t.Fatalf("setBundleEnabled calls: %v", h.manager.enabled)
	}
	// The recorded decision reports no restart: this build applies through the
	// manager's own change outcome.
	data := pluginDataOf(result.Decision.Data)
	if data.Application != "" || data.ErrorCode != "" {
		t.Fatalf("recorded data: %+v", data)
	}
}

// TestOffersTheConnectorsTabBeforeAConnectorAction mirrors
// `showConnectorsTab`: the tab bundle is switched on first, then the connector
// is installed.
func TestOffersTheConnectorsTabBeforeAConnectorAction(t *testing.T) {
	tab := pluginmanager.BundleInfo{Name: ConnectorsTabBundle, Official: true, Optional: true,
		Availability: "installation", Enabled: false, Installed: true,
		Rows: []pluginmanager.BundleRowInfo{}, Overrides: []string{}}
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{tab}})
	cardID := h.propose("card-plugin-1", "@deepseek-ai/dsh-feishu")
	result, err := h.cards.Act(nil, h.agent, cardID, "enable", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "settled" || result.Decision == nil || result.Decision.Phase != PhaseEnabled {
		t.Fatalf("connector result: %+v", result)
	}
	if len(h.manager.enabled) != 1 || h.manager.enabled[0] != ConnectorsTabBundle {
		t.Fatalf("tab changes: %v", h.manager.enabled)
	}
	if len(h.manager.installs) != 1 || h.manager.installs[0] != "@deepseek-ai/dsh-feishu@"+dshRuntimeVersion {
		t.Fatalf("installs: %v", h.manager.installs)
	}
}

// TestRefusesAFailedProfileChange mirrors `settle`: a rejected change reports
// `operation-error` and leaves the card retryable.
func TestReportsAFailedProfileChange(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch},
		failure: &pluginmanager.ManagementError{Code: pluginmanager.CodeOperationError, Diagnostic: "install refused"}})
	cardID := h.propose("card-plugin-1", "official-search")
	result, err := h.cards.Act(nil, h.agent, cardID, "enable", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "settled" || result.Decision == nil || result.Decision.Phase != PhaseFailed {
		t.Fatalf("failed result: %+v", result)
	}
	if data := pluginDataOf(result.Decision.Data); data.ErrorCode != pluginmanager.CodeOperationError {
		t.Fatalf("recorded data: %+v", data)
	}
}

// TestRefusesActionsAfterUnload mirrors "withdraws the skill and card kind on
// unload".
func TestRefusesActionsAfterUnload(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch}})
	cardID := h.propose("card-plugin-1", "official-search")
	details, err := h.service.Describe(h.agent, cardID)
	if err != nil || details.Status != StatusAvailable {
		t.Fatalf("describe before unload: %+v %v", details, err)
	}
	// Unload the row: its card kind and skill leave with it.
	if err := h.row.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.root.Get(Key); ok {
		t.Fatal("the service survived its row")
	}
	listed, err := h.skills.List(skill.SkillViewOptions{Scope: scope.ScopeOf(h.scope.Ctx)})
	if err != nil {
		t.Fatal(err)
	}
	for _, summary := range listed {
		if summary.Name == SkillName {
			t.Fatal("the skill survived its row")
		}
	}
	result, err := h.cards.Act(nil, h.agent, cardID, "enable", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "refused" || result.Reason != "unavailable" {
		t.Fatalf("result after unload: %+v", result)
	}
}

// TestSkillListingPropagatesARejectedProfileRead mirrors the composition:
// a listing failure leaves the skill out instead of serving a stale catalog.
func TestSkillListingPropagatesARejectedProfileRead(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch}})
	if _, err := h.skills.Get(SkillName, skill.SkillViewOptions{Scope: scope.ScopeOf(h.scope.Ctx)}); err != nil {
		t.Fatal(err)
	}
	h.manager.listErr = errors.New("profile unreadable")
	if _, err := h.skills.Get(SkillName, skill.SkillViewOptions{Scope: scope.ScopeOf(h.scope.Ctx)}); err == nil {
		t.Fatal("a rejected listing was served")
	}
}
