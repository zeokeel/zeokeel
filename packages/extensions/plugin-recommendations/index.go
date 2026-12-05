// Port of DSH packages/extensions/plugin-recommendations/src/index.ts.
//
// Explicit-need official plugin recommendations: an `enable_official_plugin`
// card offers one plugin, and only a human click enables it, installing an
// official connector the profile does not hold.

package pluginrecommendations

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// Name is the Cordis plugin name used by Loader diagnostics.
const Name = "plugin-recommendations"

// ServiceName is the Cordis service name (`ctx.pluginRecommendations`).
const ServiceName = "pluginRecommendations"

// Namespace is the Remote wire namespace.
const Namespace = "pluginRecommendations"

// Key resolves the recommendation service.
var Key = cordis.NewServiceKey[*PluginRecommendations](ServiceName)

// Action is the card action this plugin registers.
const Action = "enable_official_plugin"

// dshRuntimeVersion is the version a connector installation pins, as DSH's
// `getDshRuntimeVersion()` reports this release's `package.json` version.
const dshRuntimeVersion = "0.2.3-alpha.3"

// Plugin is the Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "PluginRecommendations" }

// Inject is DSH `static inject = ['pluginManager', 'agents', 'skills', 'actionCards']`.
func (*Plugin) Inject() []string {
	return []string{"pluginManager", agent.ServiceName, "skills", actioncards.ServiceName}
}

// Activate mounts the recommendation service.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service := &PluginRecommendations{ctx: ctx, stopped: make(chan struct{})}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	return service.start()
}

// PluginRecommendations is the catalog lookups, card kind and Remote behind
// the `enable_official_plugin` card.
type PluginRecommendations struct {
	ctx cordis.Context

	mu       sync.Mutex
	closing  bool
	stopped  chan struct{}
	stoppedA bool
}

// start registers the skill, the card kind and the Remote method.
func (s *PluginRecommendations) start() error {
	if err := RegisterOfficialPluginsSkill(s.ctx); err != nil {
		return err
	}
	cards, ok := s.ctx.Get(actioncards.Key)
	if !ok || cards == nil {
		return errUnknownActionCards
	}
	kind := actioncards.ActionCardKind{
		Action: Action,
		Details: func(details json.RawMessage) (any, bool) {
			if len(details) == 0 {
				return nil, false
			}
			var parsed PluginDetails
			if err := json.Unmarshal(details, &parsed); err != nil {
				return nil, false
			}
			if strings.TrimSpace(parsed.Name) == "" {
				return nil, false
			}
			return parsed, true
		},
		Verbs: map[string]actioncards.ActionCardVerb{
			"enable":  {Global: true},
			"approve": {Global: true},
		},
		OpenPhases: []string{PhaseFailed, PhaseUnconfirmed},
		StatusGuidance: "Plugin cards: enabled means the plugin is on now, or after a DSH restart when application is restart-required; " +
			"already-enabled means it was on before; failed, or unconfirmed when a reload cut enabling off, can be retried from the card; " +
			"dismissed means the user declined it, so do not offer it again in this conversation; enabling authorizes nothing beyond that plugin; " +
			"an enabled connector works once the user connects their account from the card or its Plugins page.",
		// The notice reports the outcome; the package names awaiting script
		// approval stay on the card.
		StatusFields: []string{"application", "errorCode"},
		// Every action, including Not now, first learns whether an interrupted
		// enable has since landed.
		Reconcile: func(c context.Context, who agent.Agent, proposal actioncards.ActionCardProposalOf) error {
			return s.confirm(c, who, proposal)
		},
		Act: func(c context.Context, who agent.Agent, proposal actioncards.ActionCardProposalOf, verb string, payload json.RawMessage) (actioncards.ActionCardResult, error) {
			return s.enable(c, who, proposal, verb)
		},
	}
	if _, err := cards.Register(s.ctx, kind); err != nil {
		return err
	}
	// Unloading waits for card operations that are still running.
	if _, err := s.ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			s.closing = true
			if !s.stoppedA {
				s.stoppedA = true
				close(s.stopped)
			}
			s.mu.Unlock()
		})}
	}); err != nil {
		return err
	}
	_, err := gateway.Register(s.ctx, pluginRecommendationsMethods...)
	return err
}

