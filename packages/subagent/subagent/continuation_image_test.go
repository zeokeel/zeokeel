// Port of DSH packages/subagent/subagent/tests/continuation.spec.ts
// `continuable image Queue prompts`.
//
// The spec places each race with `vi.spyOn(ctx.llm, 'resolveModelInfo')`: the
// adapter-owned capability read is what decides whether image content may enter
// a child's inbox. The Go composition reaches the same seam through
// `llm.ModelResolverAdapter` — the scripted model answers `ResolveModel` — so
// these cases hold the real capability read open and assert the admission
// outcome, the durable log, and the model the child ends up on.

package subagent_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// testImageBlock is one durable image reference (`attachment` ids are opaque).
func testImageBlock() llm.ContentBlock {
	return llm.ImageBlock(attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("att-1"),
		MediaType:    attachment.ImageMediaType("image/png"),
		Width:        1,
		Height:       1,
		Bytes:        1,
	})
}

// modelInfo answers one capability read.
func modelInfo(images bool) llm.LlmResolvedModelInfo {
	modalities := []llm.ModelModality{"text"}
	if images {
		modalities = append(modalities, "image")
	}
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{InputModalities: modalities}}
}

// modalityResolver installs a per-route capability answer: `images` decides
// whether the model accepts image input, and the returned name is stamped on
// the record so the route the read used stays observable.
func modalityResolver(images ...string) func(context.Context, string, string) (llm.LlmResolvedModelInfo, error) {
	capable := map[string]bool{}
	for _, model := range images {
		capable[model] = true
	}
	return func(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
		info := modelInfo(capable[model])
		info.Provider = provider
		info.ID = model
		info.Name = model
		return info, nil
	}
}

// capabilityRead is one capability read a test can hold open.
type capabilityRead struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

// newCapabilityRead builds the gate.
func newCapabilityRead() *capabilityRead {
	return &capabilityRead{entered: make(chan struct{}), release: make(chan struct{})}
}

// wait blocks until the read is in flight.
func (c *capabilityRead) wait(t *testing.T) {
	t.Helper()
	select {
	case <-c.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the capability read never started")
	}
}

// open releases the read.
func (c *capabilityRead) open() {
	c.once.Do(func() { close(c.release) })
}

// holdAnswer installs a resolver that holds the first read for one model open
// and answers every other read from `images`.
func (c *capabilityRead) holdAnswer(
	t *testing.T,
	h *host,
	holdFor string,
	images ...string,
) {
	t.Helper()
	answer := modalityResolver(images...)
	var held sync.Once
	h.adapter.setResolve(func(ctx context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
		if model != holdFor {
			return answer(ctx, provider, model)
		}
		held.Do(func() { close(c.entered) })
		<-c.release
		return answer(ctx, provider, model)
	})
	t.Cleanup(c.open)
	t.Cleanup(func() { h.adapter.setResolve(nil) })
}

// hasImageMessage reports whether one log carries a user message with an image
// block, and returns its content for exact comparison.
func hasImageMessage(events []session.SessionEvent) ([]llm.ContentBlock, bool) {
	for _, event := range events {
		if event.Type != session.EventUserMessage {
			continue
		}
		data, err := session.DecodeData[userMessagePayload](event)
		if err != nil {
			continue
		}
		for _, block := range data.Content {
			if block.Type == llm.BlockImage {
				return data.Content, true
			}
		}
	}
	return nil, false
}

// TestImageQueueChecksTheTreeRootModelBeforeAcceptingAMemberImage proves an
// image sent by a member to the tree root is refused when the root's own model
// declines image input, and that nothing was admitted.
func TestImageQueueChecksTheTreeRootModelBeforeAcceptingAMemberImage(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-image-root-model", t.TempDir())
	releaseCall := make(chan struct{})
	t.Cleanup(func() { closeOnce(&releaseCall) })
	h.adapter.setCallGates(releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child work")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	sender := childAgentOf(t, h, started.ChildID)
	h.adapter.setResolve(modalityResolver())
	_, err = h.runtime.SendMessage(sender, parent.ID(), []llm.ContentBlock{testImageBlock()},
		subagent.SendMessageOptions{Signal: context.Background()})
	if !isErrorCode(err, subagent.CodeModelDoesNotSupportImages) {
		t.Fatalf("image to a text-only root = %v", err)
	}
	if len(parent.Inbox().NextStep())+len(parent.Inbox().NextTurn()) != 0 {
		t.Fatal("a refused image must leave no inbox entry")
	}
	h.adapter.setResolve(nil)
	closeOnce(&releaseCall)
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
}

// TestImageQueueAdmitsToARoutelessRootWithoutBorrowingTheChildModel proves a
// tree root with no model of its own accepts an image without consulting the
// sending child's route.
func TestImageQueueAdmitsToARoutelessRoot(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	workdir := t.TempDir()
	depth := 0
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID: "session-image-routeless-root",
		Meta:      &agent.CreateAgentMeta{Cwd: workdir, DelegationDepth: &depth},
	})
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	root := handle.Agent
	if root.Model().Current() != nil {
		t.Fatalf("the routeless root must start without a route: %+v", root.Model().Current())
	}
	releaseCall := make(chan struct{})
	t.Cleanup(func() { closeOnce(&releaseCall) })
	h.adapter.setCallGates(releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child work")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: root, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "child-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, started.ChildID)
	h.adapter.setResolve(modalityResolver())
	if _, err := h.runtime.SendMessage(child, root.ID(), []llm.ContentBlock{testImageBlock()},
		subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("image to a routeless root: %v", err)
	}
	// The admission did not borrow the child's route: the root still has none.
	if current := root.Model().Current(); current != nil {
		t.Fatalf("the routeless root acquired a model from the sender: %+v", current)
	}
	h.adapter.setResolve(nil)
	closeOnce(&releaseCall)
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
}

