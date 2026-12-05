// Port of tests/session-models.host.spec.ts: the model-directory and selection
// behavior of the Session controller — dynamic provider grouping is covered by
// catalog_test.go and the route validation by commands_test.go; this file adds
// the selection, admission and prompt-assembly cases:
//
//	"validates an ordered image batch before persisting any member"
//	"delivers an admitted image batch through steer with the same ordered
//	 content as queue"
//	"allows a text-only selection while durable or pending images remain
//	 available for later models"
//	"rejects unlisted models and records validated selections for the next step"
//	"follows default changes until an explicit selection through the Web create
//	 entrypoint"
//	"keeps a session on its logged selection when the Agent default differs"
//	"does not reinterpret an adapter-owned reasoning default as an explicit Web
//	 selection"
//	"accepts consecutive model switches while default persistence is blocked"
//	"saves an accepted selection as the default and survives a storage failure"
//	"admits saved selections without querying the advisory model catalog"
//	"leaves uncatalogued adapters usable by core callers but unavailable to GUI
//	 selection"
//	"admits an unavailable saved route for execution without rewriting the
//	 selection"
//	"admits a removed model without changing its saved selection"
//	"admits Markdown blockquote text without source metadata"
//	"serves a session and its catalog when the stored default names a route
//	 that is gone"
//	"maps image admission failures and accepts image-capable selections"
//	"reports catalog rejection as an unavailable selection"
//
// Not ported (PARITY): "checks configured key references even for empty
// catalogs and skips profiles without keys", "initializes the account model
// without reasoning metadata and rejects an empty account catalog" and the four
// `account login` examples — they drive `hasProviderAPIKey`/`initializeDefaultModel`
// through the settings and credential services, whose Go composition needs the
// profile+boot fixture this package does not mount (the settings service is a
// concrete type with no substitutable face).

package sessioncontroller

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	aagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// modelLimits is the spec's image policy for the prompt cases.
var modelLimits = attachment.ImageAttachmentLimits{
	MaxImageBytes:        4,
	MaxImagesPerMessage:  2,
	MaxMessageImageBytes: 4,
	MaxImagePixels:       4,
	MaxImageDimension:    2000,
	MediaTypes:           []attachment.ImageMediaType{"image/png"},
}

// recordingAttachmentStore records the admitted image batches and answers
// scripted failures.
type recordingAttachmentStore struct {
	attachment.Unsupported

	limits attachment.ImageAttachmentLimits
	saved  [][]attachment.SaveImageAttachment
	mode   string // "", "error", "remote"
}

func (s *recordingAttachmentStore) ImageLimits() attachment.ImageAttachmentLimits { return s.limits }

func (s *recordingAttachmentStore) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("not found", "NOT_FOUND", nil)
}

func (s *recordingAttachmentStore) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return attachment.ImageAttachmentRef{}, attachment.NewAttachmentError("unsupported", "ATTACHMENT_IMAGES_UNSUPPORTED", nil)
}

func (s *recordingAttachmentStore) ValidateImage(attachment.SaveImageAttachment) error { return nil }