// errUnknownActionCards is the missing-service failure of this plugin.
var errUnknownActionCards = errorString("plugin-recommendations: ctx.actionCards is not available")

// errorString is a constant error.
type errorString string

func (e errorString) Error() string { return string(e) }

// describeArgs are the wire arguments of `pluginRecommendations/describe`:
// the `agent` lookup and the card id.
type describeArgs struct {
	Agent  agent.Agent              `remote:"agent,lookup"`
	CardID actioncards.ActionCardId `remote:"cardId"`
}

// isStopping reports whether this plugin is unloading.
func (s *PluginRecommendations) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing
}

// Describe reads the current catalog text for a logged card.
func (s *PluginRecommendations) Describe(who agent.Agent, cardID actioncards.ActionCardId) (RecommendationDetails, error) {
	if s.isStopping() {
		return RecommendationDetails{Status: StatusRefused, Reason: ReasonClosing}, nil
	}
	if !s.liveRoot(who) {
		return RecommendationDetails{Status: StatusRefused, Reason: ReasonNotLiveRoot}, nil
	}
	manager, err := managerOf(s.ctx)
	if err != nil {
		return RecommendationDetails{Status: StatusRefused, Reason: ReasonUnavailable}, nil
	}
	proposal, ok := s.proposal(who, cardID)
	if !ok {
		return RecommendationDetails{Status: StatusRefused, Reason: ReasonUnknown}, nil
	}
	details, ok := proposal.Typed.(PluginDetails)
	if !ok || strings.TrimSpace(details.Name) == "" {
		return RecommendationDetails{Status: StatusRefused, Reason: ReasonUnknown}, nil
	}
	bundles, err := manager.ListBundles()
	if err != nil {
		return RecommendationDetails{Status: StatusRefused, Reason: ReasonUnavailable}, nil
	}
	target := TargetOf(bundles, details.Name)
	if target == nil {
		return RecommendationDetails{Status: StatusRefused, Reason: ReasonUnavailable}, nil
	}
	if target.Kind == TargetInstall {
		title := target.Connector.Meta.Title
		description := target.Connector.Meta.Description
		return RecommendationDetails{Status: StatusInstallable, Title: &title, Description: &description}, nil
	}
	title := pm.PlainText(target.Bundle.Name)
	description := pm.PlainText("")
	if target.Bundle.Meta != nil {
		title = target.Bundle.Meta.TitleText()
		description = target.Bundle.Meta.DescriptionText()
	} else if target.Bundle.Description != "" {
		description = pm.PlainText(target.Bundle.Description)
	}
	enabled := target.Bundle.Enabled
	return RecommendationDetails{Status: StatusAvailable, Title: &title, Description: &description,
		Enabled: &enabled, Connector: target.Connector != nil}, nil
}

// localized builds one literal localized text.
func localized(text string) string { return text }

// proposal resolves one logged card's validated proposal.
func (s *PluginRecommendations) proposal(who agent.Agent, cardID actioncards.ActionCardId) (actioncards.ActionCardProposalOf, bool) {
	cards, ok := s.ctx.Get(actioncards.Key)
	if !ok || cards == nil {
		return actioncards.ActionCardProposalOf{}, false
	}
	view := cards.View(who.Session())
	proposal, ok := view.Proposals[string(cardID)]
	if !ok || proposal.Action != Action {
		return actioncards.ActionCardProposalOf{}, false
	}
	var details PluginDetails
	if err := json.Unmarshal(proposal.Details, &details); err != nil {
		return actioncards.ActionCardProposalOf{}, false
	}
	if strings.TrimSpace(details.Name) == "" {
		return actioncards.ActionCardProposalOf{}, false
	}
	return actioncards.ActionCardProposalOf{ActionCardProposal: proposal, Typed: details}, true
}

// liveRoot reports whether who is the exact live root of its Session.
func (s *PluginRecommendations) liveRoot(who agent.Agent) bool {
	if who == nil {
		return false
	}
	agents, ok := s.ctx.Get(agent.Key)
	if !ok || agents == nil {
		return false
	}
	live, found := agents.Get(who.ID())
	if !found || live != who {
		return false
	}
	return who.Session().Header().Origin != session.OriginSubagent
}

