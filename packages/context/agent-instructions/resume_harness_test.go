// Test-harness extensions for the DSH cases that need session recovery, plugin
// reload, and compaction re-arming. DSH's spec builds those fixtures with the
// production agent loop (`stubAgent(root, original.session.snapshotEvents())`
// plus `agentEvents(ctx, agent).serial('agent/created', ...)`); this harness
// keeps the stub Agents over real Sessions but makes their inbox durable, so a
// resumed Agent's pending input is rebuilt by the production inbox projection
// from the same `agent/inbox/spliced` log the driver would have written.

package agentinstructions

import (
	"encoding/json"
	"slices"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// testInbox is the queue facility the plugin and these tests use; durableInbox
// adds the durable record behind it.
type testInbox interface {
	coreagent.Inbox
	claim() []llm.Message
}

// durableInbox is memInbox plus the durable `agent/inbox/spliced` event the
// production driver appends for every mutation (packages/core/agent-loop's
// ReactLoopInbox.commitLocked).
type durableInbox struct {
	*memInbox
	t       *testing.T
	session *session.Session
}

func (i *durableInbox) log(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message, discard bool) {
	splice := coreagent.InboxSplicedData{Target: target, Start: start, Inserted: append([]llm.Message{}, inserted...)}
	if deleteCount > 0 {
		count := deleteCount
		splice.RemovedCount = &count
		if discard {
			splice.Outcome = coreagent.InboxOutcomeCanceled
		}
	}
	if _, err := i.session.Append(coreagent.EventInboxSpliced, splice, nil); err != nil {
		i.t.Fatalf("log inbox splice: %v", err)
	}
}

func (i *durableInbox) Append(target coreagent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	start := len(*i.list(target))
	i.mu.Unlock()
	if err := i.memInbox.Append(target, message); err != nil {
		return err
	}
	i.log(target, start, 0, []llm.Message{message}, false)
	return nil
}

func (i *durableInbox) Prepend(target coreagent.InboxTarget, message llm.Message) error {
	if err := i.memInbox.Prepend(target, message); err != nil {
		return err
	}
	i.log(target, 0, 0, []llm.Message{message}, false)
	return nil
}

func (i *durableInbox) Replace(id llm.MessageID, message llm.Message) (bool, error) {
	target, index, ok := i.locate(id)
	if !ok {
		return false, nil
	}
	replaced, err := i.memInbox.Replace(id, message)
	if err != nil || !replaced {
		return replaced, err
	}
	i.log(target, index, 1, []llm.Message{message}, true)
	return true, nil
}

func (i *durableInbox) Remove(id llm.MessageID) (bool, error) {
	target, index, ok := i.locate(id)
	if !ok {
		return false, nil
	}
	removed, err := i.memInbox.Remove(id)
	if err != nil || !removed {
		return removed, err
	}
	i.log(target, index, 1, nil, true)
	return true, nil
}

func (i *durableInbox) Splice(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message) ([]llm.Message, error) {
	removed, err := i.memInbox.Splice(target, start, deleteCount, inserted)
	if err != nil {
		return removed, err
	}
	i.log(target, start, deleteCount, inserted, false)
	return removed, nil
}

func (i *durableInbox) locate(id llm.MessageID) (coreagent.InboxTarget, int, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, target := range []coreagent.InboxTarget{coreagent.NextStep, coreagent.NextTurn} {
		for index, message := range *i.list(target) {
			if message.ID == id {
				return target, index, true
			}
		}
	}
	return "", 0, false
}

// restoredInbox replays the production inbox projection over one durable log
// (DSH: a resumed Agent's inbox projection over the same Session).
func restoredInbox(t *testing.T, s *session.Session) *durableInbox {
	t.Helper()
	definition := agentloop.InboxProjectionDefinition()
	state := definition.Init(s.Header(), session.SessionLogOffset(0))
	for _, event := range s.Events() {
		state = definition.Apply(state, event)
	}
	inbox := &durableInbox{memInbox: &memInbox{}, t: t, session: s}
	inbox.nextStep = slices.Clone(state.Queues.NextStep)
	inbox.nextTurn = slices.Clone(state.Queues.NextTurn)
	return inbox
}

// agentDurable creates a stub agent over a real Session whose inbox keeps the
// durable splice record, so it can be resumed from its own log.
func (b *bench) agentDurable(cwd string, seed []session.SessionEvent) *testAgent {
	b.t.Helper()
	agent := b.agent(cwd, seed)
	agent.inbox = &durableInbox{memInbox: &memInbox{}, t: b.t, session: agent.Session()}
	return agent
}

// resume creates a resumed Agent over a fresh Session seeded with the previous
// Agent's log, restoring the pending inbox through the projection.
func (b *bench) resume(cwd string, seed []session.SessionEvent) *testAgent {
	b.t.Helper()
	agent := b.agent(cwd, seed)
	agent.inbox = restoredInbox(b.t, agent.Session())
	return agent
}

// remount disposes the mounted plugin and mounts a fresh instance on the same
// context (DSH `fiber.dispose()` then `mountAgentInstructionsPlugin`).
func (b *bench) remount(cfg map[string]any) {
	b.t.Helper()
	if b.fiber != nil {
		if err := b.fiber.Dispose(); err != nil {
			b.t.Fatal(err)
		}
	}
	fiber, err := mountPlugin(b.root, &Plugin{Ensure: headerCwd}, cfg)
	if err != nil {
		b.t.Fatal(err)
	}
	b.fiber = fiber
}

// preStepClaimed runs one pre-step over the claimed messages, entering them.
func (b *bench) preStepClaimed(agent *testAgent, claimed []llm.Message, step int) coreagent.PreStepDecision {
	b.t.Helper()
	decision, err := b.preStep(agent, nil, claimed, step, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: claimed})
	if err != nil {
		b.t.Fatal(err)
	}
	return decision
}

// commitDecision appends every entered message and notifies the plugin.
func (b *bench) commitDecision(agent *testAgent, decision coreagent.PreStepDecision) {
	b.t.Helper()
	if decision.Kind != coreagent.DecisionEnter {
		return
	}
	for _, message := range decision.Messages {
		appendMessage(b.t, agent.Session(), message)
	}
}

// appendWithSurface appends one user message with a surface intent, as DSH's
// `agent.session.append('user/message', message, { surfaceOp, sourceEventSeqs })`.
func appendWithSurface(t *testing.T, s *session.Session, message llm.Message, op *session.SurfaceOp, sources []session.SessionSeq) session.SessionEvent {
	t.Helper()
	event, err := s.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: *op, SourceEventSeqs: sources})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

// checkpointSource is DSH checkpointSource: a compact-checkpoint message source.
func checkpointSource(compactionID string) llm.MessageSource {
	raw, err := json.Marshal(map[string]string{"kind": "compact-checkpoint", "compactionId": compactionID})
	if err != nil {
		panic(err)
	}
	return llm.MessageSource{Kind: "compact-checkpoint", Raw: raw}
}

// surfaceEventSeq is the seq of one committed agent-instructions message.
func messageSeq(t *testing.T, s *session.Session, id llm.MessageID) session.SessionSeq {
	t.Helper()
	for _, event := range s.Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.ID == id {
			return event.Seq
		}
	}
	t.Fatalf("no event for message %s", id)
	return 0
}