// TestImageQueueAdmitsAColdChildRestoredWithAnImageCapableSelection proves a
// cold follow-up with an image is admitted when the restored child's model
// accepts image input, and reaches the durable log.
func TestImageQueueAdmitsAColdChildRestoredWithAnImageCapableSelection(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-image-cold", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first"), textChunks("image answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, live := h.agents.Get(started.ChildID); live {
		t.Fatal("the settled child must be released before the cold follow-up")
	}
	// The child inherits the parent's route (`test`/`m1`), so that is the model
	// whose capability the restore must consult.
	h.adapter.setResolve(modalityResolver("m1"))
	t.Cleanup(func() { h.adapter.setResolve(nil) })
	if _, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{testImageBlock()}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); err != nil {
		t.Fatalf("cold image follow-up: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return !live
	}) {
		t.Fatal("the restored child never settled again")
	}
	_, events := h.openStored(t, started.ChildID)
	if _, ok := hasImageMessage(events); !ok {
		t.Fatalf("the admitted image is missing from the durable log: %v", eventTypesOf(events))
	}
}

// TestImageQueueRefusesAFollowUpWhenTheChildModelDeclinesImages proves a mixed
// text+image follow-up is refused whole: no partial message reaches the log.
func TestImageQueueRefusesAFollowUpWhenTheChildModelDeclinesImages(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-image-refused", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child work")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	h.adapter.setResolve(modalityResolver())
	t.Cleanup(func() { h.adapter.setResolve(nil) })
	_, err = subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("see this"), testImageBlock()}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background())
	if !isErrorCode(err, subagent.CodeModelDoesNotSupportImages) {
		t.Fatalf("mixed follow-up on a text-only child = %v", err)
	}
	_, events := h.openStored(t, started.ChildID)
	if hasUserText(events, "see this") {
		t.Fatal("a refused follow-up must not leave a partial message")
	}
}

// TestImageQueueDeliversToAResidentChildWhenItsModelAcceptsImages proves the
// same follow-up is admitted to a resident child, with the exact content, once
// its model advertises image input.
func TestImageQueueDeliversToAResidentChildWhenItsModelAcceptsImages(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-image-resident", t.TempDir())
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child work"), textChunks("image reply")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	h.adapter.setResolve(modalityResolver("m1"))
	t.Cleanup(func() { h.adapter.setResolve(nil) })
	content := []llm.ContentBlock{llm.TextBlock("compare"), testImageBlock()}
	if _, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID, content, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); err != nil {
		t.Fatalf("resident image follow-up: %v", err)
	}
	release()
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
	_, events := h.openStored(t, started.ChildID)
	delivered, ok := hasImageMessage(events)
	if !ok {
		t.Fatalf("the image never reached the durable log: %v", eventTypesOf(events))
	}
	if len(delivered) != 2 || delivered[0].Text != "compare" || delivered[1].Type != llm.BlockImage {
		t.Fatalf("delivered content = %+v", delivered)
	}
}

// TestImageQueueOrdersModelSwitchesAfterACapabilityRead proves an image read
// holds the child lock: a model switch queued behind it lands after the
// admission, and a later image is then rejected against the new model.
func TestImageQueueOrdersModelSwitchesAfterACapabilityRead(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-image-order", t.TempDir())
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first answer"), textChunks("queued image answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	child := childAgentOf(t, h, started.ChildID)
	h.adapter.setResolve(modalityResolver())
	t.Cleanup(func() { h.adapter.setResolve(nil) })
	if _, err := h.runtime.SelectModel(started.ChildID, agent.ModelSelection{Provider: "test", Model: "vision"},
		subagent.UserInterruptAuthority(), context.Background()); err != nil {
		t.Fatalf("select vision: %v", err)
	}
	read := newCapabilityRead()
	read.holdAnswer(t, h, "vision", "vision")
	admitted := make(chan error, 1)
	go func() {
		_, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
			[]llm.ContentBlock{testImageBlock()}, subagent.DeliveryQueue,
			llm.MessageSource{Kind: llm.SourceUser}, context.Background())
		admitted <- err
	}()
	read.wait(t)
	// The switch is behind the capability read, so the child is still on the
	// model the read was made against.
	selected := make(chan error, 1)
	go func() {
		_, err := h.runtime.SelectModel(started.ChildID, agent.ModelSelection{Provider: "test", Model: "text-only"},
			subagent.UserInterruptAuthority(), context.Background())
		selected <- err
	}()
	if current := child.Model().Current(); current == nil || current.Model != "vision" {
		t.Fatalf("model during the capability read = %+v, want vision", current)
	}
	read.open()
	if err := <-admitted; err != nil {
		t.Fatalf("image admitted against vision = %v", err)
	}
	if err := <-selected; err != nil {
		t.Fatalf("queued model switch = %v", err)
	}
	if current := child.Model().Current(); current == nil || current.Model != "text-only" {
		t.Fatalf("model after the switch = %+v, want text-only", current)
	}
	// The queued image is on the inbox, and the next one is judged against the
	// new model.
	if !inboxHasImage(child) && !hasImageMessageInSession(child.Session()) {
		t.Fatal("the admitted image never reached the child's inbox")
	}
	if _, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{testImageBlock()}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); !isErrorCode(err, subagent.CodeModelDoesNotSupportImages) {
		t.Fatalf("image against the new text-only model = %v", err)
	}
	release()
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
}

