// Port of DSH packages/experimental/client-ui-cot-translation/tests/
// activation.host.spec.ts over the real Host transport (internal/gatewaytest):
// the real session controller, JSONL persistence, translator and this
// controller, called through the `cotTranslation/*` Remote endpoints.

package cottranslation

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	fileupload "github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/translator"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// seamPlugin provides one service the composition needs as a stand-in.
type seamPlugin struct {
	name    string
	provide func(ctx cordis.Context) error
}

func (p seamPlugin) Name() string                                      { return p.name }
func (p seamPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.provide(ctx) }

// readOnlyQuery serves real stored-Session reads; full-text search is unexpected.
type readOnlyQuery struct{}

func (readOnlyQuery) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, errors.New("Unexpected full-text Session search")
}

func (readOnlyQuery) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, errors.New("Unexpected full-text event search")
}

// noAttachments is the attachment store stand-in; translation never stores images.
type noAttachments struct{ attachment.Unsupported }

func (noAttachments) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{MaxImageBytes: 4 << 20, MaxImagesPerMessage: 10, MaxMessageImageBytes: 16 << 20,
		MaxImagePixels: 4096 * 4096, MaxImageDimension: 4096, MediaTypes: []attachment.ImageMediaType{"image/png"}}
}

func (noAttachments) ValidateImage(attachment.SaveImageAttachment) error {
	return errors.New("unexpected image validation")
}

func (noAttachments) SaveImages([]attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return nil, errors.New("unexpected image save")
}

func (noAttachments) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return attachment.ImageAttachmentRef{}, errors.New("unexpected image save")
}

func (noAttachments) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, errors.New("unexpected image read")
}

type activationBed struct {
	host     *gatewaytest.Host
	ui       *cordis.Fiber
	id       session.SessionID
	original []session.SessionEvent
	mu       sync.Mutex
	bodies   []string
}

func (b *activationBed) requests() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.bodies...)
}

func (b *activationBed) persistence() sessionpersistence.SessionPersistence {
	persistence, _ := cordis.Get(b.host.Root, sessionpersistence.Key)
	return persistence
}

func activationFixture(t *testing.T, subagent bool) *activationBed {
	t.Helper()
	b := &activationBed{id: "saved-conversation"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		b.bodies = append(b.bodies, string(body))
		b.mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, `[{"translations":[{"text":"Saved translation","to":"zh-Hans"}]}]`)
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	translatorConfig, err := translator.ConfigSchema.Validate(map[string]any{"bingEndpoint": server.URL + "/bing"})
	if err != nil {
		t.Fatal(err)
	}
	b.host = gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sp.Plugin{}},
		gatewaytest.Step{Plugin: &agent.Plugin{}},
		gatewaytest.Step{Plugin: llm.Plugin{}},
		gatewaytest.Step{Plugin: &systemprompt.Plugin{}, Config: map[string]any{"includeHarnessIdentity": false}},
		gatewaytest.Step{Plugin: &tools.Plugin{}},
		gatewaytest.Step{Plugin: toolregistrynative.Plugin{}},
		gatewaytest.Step{Plugin: &agentloop.Plugin{}, Config: map[string]any{"agents": []any{}}},
		gatewaytest.Step{Plugin: &commands.Plugin{}},
		gatewaytest.Step{Plugin: fslocal.Plugin{}},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{"provider": "unused", "model": "unused"}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(&noAttachments{}))
			return err
		}}},
		gatewaytest.Step{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{"root": filepath.Join(root, "sessions"), "compression": "none"}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, readOnlyQuery{})
			if err != nil {
				return err
			}
			return engine.Provide()
		}}},
		gatewaytest.Step{Plugin: fileupload.Plugin{}},
		gatewaytest.Step{Plugin: workspacetest.Plugin{}},
		gatewaytest.Step{Plugin: &sessioncontroller.Plugin{}},
		gatewaytest.Step{Plugin: &translator.Plugin{}, Config: translatorConfig},
	)
	fiber, err := b.host.Root.Plugin(&Plugin{}, map[string]any{})
	if err != nil || fiber.State() != cordis.Active {
		t.Fatal("cotTranslation did not activate", err, fiber.Error())
	}
	b.ui = fiber
	createdAt, depth := int64(1), 0
	meta := &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: root, DelegationDepth: &depth}
	if subagent {
		depth = 1
		meta.Origin, meta.ParentSession = session.OriginSubagent, "parent-conversation"
	}
	header := session.BuildSessionHeader(b.id, meta)
	b.original = []session.SessionEvent{
		{Type: session.EventTurnStart, Seq: 0, Time: 1, Data: sf.NewObject("turn", 1.0)},
		{Type: session.EventTurnEnd, Seq: 1, Time: 2, Data: sf.NewObject("turn", 1.0, "reason", sf.NewObject("kind", "completed"))},
	}
	writer, err := b.persistence().Create(context.Background(), header, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Append(context.Background(), b.original); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	return b
}

