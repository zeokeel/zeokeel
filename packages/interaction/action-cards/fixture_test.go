// Port of DSH packages/interaction/action-cards/tests/fixture.ts: the real
// `agents` and `sessionProjections` registries with stub Agents
// (internal/agenttest) standing in for the not yet ported agent loop.

package actioncards

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const testAction = "test_action"

var proposalFields = map[string]any{"action": testAction, "title": "Counter", "brief": "Keep a counter visible.", "details": map[string]any{"value": "a"}}

func cardAnswer(fields any) string {
	data, _ := json.Marshal(fields)
	return "Here is an option.\n\n```action-card\n" + string(data) + "\n```\n"
}

// mountAgents mounts the real projection registry and `agents` registry.
func mountAgents(t *testing.T, root cordis.Context) *coreagent.AgentRegistry {
	t.Helper()
	registry, err := agenttest.Mount(root)
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

type kindPlugin struct {
	service **ActionCards
	kind    ActionCardKind
}

func (kindPlugin) Name() string     { return "test-kind" }
func (kindPlugin) Inject() []string { return []string{ServiceName} }
func (p kindPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, _ := cordis.Get(ctx, Key)
	*p.service = service
	_, err := service.Register(ctx, p.kind)
	return err
}

type testDetails struct {
	Value string `json:"value"`
}

type actCall struct {
	card    ActionCardProposalOf
	verb    string
	payload json.RawMessage
}

type world struct {
	t         *testing.T
	root      cordis.Context
	cards     *ActionCards
	cardFiber *cordis.Fiber
	kindFiber *cordis.Fiber
	agents    *coreagent.AgentRegistry
	agent     *agenttest.Stub
	live      map[*agenttest.Stub]func()
	mu        sync.Mutex
	calls     []actCall
	step      int
}

func defaultKind(w *world) ActionCardKind {
	return ActionCardKind{
		Action: testAction,
		Details: func(raw json.RawMessage) (any, bool) {
			var d testDetails
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields["value"], &d.Value) != nil {
				return nil, false
			}
			return d, true
		},
		Verbs: map[string]ActionCardVerb{"start": {}, "publish": {Global: true}, "write": {Writes: true}},
		Act: func(_ context.Context, _ coreagent.Agent, card ActionCardProposalOf, verb string, payload json.RawMessage) (ActionCardResult, error) {
			w.mu.Lock()
			w.calls = append(w.calls, actCall{card, verb, payload})
			w.mu.Unlock()
			return Settled(ActionCardDecision{CardID: card.CardID, Action: testAction, Phase: verb}), nil
		},
	}
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// newWorld mounts the card service with one registered kind on a fresh root.
// edit adjusts the kind.
func newWorld(t *testing.T, edit func(*ActionCardKind)) *world {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	w := &world{t: t, root: root, agents: mountAgents(t, root)}
	if _, ok := cordis.Get(root, remoteaccess.Key); !ok {
		mount(t, root, remoteaccess.Plugin{}, nil)
	}
	w.cardFiber = mount(t, root, &Plugin{}, nil)
	kind := defaultKind(w)
	if edit != nil {
		edit(&kind)
	}
	w.kindFiber = mount(t, root, kindPlugin{service: &w.cards, kind: kind}, nil)
	w.agent = w.newAgent("cards-root", "")
	return w
}

func (w *world) newAgent(id string, origin session.SessionOrigin) *agenttest.Stub {
	w.t.Helper()
	agent := agenttest.New(w.root, id, origin)
	w.register(agent)
	return agent
}

// register makes agent the live Agent of its id.
func (w *world) register(agent *agenttest.Stub) {
	w.t.Helper()
	dispose, err := w.agents.Register(w.root, agent)
	if err != nil {
		w.t.Fatal(err)
	}
	if w.live == nil {
		w.live = map[*agenttest.Stub]func(){}
	}
	w.live[agent] = dispose
}

// unregister removes agent from the registry.
func (w *world) unregister(agent *agenttest.Stub) {
	w.live[agent]()
	delete(w.live, agent)
}

// offer logs an answer that ends with a card block, as the loop does after
// the model responds.
func (w *world) offer(fields any, caller *agenttest.Stub, turn int) ActionCardId {
	w.t.Helper()
	if fields == nil {
		fields = proposalFields
	}
	if caller == nil {
		caller = w.agent
	}
	w.step++
	message := llm.CreateAssistantMessage([]llm.ContentBlock{{Type: llm.BlockText, Text: cardAnswer(fields)}}, llm.AssistantProviderMetadata{Provider: "test", Model: "test"})
	data := session.AssistantMessageData{Turn: turn, Step: w.step, Stream: []llm.AssistantStreamRecord{}, Message: message}
	if _, err := caller.Session().Append(session.EventAssistantMessage, data, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		w.t.Fatal(err)
	}
	return ActionCardId(message.ID)
}

func (w *world) act(cardID ActionCardId, verb string) ActionCardResult {
	w.t.Helper()
	result, err := w.cards.Act(nil, w.agent, cardID, verb, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return result
}

func mustJSON(t *testing.T, value any, want string) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("\n got %s\nwant %s", data, want)
	}
}

func contains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v, want %q", err, want)
	}
}