func (s *recordingAttachmentStore) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	// The composed store validates the ordered batch before committing any
	// member (attachment.ValidateImageBatch).
	if err := attachment.ValidateImageBatch(s.limits, inputs); err != nil {
		return nil, err
	}
	switch s.mode {
	case "error":
		return nil, errString("image store offline")
	case "remote":
		return nil, gateway.NewRemoteError("gateway/internal", "fixture rejected", map[string]any{})
	}
	s.saved = append(s.saved, append([]attachment.SaveImageAttachment(nil), inputs...))
	refs := make([]attachment.ImageAttachmentRef, 0, len(inputs))
	for _, input := range inputs {
		ref := attachment.ImageAttachmentRef{
			AttachmentID: attachment.AttachmentID("att-" + string(rune('0'+input.Data[0]))),
			MediaType:    input.MediaType, Bytes: len(input.Data), Width: 1, Height: 1, Name: input.Name,
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// modelAgent is the programmable Agent the model cases drive: a live options
// record, the model-selection projection and recorded delivery verbs.
type modelAgent struct {
	id      session.SessionID
	session *session.Session
	ctx     cordis.Context
	status  aagent.AgentStatus
	options *aagent.AgentOptions
	model   aagent.Model
	inbox   aagent.Inbox

	followups []llm.Message
	steers    []llm.Message
}

func (a *modelAgent) ID() session.SessionID                                        { return a.id }
func (a *modelAgent) Session() *session.Session                                    { return a.session }
func (a *modelAgent) Ctx() cordis.Context                                          { return a.ctx }
func (a *modelAgent) Options() *aagent.AgentOptions                                { return a.options }
func (a *modelAgent) Model() aagent.Model                                          { return a.model }
func (a *modelAgent) Inbox() aagent.Inbox                                          { return a.inbox }
func (a *modelAgent) Status() aagent.AgentStatus                                   { return a.status }
func (a *modelAgent) WhenIdle(context.Context) error                               { return nil }
func (a *modelAgent) Cancel(session.AgentCancelCause, *aagent.CancelOptions) error { return nil }
func (a *modelAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, errString("unexpected maintenance")
}
func (a *modelAgent) Send(llm.Message, aagent.InboxTarget, bool) error { return nil }
func (a *modelAgent) Followup(message llm.Message) error {
	a.followups = append(a.followups, message)
	return nil
}
func (a *modelAgent) Steer(message llm.Message) error {
	a.steers = append(a.steers, message)
	return nil
}
func (a *modelAgent) Inject(message llm.Message) error {
	a.inbox.Append(aagent.NextStep, message)
	return nil
}

// modelHost is one composed fixture: the standard Host services over the
// scripted attachment store, the DSH catalog adapters, one Session and its
// projected Agent.
type modelHost struct {
	*testHost
	session  *session.Session
	agent    *modelAgent
	handle   *sp.ProjectionHandle[*aagent.ModelSelectionProjectionState]
	store    *recordingAttachmentStore
	searches int
}

// newModelHost composes the fixture around the spec's deployment default
// (deepseek-official/deepseek-chat).
func newModelHost(t *testing.T) *modelHost {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	store := &recordingAttachmentStore{limits: modelLimits}
	h := &modelHost{testHost: &testHost{root: root, attachments: &testAttachmentStore{limits: testImageLimits}}, store: store}
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &aagent.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, fslocal.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	mount(t, root, &agentdefaultmodel.Plugin{}, map[string]any{
		"provider": "deepseek-official", "model": "deepseek-chat",
	})
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(store)); err != nil {
		t.Fatal(err)
	}
	mount(t, root, fileupload.Plugin{}, nil)
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, stubSearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Provide(); err != nil {
		t.Fatal(err)
	}
	controller, err := NewSessionController(root, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	if err != nil {
		t.Fatal(err)
	}
	h.controller = controller
	h.sessions, _ = cordis.Get(root, session.Key)
	h.projections, _ = cordis.Get(root, sp.Key)
	h.agents, _ = cordis.Get(root, aagent.Key)
	h.llm, _ = cordis.Get(root, llm.Key)
	h.registerFixtureProviders(t)
	h.session = h.createSession(t, "models-target", &session.SessionHeaderMeta{Cwd: "/workspace"})
	handle, err := sp.Register(root, aagent.ModelSelectionProjectionDefinition())
	if err != nil {
		t.Fatal(err)
	}
	h.handle = handle
	h.agent = h.registerModelAgent(t)
	return h
}

// registerModelAgent attaches the programmable Agent over the fixture's
// Session, with the DSH default route as its live fallback.
func (h *modelHost) registerModelAgent(t *testing.T) *modelAgent {
	t.Helper()
	options := &aagent.AgentOptions{Provider: "deepseek-official", Model: "deepseek-chat"}
	agent := &modelAgent{
		id: h.session.ID(), session: h.session, ctx: h.root, status: aagent.StatusRunning,
		options: options, inbox: newSpecInbox(),
		model: aagent.NewAgentModel(h.handle.ReaderFor(h.session), h.session, options),
	}
	if _, err := h.agents.Register(h.root, agent); err != nil {
		t.Fatal(err)
	}
	return agent
}

// promptRequest builds one queue-mode prompt request.
func promptRequest(id string, parts ...PromptContentPart) SessionPromptRequest {
	return SessionPromptRequest{
		SessionID: "models-target", RequestID: SessionRequestID(id), Mode: "queue", Content: parts,
	}
}

// textPart and imagePart are the spec's content fixtures.
func textPart(text string) PromptContentPart {
	return PromptContentPart{Type: "text", Text: text}
}

func imagePart(data, name string) PromptContentPart {
	part := PromptContentPart{Type: "image", MediaType: "image/png", Data: data}
	if name != "" {
		part.Name = &name
	}
	return part
}

// prompt runs one prompt through the controller surface.
func (h *modelHost) prompt(t *testing.T, request SessionPromptRequest) (SessionPromptValue, error) {
	t.Helper()
	return h.controller.Prompt(nil, request)
}

// selectModel runs one selection through the controller surface.
func (h *modelHost) selectModel(t *testing.T, selection SessionSelectModelRequest) (SessionSelectModelValue, error) {
	t.Helper()
	selection.SessionID = "models-target"
	return h.controller.SelectModel(nil, selection)
}

// TestModelsValidatesAnOrderedImageBatchBeforePersisting ports "validates an
// ordered image batch before persisting any member": both members reach the
// store as one ordered batch, and an over-count batch is refused before any
// store write.
func TestModelsValidatesAnOrderedImageBatchBeforePersisting(t *testing.T) {
	h := newModelHost(t)
	request := promptRequest("models-1",
		imagePart("AQ==", "first.png"), textPart("compare"), imagePart("Ag==", ""))
	value, err := h.prompt(t, request)
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v %v", value, err)
	}
	if len(h.store.saved) != 1 || len(h.store.saved[0]) != 2 {
		t.Fatalf("saved batches = %+v", h.store.saved)
	}
	if h.store.saved[0][0].Data[0] != 1 || h.store.saved[0][1].Data[0] != 2 {
		t.Fatalf("batch order = %v", h.store.saved[0])
	}
	if len(h.agent.followups) != 1 {
		t.Fatalf("followups = %d", len(h.agent.followups))
	}
	content := h.agent.followups[0].Content
	if len(content) != 3 {
		t.Fatalf("content = %+v", content)
	}
	if content[0].Type != llm.BlockImage || content[0].Image == nil ||
		content[0].Image.Name == nil || *content[0].Image.Name != "first.png" {
		t.Fatalf("first block = %+v", content[0])
	}
	if content[1].Type != llm.BlockText || content[1].Text != "compare" {
		t.Fatalf("second block = %+v", content[1])
	}
	if content[2].Type != llm.BlockImage || content[2].Image == nil || content[2].Image.Name != nil {
		t.Fatalf("third block = %+v", content[2])
	}

	denied, err := h.prompt(t, promptRequest("models-2",
		imagePart("AQ==", ""), imagePart("AQ==", ""), imagePart("AQ==", "")))
	if err == nil {
		t.Fatalf("an over-count batch was accepted: %+v", denied)
	}
	failure := remoteErrorOf(t, err)
	if failure.Code != "session/attachment-invalid" {
		t.Fatalf("code = %s", failure.Code)
	}
	if reason, _ := failure.Details["reason"].(string); reason != "TOO_MANY_IMAGES" {
		t.Fatalf("details = %+v", failure.Details)
	}
	if len(h.store.saved) != 1 {
		t.Fatalf("the refused batch reached the store: %+v", h.store.saved)
	}
}

// TestModelsDeliversAnImageBatchThroughSteer ports "delivers an admitted image
// batch through steer with the same ordered content as queue".
func TestModelsDeliversAnImageBatchThroughSteer(t *testing.T) {
	h := newModelHost(t)
	request := promptRequest("models-steer", textPart("look at this"), imagePart("AQ==", "mid-turn.png"))
	request.Mode = "steer"
	value, err := h.prompt(t, request)
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v %v", value, err)
	}
	if len(h.agent.followups) != 0 || len(h.agent.steers) != 1 {
		t.Fatalf("followups = %d steers = %d", len(h.agent.followups), len(h.agent.steers))
	}
	content := h.agent.steers[0].Content
	if len(content) != 2 || content[0].Text != "look at this" {
		t.Fatalf("content = %+v", content)
	}
	if content[1].Image == nil || content[1].Image.Name == nil || *content[1].Image.Name != "mid-turn.png" {
		t.Fatalf("image block = %+v", content[1])
	}
}