func (b *activationBed) stored(t *testing.T) []session.SessionEvent {
	t.Helper()
	handle, err := b.persistence().Open(context.Background(), b.id, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatal(err)
	}
	return read.Events
}

func TestRemoteLimitsWireShape(t *testing.T) {
	b := activationFixture(t, false)
	status, body := b.host.Call(t, "cotTranslation/limits", `{}`)
	want := gatewaytest.Value(`{"maxTextChars":4000,"preferences":{"provider":"bing","targetLanguage":"auto"},"availableProviders":["bing","google"]}`)
	if status != 200 || body != want {
		t.Fatalf("%d %s", status, body)
	}
}

func TestRemoteTranslateRejectsNonStrictRequest(t *testing.T) {
	b := activationFixture(t, false)
	for _, args := range []string{
		`{"request":{"text":"a","targetLanguage":"zh","extra":true}}`,
		`{"request":{"text":"a"}}`,
		`{"request":{"text":"a","targetLanguage":"zh","provider":"other"}}`,
	} {
		_, body := b.host.Call(t, "cotTranslation/translate", args)
		if strings.Contains(body, `"ok":true`) {
			t.Fatalf("%s accepted: %s", args, body)
		}
	}
	if len(b.requests()) != 0 {
		t.Fatal("dispatched")
	}
	_, body := b.host.Call(t, "cotTranslation/translate", `{"request":{"text":"Stateless","targetLanguage":"zh"}}`)
	if body != gatewaytest.Value(`"Saved translation"`) {
		t.Fatal(body)
	}
}

func TestSharesNormalGUIActivationAndLeavesResumedAgentOwned(t *testing.T) {
	b := activationFixture(t, false)
	agents, _ := cordis.Get(b.host.Root, agent.Key)
	var startups []string
	if _, err := agent.OnCreated(b.host.Root, func(_ context.Context, payload agent.CreatedPayload) error {
		startups = append(startups, string(payload.Agent.ID())+":"+string(payload.Source))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	status, body := b.host.Call(t, "cotTranslation/translate", `{"request":{"text":"Original reasoning","targetLanguage":"zh","sessionId":"saved-conversation"}}`)
	if status != 200 || body != gatewaytest.Value(`"Saved translation"`) {
		t.Fatalf("%d %s", status, body)
	}
	if got := b.requests(); len(got) != 1 || got[0] != `["Original reasoning"]` {
		t.Fatal(got)
	}
	if len(startups) != 1 || startups[0] != "saved-conversation:resume" {
		t.Fatal(startups)
	}
	owner, ok := agents.Get(b.id)
	if !ok || owner == nil {
		t.Fatal("resumed Agent is not live")
	}
	controller, _ := cordis.Get(b.host.Root, Key)
	if controller == nil {
		t.Fatal("cotTranslation is not provided")
	}
	// Disabling translation leaves the GUI-owned Agent in place.
	if err := b.ui.Dispose(); err != nil {
		t.Fatal(err)
	}
	if again, _ := agents.Get(b.id); again != owner {
		t.Fatal("Agent was withdrawn with translation")
	}
	events := b.stored(t)
	if len(events) < len(b.original) {
		t.Fatal("stored events truncated")
	}
	turns, kinds := 0, []string{}
	for _, event := range events {
		if event.Type == session.EventTurnStart {
			turns++
		}
		if strings.HasPrefix(event.Type, "plugin:translator/") {
			kinds = append(kinds, event.Type)
		}
	}
	if turns != 1 || len(kinds) != 2 || kinds[0] != string(translator.RecordRequest) || kinds[1] != string(translator.RecordResult) {
		t.Fatal(turns, kinds)
	}
}

func TestKeepsUncachedInactiveSubagentUnchangedWhenActivationRefuses(t *testing.T) {
	b := activationFixture(t, true)
	agents, _ := cordis.Get(b.host.Root, agent.Key)
	sessions, _ := cordis.Get(b.host.Root, session.Key)
	_, body := b.host.Call(t, "cotTranslation/translate", `{"request":{"text":"Original child reasoning","targetLanguage":"zh","sessionId":"saved-conversation"}}`)
	if !strings.Contains(body, `"code":"cotTranslation/failed","message":"Translation failed","details":{}`) {
		t.Fatal(body)
	}
	if len(b.requests()) != 0 {
		t.Fatal("dispatched")
	}
	if _, ok := agents.Get(b.id); ok {
		t.Fatal("Agent resumed")
	}
	if _, ok := sessions.Get(b.id); ok {
		t.Fatal("Session activated")
	}
	if events := b.stored(t); len(events) != len(b.original) {
		t.Fatal("stored events changed")
	}
}