// decisionOf reads one card's recorded decision.
func (s *PluginRecommendations) decisionOf(who agent.Agent, cardID actioncards.ActionCardId) (actioncards.ActionCardDecision, bool) {
	cards, ok := s.ctx.Get(actioncards.Key)
	if !ok || cards == nil {
		return actioncards.ActionCardDecision{}, false
	}
	view := cards.View(who.Session())
	decision, ok := view.Decisions[string(cardID)]
	return decision, ok
}

// record writes one card decision.
func (s *PluginRecommendations) record(who agent.Agent, decision actioncards.ActionCardDecision) error {
	cards, ok := s.ctx.Get(actioncards.Key)
	if !ok || cards == nil {
		return errUnknownActionCards
	}
	return cards.Record(who, decision)
}

// confirm records `enabled` on an unconfirmed card whose interrupted enable has
// since turned its plugin on.
func (s *PluginRecommendations) confirm(_ context.Context, who agent.Agent, proposal actioncards.ActionCardProposalOf) error {
	previous, ok := s.decisionOf(who, proposal.CardID)
	if !ok || previous.Phase != PhaseUnconfirmed {
		return nil
	}
	details, _ := proposal.Typed.(PluginDetails)
	manager, err := managerOf(s.ctx)
	if err != nil {
		return err
	}
	bundles, err := manager.ListBundles()
	if err != nil {
		return err
	}
	for _, bundle := range bundles {
		if bundle.Name == details.Name && bundle.Enabled {
			return s.record(who, actioncards.ActionCardDecision{CardID: proposal.CardID, Action: Action, Phase: PhaseEnabled})
		}
	}
	return nil
}

// enable enables the card's plugin once, installing an official connector the
// profile does not hold.
func (s *PluginRecommendations) enable(_ context.Context, who agent.Agent, proposal actioncards.ActionCardProposalOf, verb string) (actioncards.ActionCardResult, error) {
	recorder := func(phase PluginPhase, data PluginData) actioncards.ActionCardResult {
		decision := actioncards.ActionCardDecision{CardID: proposal.CardID, Action: Action, Phase: phase}
		if encoded, err := json.Marshal(data); err == nil && string(encoded) != "{}" {
			decision.Data = encoded
		}
		if err := s.record(who, decision); err != nil {
			return actioncards.Refused(ReasonUnavailable)
		}
		return actioncards.Settled(decision)
	}
	previous, hasPrevious := s.decisionOf(who, proposal.CardID)
	// Approval names come only from this card's own failed installation.
	var approvedBuilds []string
	if verb == "approve" {
		if !hasPrevious || previous.Phase != PhaseFailed {
			return actioncards.Refused(ReasonUnavailable), nil
		}
		approvedBuilds = pluginDataOf(previous.Data).PendingBuilds
		if len(approvedBuilds) == 0 {
			return actioncards.Refused(ReasonUnavailable), nil
		}
	}
	if hasPrevious && previous.Phase != PhaseFailed && previous.Phase != PhaseUnconfirmed {
		return actioncards.Settled(previous), nil
	}
	manager, err := managerOf(s.ctx)
	if err != nil {
		return actioncards.Refused(ReasonUnavailable), nil
	}
	bundles, err := manager.ListBundles()
	if err != nil {
		return actioncards.Refused(ReasonUnavailable), nil
	}
	details, _ := proposal.Typed.(PluginDetails)
	target := TargetOf(bundles, details.Name)
	if target == nil {
		return actioncards.Refused(ReasonUnavailable), nil
	}
	if refusal := s.changeRefusal(who); refusal != nil {
		return *refusal, nil
	}
	if target.Connector != nil {
		s.showConnectorsTab(bundles)
		if refusal := s.changeRefusal(who); refusal != nil {
			return *refusal, nil
		}
	}
	if target.Kind == TargetEnable {
		if target.Bundle.Enabled {
			phase := PhaseAlreadyEnabled
			if hasPrevious && previous.Phase == PhaseUnconfirmed {
				phase = PhaseEnabled
			}
			return recorder(phase, PluginData{}), nil
		}
		name := target.Bundle.Name
		return s.settle(recorder, name, func() (pluginmanager.ChangeResult, error) {
			return manager.SetBundleEnabled(name, true)
		}), nil
	}
	name := target.Connector.PackageName
	return s.settle(recorder, name, func() (pluginmanager.ChangeResult, error) {
		options := &pluginmanager.InstallBundleOptions{}
		if approvedBuilds != nil {
			options.ApprovedBuilds = approvedBuilds
		}
		options.SaveExact = true
		result, err := manager.InstallBundle(name+"@"+dshRuntimeVersion, options)
		if err == nil && result.Error != nil && result.Error.Code == pluginmanager.CodeAlreadyInstalled && !s.isStopping() {
			return manager.SetBundleEnabled(name, true)
		}
		return result, err
	}), nil
}