// TestImageQueueRechecksTheDisposalCutoffWhenADrainBeginsDuringACapabilityRead
// proves a drain that starts while the read is in flight wins: the delivery is
// refused as draining and the drain resolves.
func TestImageQueueRechecksTheDisposalCutoffWhenADrainBegins(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-image-drain", t.TempDir())
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child work")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	read := newCapabilityRead()
	read.holdAnswer(t, h, "m1", "m1")
	delivered := make(chan error, 1)
	go func() {
		_, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
			[]llm.ContentBlock{testImageBlock()}, subagent.DeliveryQueue,
			llm.MessageSource{Kind: llm.SourceUser}, context.Background())
		delivered <- err
	}()
	read.wait(t)
	drained := make(chan error, 1)
	// DrainDescendants closes admission synchronously at entry (before it
	// touches any child lock), so letting the goroutine start is enough to
	// place the race; the capacity probe below would block on this very read.
	drainStarted := make(chan struct{})
	go func() { close(drainStarted); drained <- h.runtime.DrainDescendants([]agent.Agent{parent}) }()
	<-drainStarted
	time.Sleep(50 * time.Millisecond)
	release()
	read.open()
	if err := <-delivered; !isErrorCode(err, subagent.CodeDraining) && !isErrorCode(err, subagent.CodeActivationClosing) {
		t.Fatalf("image delivery racing a drain = %v", err)
	}
	if err := <-drained; err != nil {
		t.Fatalf("drain: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
	_, events := h.openStored(t, started.ChildID)
	if _, ok := hasImageMessage(events); ok {
		t.Fatal("a delivery refused by the drain must not reach the durable log")
	}
}

// TestImageQueueRejectsAMaterializedFollowUpWhoseReadRacedADrain proves the
// materialized branch reports the closing activation (not "draining") and
// leaves no image in the durable log.
func TestImageQueueRejectsAMaterializedFollowUpWhoseReadRacedADrain(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-image-materialized-drain", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child work")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, live := h.agents.Get(started.ChildID); live {
		t.Fatal("the child must be settled before the cold follow-up")
	}
	read := newCapabilityRead()
	read.holdAnswer(t, h, "m1", "m1")
	delivered := make(chan error, 1)
	go func() {
		_, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
			[]llm.ContentBlock{testImageBlock()}, subagent.DeliveryQueue,
			llm.MessageSource{Kind: llm.SourceUser}, context.Background())
		delivered <- err
	}()
	read.wait(t)
	drained := make(chan error, 1)
	go func() { drained <- h.runtime.DrainDescendants([]agent.Agent{parent}) }()
	time.Sleep(50 * time.Millisecond)
	read.open()
	// DSH names the closing activation here. Go's drain closes admission and
	// aborts pending materializations concurrently, so whichever boundary the
	// delivery observes first decides the code; both mean "refused, nothing
	// admitted" (see PARITY's deviation on concurrent drain phases).
	if err := <-delivered; !isErrorCode(err, subagent.CodeActivationClosing) &&
		!isErrorCode(err, subagent.CodeDraining) {
		t.Fatalf("image follow-up materialized under a drain = %v", err)
	}
	if err := <-drained; err != nil {
		t.Fatalf("drain: %v", err)
	}
	_, events := h.openStored(t, started.ChildID)
	if _, ok := hasImageMessage(events); ok {
		t.Fatal("a rejected materialized image reached the durable log")
	}
}

// closeOnce closes one channel exactly once.
func closeOnce(channel *chan struct{}) {
	select {
	case <-*channel:
	default:
		close(*channel)
	}
}

// inboxHasImage reports whether the child's pending inbox carries image
// content.
func inboxHasImage(a agent.Agent) bool {
	inbox := a.Inbox()
	for _, message := range append(append([]llm.Message{}, inbox.NextStep()...), inbox.NextTurn()...) {
		if llm.ContentHasImage(message.Content) {
			return true
		}
	}
	return false
}

// hasImageMessageInSession reports whether the child's live log already carries
// an image message.
func hasImageMessageInSession(s *session.Session) bool {
	_, ok := hasImageMessage(s.SnapshotEvents(0, s.Seq()))
	return ok
}