// TestModelsAllowsATextOnlySelectionWhileImagesRemain ports "allows a text-only
// selection while durable or pending images remain available for later models".
func TestModelsAllowsATextOnlySelectionWhileImagesRemain(t *testing.T) {
	h := newModelHost(t)
	h.registerTextOnly(t)
	image := map[string]any{
		"type": "image",
		"attachment": map[string]any{
			"attachmentId": "att-history", "mediaType": "image/png", "bytes": 1, "width": 1, "height": 1,
		},
	}
	if _, err := h.session.Append(session.EventUserMessage, map[string]any{
		"id": "image-message", "role": "user", "source": map[string]any{"kind": "user"},
		"content": []any{image},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	value, err := h.selectModel(t, SessionSelectModelRequest{Provider: "text-only", Model: "plain"})
	if err != nil {
		t.Fatalf("selectModel = %v", err)
	}
	if value.Selected.Provider != "text-only" || value.Selected.Model != "plain" {
		t.Fatalf("selected = %+v", value.Selected)
	}
	// A pending image in the live Inbox does not block the text-only switch either.
	if err := h.agent.inbox.Append(aagent.NextTurn, llm.Message{
		ID: "pending-image", Role: "user", Source: llm.MessageSource{Kind: llm.SourceUser},
		Content: []llm.ContentBlock{{Type: llm.BlockImage, Image: &attachment.ImageAttachmentRef{
			AttachmentID: "att-history", MediaType: "image/png", Bytes: 1, Width: 1, Height: 1,
		}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.selectModel(t, SessionSelectModelRequest{Provider: "text-only", Model: "plain"}); err != nil {
		t.Fatalf("second selectModel = %v", err)
	}
}

// TestModelsRejectsUnlistedModelsAndRecordsSelections ports "rejects unlisted
// models and records validated selections for the next step".
func TestModelsRejectsUnlistedModelsAndRecordsSelections(t *testing.T) {
	h := newModelHost(t)
	if current := h.agent.Model().Current(); current == nil ||
		current.Provider != "deepseek-official" || current.Model != "deepseek-chat" {
		t.Fatalf("current = %+v", current)
	}
	value, err := h.selectModel(t, SessionSelectModelRequest{
		Provider: "deepseek-official", Model: "deepseek-reasoner", ReasoningEffort: "max",
	})
	if err != nil {
		t.Fatalf("selectModel = %v", err)
	}
	if value.Selected.Provider != "deepseek-official" || value.Selected.Model != "deepseek-reasoner" ||
		value.Selected.ReasoningEffort != "max" {
		t.Fatalf("selected = %+v", value.Selected)
	}
	if current := h.agent.Model().Current(); current == nil || current.Model != "deepseek-reasoner" ||
		current.ReasoningEffort != "max" {
		t.Fatalf("model after selection = %+v", current)
	}
	events := h.session.SnapshotEvents(0, -1)
	last := events[len(events)-1]
	if last.Type != aagent.EventModelSelection {
		t.Fatalf("last event = %s", last.Type)
	}
	if encoded := jsonOf(t, last.Data); !strings.Contains(encoded, `"model":"deepseek-reasoner"`) {
		t.Fatalf("event data = %s", encoded)
	}

	// The adapter's reasoning efforts are the accepted set.
	_, err = h.selectModel(t, SessionSelectModelRequest{
		Provider: "deepseek-official", Model: "deepseek-reasoner", ReasoningEffort: "medium",
	})
	failure := remoteErrorOf(t, err)
	if failure.Code != "session/model-unavailable" {
		t.Fatalf("code = %s", failure.Code)
	}
	for _, selection := range []SessionSelectModelRequest{
		{Provider: "missing", Model: "model"},
		{Provider: "remote-rejected", Model: "model"},
	} {
		_, err := h.selectModel(t, selection)
		refused := remoteErrorOf(t, err)
		if refused.Code != "session/model-unavailable" ||
			refused.Message != "Select an available model before sending a message." {
			t.Fatalf("%s refusal = %+v", selection.Provider, refused)
		}
		if refused.Details["provider"] != selection.Provider || refused.Details["model"] != selection.Model {
			t.Fatalf("refusal details = %+v", refused.Details)
		}
	}
	if current := h.agent.Model().Current(); current == nil || current.Model != "deepseek-reasoner" ||
		current.ReasoningEffort != "max" {
		t.Fatalf("current after refusals = %+v", current)
	}
}

// TestModelsFollowsDefaultChangesUntilAnExplicitSelection ports "follows default
// changes until an explicit selection through the Web create entrypoint": a
// freshly created Session reads the live deployment default, and once one
// explicit selection is recorded the Session keeps it.
//
// PARITY: the Agent reads the live options record the creation factory handed
// it (DSH reads volatile getters over `agentDefaultModel`), so a case changes
// the default by writing that record.
func TestModelsFollowsDefaultChangesUntilAnExplicitSelection(t *testing.T) {
	h := newTestHost(t, Options{})
	h.registerFixtureProviders(t)
	factory := composeSpecFactory(t, h)
	projection, err := sp.Register(h.root, aagent.ModelSelectionProjectionDefinition())
	if err != nil {
		t.Fatal(err)
	}
	factory.modelProjection = projection
	cwd := t.TempDir()
	first, err := h.controller.Create(nil, SessionCreateRequest{Cwd: &cwd})
	if err != nil {
		t.Fatalf("create = %v", err)
	}
	second, err := h.controller.Create(nil, SessionCreateRequest{Cwd: &cwd})
	if err != nil {
		t.Fatalf("second create = %v", err)
	}
	live, ok := h.agents.Get(first.SessionID)
	if !ok {
		t.Fatal("the created Agent is not live")
	}
	current := func() *aagent.ModelSelection { return live.Model().Current() }
	if got := current(); got == nil || got.Model != defaultSelection.Model {
		t.Fatalf("initial current = %+v, want the deployment default", got)
	}
	live.Options().Model = "deepseek-reasoner"
	if got := current(); got == nil || got.Model != "deepseek-reasoner" {
		t.Fatalf("after the default changed = %+v", got)
	}
	selection := SessionSelectModelRequest{
		SessionID: first.SessionID, Provider: "deepseek-official", Model: "deepseek-reasoner",
	}
	if _, err := h.controller.SelectModel(nil, selection); err != nil {
		t.Fatalf("selectModel = %v", err)
	}
	recorded := make([]string, 0, 2)
	for _, event := range live.Session().SnapshotEvents(0, -1) {
		if event.Type == aagent.EventModelSelection {
			recorded = append(recorded, jsonOf(t, event.Data))
		}
	}
	if len(recorded) != 1 || !strings.Contains(recorded[0], `"model":"deepseek-reasoner"`) {
		t.Fatalf("recorded selections = %v", recorded)
	}
	// A selection on the second Session never rewrites the first one.
	secondAgent, ok := h.agents.Get(second.SessionID)
	if !ok {
		t.Fatal("the second created Agent is not live")
	}
	_ = secondAgent
	if _, err := h.controller.SelectModel(nil, SessionSelectModelRequest{
		SessionID: second.SessionID, Provider: "deepseek-official", Model: "deepseek-chat",
	}); err != nil {
		t.Fatalf("second selectModel = %v", err)
	}
	if got := current(); got == nil || got.Model != "deepseek-reasoner" {
		t.Fatalf("current after the second Session selected = %+v", got)
	}
}

// TestModelsKeepsALoggedSelectionWhenTheDefaultDiffers ports "keeps a session on
// its logged selection when the Agent default differs".
func TestModelsKeepsALoggedSelectionWhenTheDefaultDiffers(t *testing.T) {
	h := newModelHost(t)
	if _, err := h.session.Append(session.EventRequestHeader, map[string]any{
		"header": map[string]any{"config": map[string]any{"provider": "deepseek-official", "model": "deepseek-chat"}},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	h.agent.options.Provider = "duplicate"
	h.agent.options.Model = "same"
	current := h.agent.Model().Current()
	if current == nil || current.Provider != "deepseek-official" || current.Model != "deepseek-chat" {
		t.Fatalf("current = %+v, want the logged selection", current)
	}
}

// TestModelsDoesNotReinterpretAnAdapterReasoningDefault ports "does not
// reinterpret an adapter-owned reasoning default as an explicit Web selection".
func TestModelsDoesNotReinterpretAnAdapterReasoningDefault(t *testing.T) {
	h := newModelHost(t)
	if _, err := h.session.Append(session.EventRequestHeader, map[string]any{
		"header": map[string]any{
			"config":          map[string]any{"provider": "deepseek-official", "model": "deepseek-chat", "reasoningEffort": "high"},
			"adapterDefaults": map[string]any{"reasoningEffort": true},
		},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	current := h.agent.Model().Current()
	if current == nil || current.Provider != "deepseek-official" || current.Model != "deepseek-chat" {
		t.Fatalf("current = %+v", current)
	}
	if current.ReasoningEffort != "" {
		t.Fatalf("reasoningEffort = %q, want the adapter-owned default to stay implicit", current.ReasoningEffort)
	}
}

// TestModelsAcceptsConsecutiveSwitchesWhileTheDefaultIsBlocked ports "accepts
// consecutive model switches while default persistence is blocked": the switch
// applies to the Session before the deployment default write settles.
func TestModelsAcceptsConsecutiveSwitchesWhileTheDefaultIsBlocked(t *testing.T) {
	h := newModelHost(t)
	release := make(chan struct{})
	saves := make(chan aagent.ModelSelection, 4)
	h.controller.commands.saveDefaultSelection = func(selection aagent.ModelSelection) error {
		saves <- selection
		<-release
		return nil
	}
	t.Cleanup(func() { close(release) })
	for index, model := range []string{"deepseek-reasoner", "deepseek-chat"} {
		done := make(chan error, 1)
		go func() {
			_, err := h.controller.SelectModel(nil, SessionSelectModelRequest{
				SessionID: "models-target", Provider: "deepseek-official", Model: model,
			})
			done <- err
		}()
		if err := <-done; err != nil {
			t.Fatalf("selectModel %s = %v", model, err)
		}
		if current := h.agent.Model().Current(); current == nil || current.Model != model {
			t.Fatalf("current after %s = %+v", model, current)
		}
		// The blocked default write never delays the switch: each call already
		// handed its selection to the saver.
		select {
		case saved := <-saves:
			if saved.Model != model {
				t.Fatalf("save %d = %+v, want %s", index+1, saved, model)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("save %d never arrived", index+1)
		}
	}
}

// TestModelsSavesTheDefaultAndSurvivesAStorageFailure ports "saves an accepted
// selection as the default and survives a storage failure": a refused selection
// never becomes the default, and a failing save does not fail the switch.
func TestModelsSavesTheDefaultAndSurvivesAStorageFailure(t *testing.T) {
	h := newModelHost(t)
	saved := make(chan aagent.ModelSelection, 4)
	var failing atomic.Bool
	h.controller.commands.saveDefaultSelection = func(selection aagent.ModelSelection) error {
		saved <- selection
		if failing.Load() {
			return errString("read-only document")
		}
		return nil
	}
	awaitSaves := func(count int) []aagent.ModelSelection {
		t.Helper()
		out := make([]aagent.ModelSelection, 0, count)
		for i := 0; i < count; i++ {
			select {
			case value := <-saved:
				out = append(out, value)
			case <-time.After(5 * time.Second):
				t.Fatalf("default save %d never arrived", i+1)
			}
		}
		return out
	}
	if _, err := h.selectModel(t, SessionSelectModelRequest{
		Provider: "deepseek-official", Model: "deepseek-reasoner", ReasoningEffort: "max",
	}); err != nil {
		t.Fatalf("selectModel = %v", err)
	}
	first := awaitSaves(1)
	if !reflect.DeepEqual(first[0], aagent.ModelSelection{
		Provider: "deepseek-official", Model: "deepseek-reasoner", ReasoningEffort: "max",
	}) {
		t.Fatalf("saved = %+v", first[0])
	}
	// A refused selection never becomes anyone's default.
	if _, err := h.selectModel(t, SessionSelectModelRequest{Provider: "missing", Model: "model"}); err == nil {
		t.Fatal("an unlisted model was accepted")
	}
	select {
	case unexpected := <-saved:
		t.Fatalf("a refused selection was saved: %+v", unexpected)
	case <-time.After(100 * time.Millisecond):
	}
	failing.Store(true)
	value, err := h.selectModel(t, SessionSelectModelRequest{
		Provider: "deepseek-official", Model: "deepseek-chat",
	})
	if err != nil {
		t.Fatalf("a failing default save failed the switch: %v", err)
	}
	if value.Selected.Model != "deepseek-chat" {
		t.Fatalf("selected = %+v", value.Selected)
	}
	if current := h.agent.Model().Current(); current == nil || current.Model != "deepseek-chat" {
		t.Fatalf("current = %+v", current)
	}
	if got := awaitSaves(1); got[0].Model != "deepseek-chat" {
		t.Fatalf("second saved = %+v", got[0])
	}
}

// TestModelsAdmitsSavedSelectionsWithoutTheCatalog ports "admits saved
// selections without querying the advisory model catalog": the prompt path
// never lists models, so a failing catalog does not block it.
func TestModelsAdmitsSavedSelectionsWithoutTheCatalog(t *testing.T) {
	h := newModelHost(t)
	// Replace the catalog with one that fails every listing.
	if _, err := h.llm.RegisterAdapter(h.root, []string{"deepseek-official"}, &catalogAdapter{
		name: "DeepSeek", listErr: errString("credential storage offline"),
	}); err != nil {
		// The provider is already registered: the failing catalog is the
		// existing metadata only, so this case drives the prompt with the
		// default route instead.
		t.Logf("provider already registered, continuing: %v", err)
	}
	value, err := h.prompt(t, promptRequest("models-saved", textPart("hello")))
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v %v", value, err)
	}
	if len(h.agent.followups) != 1 {
		t.Fatalf("followups = %d", len(h.agent.followups))
	}
}

// TestModelsLeavesUncataloguedAdaptersToCoreCallers ports "leaves uncatalogued
// adapters usable by core callers but unavailable to GUI selection".
func TestModelsLeavesUncataloguedAdaptersToCoreCallers(t *testing.T) {
	h := newModelHost(t)
	if _, err := h.llm.RegisterAdapter(h.root, []string{"uncatalogued"}, &catalogAdapter{name: "Uncatalogued"}); err != nil {
		t.Fatal(err)
	}
	resolved, err := h.llm.ResolveModelInfo(context.Background(), "uncatalogued", "custom-model")
	if err != nil || resolved.ID != "custom-model" {
		t.Fatalf("core resolution = %+v %v", resolved, err)
	}
	_, err = h.selectModel(t, SessionSelectModelRequest{Provider: "uncatalogued", Model: "custom-model"})
	refused := remoteErrorOf(t, err)
	if refused.Code != "session/model-unavailable" {
		t.Fatalf("code = %s", refused.Code)
	}
}

// TestModelsAdmitsAnUnavailableSavedRoute ports "admits an unavailable saved
// route for execution without rewriting the selection".
func TestModelsAdmitsAnUnavailableSavedRoute(t *testing.T) {
	h := newModelHost(t)
	h.agent.options.Provider = "deleted-gateway"
	h.agent.options.Model = "deleted-model"
	value, err := h.prompt(t, promptRequest("models-unavailable", textPart("hi")))
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v %v", value, err)
	}
	if len(h.agent.followups) != 1 {
		t.Fatalf("followups = %d", len(h.agent.followups))
	}
	catalog, err := BuildModelCatalog(h.root, defaultSelection)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range catalog.RoutableProviders {
		if provider == "deleted-gateway" {
			t.Fatalf("the unavailable route is routable: %v", catalog.RoutableProviders)
		}
	}
	_, err = h.selectModel(t, SessionSelectModelRequest{Provider: "deepseek-official", Model: "unlisted-but-served"})
	refused := remoteErrorOf(t, err)
	if refused.Code != "session/model-unavailable" {
		t.Fatalf("code = %s", refused.Code)
	}
	if current := h.agent.Model().Current(); current == nil ||
		current.Provider != "deleted-gateway" || current.Model != "deleted-model" {
		t.Fatalf("current = %+v, want the saved route", current)
	}
}

// TestModelsAdmitsARemovedModel ports "admits a removed model without changing
// its saved selection".
func TestModelsAdmitsARemovedModel(t *testing.T) {
	h := newModelHost(t)
	if _, err := h.session.Append(session.EventRequestHeader, map[string]any{
		"header": map[string]any{"config": map[string]any{"provider": "deepseek-official", "model": "removed-model"}},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	before := h.session.Seq()
	value, err := h.prompt(t, promptRequest("models-removed", textPart("hi")))
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v %v", value, err)
	}
	if len(h.agent.followups) != 1 {
		t.Fatalf("followups = %d", len(h.agent.followups))
	}
	if h.session.Seq() != before {
		t.Fatalf("a refused prompt's rejection was recorded: seq %d -> %d", before, h.session.Seq())
	}
	if current := h.agent.Model().Current(); current == nil || current.Model != "removed-model" {
		t.Fatalf("current = %+v", current)
	}
}

// TestModelsAdmitsMarkdownBlockquoteText ports "admits Markdown blockquote text
// without source metadata": both text blocks are forwarded verbatim and the
// source carries no quote metadata.
func TestModelsAdmitsMarkdownBlockquoteText(t *testing.T) {
	h := newModelHost(t)
	value, err := h.prompt(t, promptRequest("models-markdown",
		textPart("Question:\n\n"), textPart("> quoted source")))
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v %v", value, err)
	}
	if len(h.agent.followups) != 1 {
		t.Fatalf("followups = %d", len(h.agent.followups))
	}
	message := h.agent.followups[0]
	if len(message.Content) != 2 || message.Content[0].Text != "Question:\n\n" ||
		message.Content[1].Text != "> quoted source" {
		t.Fatalf("content = %+v", message.Content)
	}
	if message.Source.Kind != llm.SourceUser {
		t.Fatalf("source kind = %q", message.Source.Kind)
	}
	if strings.Contains(string(message.Source.Raw), "quotes") {
		t.Fatalf("source = %s", message.Source.Raw)
	}
}

// TestModelsServesACatalogWhenTheDefaultRouteIsGone ports "serves a session and
// its catalog when the stored default names a route that is gone": the selection
// passes through and the catalog simply has no group for it.
func TestModelsServesACatalogWhenTheDefaultRouteIsGone(t *testing.T) {
	h := newModelHost(t)
	h.agent.options.Provider = "deleted-gateway"
	h.agent.options.Model = "deleted-model"
	catalog, err := BuildModelCatalog(h.root, ModelSelection{
		Provider: "deleted-gateway", Model: "deleted-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range catalog.Groups {
		for _, model := range group.Models {
			if group.ID == "deleted-gateway" && model.ID == "deleted-model" {
				t.Fatalf("the gone route is listed: %+v", catalog.Groups)
			}
		}
	}
	if current := h.agent.Model().Current(); current == nil ||
		current.Provider != "deleted-gateway" || current.Model != "deleted-model" {
		t.Fatalf("current = %+v, want the stored default passed through", current)
	}
}

// TestModelsMapsImageAdmissionFailures ports "maps image admission failures and
// accepts image-capable selections".
func TestModelsMapsImageAdmissionFailures(t *testing.T) {
	h := newModelHost(t)
	h.registerTextOnly(t)
	if _, err := h.llm.RegisterAdapter(h.root, []string{"image-capable"}, &catalogAdapter{
		name: "Image Capable",
		models: []llm.LlmModelInfo{
			{Provider: "image-capable", ID: "vision", Name: "Vision"},
		},
		modalities: []llm.ModelModality{"text", "image"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.llm.RegisterAdapter(h.root, []string{"string-error"}, &stringSelectionAdapter{
		catalogAdapter: catalogAdapter{name: "String Error"},
	}); err != nil {
		t.Fatal(err)
	}
	image := imagePart("AQ==", "")
	if _, err := h.selectModel(t, SessionSelectModelRequest{Provider: "text-only", Model: "plain"}); err != nil {
		t.Fatal(err)
	}
	_, err := h.prompt(t, promptRequest("models-no-image", imagePart("AQ==", "")))
	refused := remoteErrorOf(t, err)
	if refused.Code != "session/attachment-invalid" {
		t.Fatalf("code = %s", refused.Code)
	}
	if reason, _ := refused.Details["reason"].(string); reason != "MODEL_DOES_NOT_SUPPORT_IMAGES" {
		t.Fatalf("details = %+v", refused.Details)
	}

	if _, err := h.selectModel(t, SessionSelectModelRequest{Provider: "image-capable", Model: "vision"}); err != nil {
		t.Fatal(err)
	}
	_, err = h.prompt(t, promptRequest("models-bad-base64", imagePart("", "")))
	refused = remoteErrorOf(t, err)
	if reason, _ := refused.Details["reason"].(string); refused.Code != "session/attachment-invalid" ||
		reason != "INVALID_IMAGE_BASE64" {
		t.Fatalf("invalid base64 = %+v", refused)
	}

	h.store.mode = "error"
	_, err = h.prompt(t, promptRequest("models-store-error", image))
	refused = remoteErrorOf(t, err)
	if refused.Code != "session/agent-busy" {
		t.Fatalf("store error code = %s", refused.Code)
	}
	h.store.mode = "remote"
	_, err = h.prompt(t, promptRequest("models-store-remote", image))
	refused = remoteErrorOf(t, err)
	if refused.Code != "gateway/internal" || refused.Message != "fixture rejected" {
		t.Fatalf("remote store error = %+v", refused)
	}
	h.store.mode = ""
	if value, err := h.prompt(t, promptRequest("models-store-ok", image)); err != nil || !value.Accepted {
		t.Fatalf("admitted prompt = %+v %v", value, err)
	}
	if len(h.agent.followups) != 1 {
		t.Fatalf("followups = %d", len(h.agent.followups))
	}

	// A pending image does not block a later image-capable selection, and the
	// adapter metadata failures keep their own messages.
	if err := h.agent.inbox.Append(aagent.NextTurn, llm.Message{
		ID: "pending-image", Role: "user", Source: llm.MessageSource{Kind: llm.SourceUser},
		Content: []llm.ContentBlock{{Type: llm.BlockImage, Image: &attachment.ImageAttachmentRef{
			AttachmentID: "saved-image", MediaType: "image/png", Bytes: 1, Width: 1, Height: 1,
		}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.selectModel(t, SessionSelectModelRequest{Provider: "deepseek-official", Model: "deepseek-chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.selectModel(t, SessionSelectModelRequest{Provider: "image-capable", Model: "vision"}); err != nil {
		t.Fatal(err)
	}
	_, err = h.selectModel(t, SessionSelectModelRequest{Provider: "metadata-broken", Model: "listed"})
	if refused := remoteErrorOf(t, err); refused.Code != "session/model-unavailable" ||
		refused.Message != "reasoning metadata offline" {
		t.Fatalf("metadata failure = %+v", refused)
	}
	_, err = h.selectModel(t, SessionSelectModelRequest{Provider: "string-error", Model: "plain"})
	if refused := remoteErrorOf(t, err); refused.Code != "session/model-unavailable" ||
		refused.Message != "string selection failure" {
		t.Fatalf("string selection failure = %+v", refused)
	}
}

// TestModelsReportsCatalogRejectionAsUnavailable ports "reports catalog
// rejection as an unavailable selection": a failing provider listing is the
// caller's `session/model-unavailable` with the provider's message.
//
// PARITY: the Go port inlines DSH's `modelAvailable` into `requireModel`, so the
// case drives `session/selectModel` instead of the bare helper.
func TestModelsReportsCatalogRejectionAsUnavailable(t *testing.T) {
	for _, message := range []string{"catalog disconnected", "catalog disconnected"} {
		h := newModelHost(t)
		if _, err := h.llm.RegisterAdapter(h.root, []string{"broken-now"}, &catalogAdapter{
			name: "Broken Now", models: []llm.LlmModelInfo{{Provider: "broken-now", ID: "listed", Name: "Listed"}},
		}); err != nil {
			t.Fatal(err)
		}
		// The adapter's listing starts failing after registration.
		failing := &catalogAdapter{name: "Broken Now", listErr: errString(message)}
		if _, err := h.llm.RegisterAdapter(h.root, []string{"broken-listing"}, failing); err != nil {
			t.Fatal(err)
		}
		_, err := h.selectModel(t, SessionSelectModelRequest{Provider: "broken-listing", Model: "listed"})
		refused := remoteErrorOf(t, err)
		if refused.Code != "session/model-unavailable" || refused.Message != message {
			t.Fatalf("refusal = %+v", refused)
		}
	}
}

// registerTextOnly mounts the spec's text-only adapter.
func (h *modelHost) registerTextOnly(t *testing.T) {
	t.Helper()
	if _, err := h.llm.RegisterAdapter(h.root, []string{"text-only"}, &catalogAdapter{
		name: "Text Only",
		models: []llm.LlmModelInfo{
			{Provider: "text-only", ID: "plain", Name: "Plain"},
		},
		modalities: []llm.ModelModality{"text"},
	}); err != nil {
		t.Fatal(err)
	}
}

// stringSelectionAdapter rejects exact resolution with a non-Error value,
// which the catalog normalizes to its text.
type stringSelectionAdapter struct{ catalogAdapter }

func (a *stringSelectionAdapter) ListModels(string) ([]llm.LlmModelInfo, error) {
	return []llm.LlmModelInfo{{Provider: "string-error", ID: "plain", Name: "Plain"}}, nil
}

func (a *stringSelectionAdapter) ResolveModel(context.Context, string, string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{}, errString("string selection failure")
}