// changeRefusal is the refusal of a profile change this plugin may not make
// now.
func (s *PluginRecommendations) changeRefusal(who agent.Agent) *actioncards.ActionCardResult {
	if s.isStopping() {
		result := actioncards.Refused(ReasonClosing)
		return &result
	}
	if !s.liveRoot(who) {
		result := actioncards.Refused(ReasonNotLiveRoot)
		return &result
	}
	return nil
}

// showConnectorsTab switches on the Connectors tab before a connector action; a
// failure is logged and the action continues.
func (s *PluginRecommendations) showConnectorsTab(bundles []pluginmanager.BundleInfo) {
	var tab *pluginmanager.BundleInfo
	for index := range bundles {
		if bundles[index].Name == ConnectorsTabBundle {
			tab = &bundles[index]
		}
	}
	if tab == nil || !Eligible(*tab) || tab.Enabled {
		return
	}
	manager, err := managerOf(s.ctx)
	if err != nil {
		return
	}
	result, err := manager.SetBundleEnabled(tab.Name, true)
	if err != nil {
		s.ctx.Logger().Warn(Name+": switching on "+tab.Name+" was rejected: "+err.Error(), nil)
		return
	}
	if result.Application == pluginmanager.ApplicationFailed && result.Error != nil {
		s.ctx.Logger().Warn(Name+": switching on "+tab.Name+" failed: "+result.Error.Code, nil)
	}
}

// settle waits for one profile change of the card's plugin and records its
// outcome; an unload while waiting records `unconfirmed`.
func (s *PluginRecommendations) settle(
	recorder func(PluginPhase, PluginData) actioncards.ActionCardResult, name string,
	change func() (pluginmanager.ChangeResult, error),
) actioncards.ActionCardResult {
	type outcome struct {
		result pluginmanager.ChangeResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := change()
		done <- outcome{result: result, err: err}
	}()
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	select {
	case <-stopped:
		recorder(PhaseUnconfirmed, PluginData{})
		return actioncards.Unconfirmed(ReasonClosing)
	case settled := <-done:
		if settled.err != nil {
			// A rejected change reports no management code; the card offers a
			// retry instead of failing the click.
			s.ctx.Logger().Warn(Name+": the profile change for "+name+" was rejected: "+settled.err.Error(), nil)
			return recorder(PhaseFailed, PluginData{ErrorCode: pluginmanager.CodeOperationError})
		}
		data := PluginData{}
		if settled.result.Application == pluginmanager.ApplicationRestartRequired {
			data.Application = pluginmanager.ApplicationRestartRequired
		}
		if settled.result.Error != nil {
			data.ErrorCode = settled.result.Error.Code
		}
		return recorder(phaseOf(settled.result.Application), data)
	}
}

// phaseOf is the phase a settled profile change records; a failed or cancelled
// one can be retried from the card.
func phaseOf(application string) PluginPhase {
	switch application {
	case pluginmanager.ApplicationApplied, pluginmanager.ApplicationRestartRequired, pluginmanager.ApplicationOverridden:
		return PhaseEnabled
	}
	return PhaseFailed
}

// pluginRecommendationsOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func pluginRecommendationsOf(inv *gateway.Invocation) *PluginRecommendations {
	return gateway.MustReceiver[*PluginRecommendations](inv)
}

// pluginRecommendationsMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var pluginRecommendationsMethods = []gateway.Method{
	gateway.Unary(Namespace, "describe", func(inv *gateway.Invocation, args describeArgs) (RecommendationDetails, error) {
		return pluginRecommendationsOf(inv).Describe(args.Agent, args.CardID)
	}, gateway.WithService(ServiceName)),
}

func init() { gateway.Declare(PackageName, pluginRecommendationsMethods...) }
