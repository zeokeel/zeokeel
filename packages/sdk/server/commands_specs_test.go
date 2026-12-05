// Port of DSH packages/sdk/server/tests/commands.spec.ts: `session/query`
// routes Desktop text to the native command registry, settles its logged
// lifecycle before the response, and keeps every unclaimed input on the
// ordinary prompt path.
//
// Each test names the DSH case it translates. The spec's `vi.spyOn` calls on
// live internals are replaced by the Go-only test seams documented in
// PARITY.md (`commandExecuteHook`, `sessionCreateHook`).

package sdkserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// commandBench is DSH's `setup(registry, peer)`: the shared dependencies, the
// production loop, the optional command registry, the scripted model, and a
// recording transport.
type commandBench struct {
	t         *testing.T
	ctx       cordis.Context
	server    *Server
	transport *recordingTransport
	adapter   *agentlooptestkit.MockAdapter
	commands  *commands.CommandRuntime
	workspace string
	loopFiber *cordis.Fiber
}

// commandMount activates one plugin and reports a failed activation.
func commandMount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
	return fiber
}

// newCommandBench boots DSH's `setup`: mountAgentLoopTestDependencies, the
// loop, the optional CommandRuntime, and one scripted model route.
func newCommandBench(t *testing.T, registry bool, entries ...agentlooptestkit.ScriptEntry) *commandBench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	bench := &commandBench{t: t, ctx: root, workspace: t.TempDir()}
	bench.loopFiber = commandMount(t, root, &agentloop.Plugin{}, map[string]any{"agents": []any{}})
	if registry {
		commandMount(t, root, &commands.Plugin{}, nil)
		runtime, ok := cordis.Get(root, commands.Key)
		if !ok || runtime == nil {
			t.Fatal("the commands service is missing")
		}
		bench.commands = runtime
	}
	bench.adapter = agentlooptestkit.NewMockAdapter(entries...)
	bench.registerAdapter([]string{"mock"})
	bench.transport = newRecordingTransport()
	server, err := NewServer(root, bench.transport, Options{})
	if err != nil {
		t.Fatal(err)
	}
	bench.server = server
	t.Cleanup(func() { _ = server.Shutdown() })
	return bench
}

// registerAdapter routes one provider list to the scripted model.
func (b *commandBench) registerAdapter(providers []string) {
	b.t.Helper()
	b.registerAdapterFor(providers, b.adapter)
}

// registerAdapterFor routes one provider list to a specific adapter.
func (b *commandBench) registerAdapterFor(providers []string, adapter llm.LlmAdapter) {
	b.t.Helper()
	runtime, ok := cordis.Get(b.ctx, llm.Key)
	if !ok || runtime == nil {
		b.t.Fatal("the llm service is missing")
	}
	if _, err := runtime.RegisterAdapter(b.ctx, providers, adapter); err != nil {
		b.t.Fatal(err)
	}
}

// initialize runs `server.initialize({cwd, provider: 'mock', model: 'mock'})`.
func (b *commandBench) initialize(t *testing.T) {
	t.Helper()
	if _, err := b.server.Initialize(protocol.InitializeParams{
		CWD: b.workspace, Provider: "mock", Model: "mock",
	}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
}

// register installs one command definition on the registry.
func (b *commandBench) register(definition commands.CommandDefinition) {
	b.t.Helper()
	if b.commands == nil {
		b.t.Fatal("the commands service is missing")
	}
	if _, err := b.commands.Register(b.ctx, definition); err != nil {
		b.t.Fatalf("register %s: %v", definition.Name, err)
	}
}

// agentOf resolves the live Agent driving one SDK Session.
func (b *commandBench) agentOf(t *testing.T, sessionID string) coreagent.Agent {
	t.Helper()
	registry, ok := cordis.Get(b.ctx, coreagent.Key)
	if !ok || registry == nil {
		t.Fatal("the agents service is missing")
	}
	agent, live := registry.Get(session.SessionID(sessionID))
	if !live {
		t.Fatalf("no live agent for %q", sessionID)
	}
	return agent
}

// liveAgent resolves one live Agent without failing the test when it is gone.
func (b *commandBench) liveAgent(t *testing.T, sessionID string) (coreagent.Agent, bool) {
	t.Helper()
	registry, ok := cordis.Get(b.ctx, coreagent.Key)
	if !ok || registry == nil {
		t.Fatal("the agents service is missing")
	}
	return registry.Get(session.SessionID(sessionID))
}

// liveAgents lists the live agents.
func (b *commandBench) liveAgents(t *testing.T) []coreagent.Agent {
	t.Helper()
	registry, ok := cordis.Get(b.ctx, coreagent.Key)
	if !ok || registry == nil {
		t.Fatal("the agents service is missing")
	}
	return registry.List()
}

// query runs one `session/query` through the wire endpoint.
func (b *commandBench) query(t *testing.T, params string) (protocol.SessionQueryResult, error) {
	t.Helper()
	result, err := b.server.HandleRequest(protocol.MethodSessionQuery, json.RawMessage(params))
	if err != nil {
		return protocol.SessionQueryResult{}, err
	}
	return result.(protocol.SessionQueryResult), nil
}

// queryText runs one text-only `session/query` through the typed API.
func (b *commandBench) queryText(t *testing.T, sessionID, text string) (protocol.SessionQueryResult, error) {
	t.Helper()
	return b.server.Query(protocol.SessionQueryParams{
		SessionID:     session.SessionID(sessionID),
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock(text))},
	})
}

// invocationRecorder captures every handler invocation in order.
type invocationRecorder struct {
	mu    sync.Mutex
	calls []commands.CommandInvocation
}

func (r *invocationRecorder) record(invocation commands.CommandInvocation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, invocation)
}

// count reports the number of recorded invocations.
func (r *invocationRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

// at returns one recorded invocation.
func (r *invocationRecorder) at(index int) commands.CommandInvocation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[index]
}

// recordingHandler wraps a handler with the invocation record.
func recordingHandler(recorder *invocationRecorder,
	handler func(commands.CommandInvocation) (commands.CommandResult, error)) func(commands.CommandInvocation) (commands.CommandResult, error) {
	return func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
		recorder.record(invocation)
		return handler(invocation)
	}
}

// succeedWith is a handler returning a fixed result.
func succeedWith(result commands.CommandResult) func(commands.CommandInvocation) (commands.CommandResult, error) {
	return func(commands.CommandInvocation) (commands.CommandResult, error) { return result, nil }
}

// commandEvent is one decoded `command/run` or `command/done` event.
type commandEvent struct {
	Type string
	Run  *commands.CommandRunData
	Done *commands.CommandDoneData
}

// lifecycleOf decodes every command lifecycle event of one Session.
func (b *commandBench) lifecycleOf(t *testing.T, sessionID string) []commandEvent {
	t.Helper()
	agent, live := b.liveAgent(t, sessionID)
	if !live {
		return nil
	}
	var out []commandEvent
	for _, event := range agent.Session().Events() {
		switch event.Type {
		case commands.EventCommandRun:
			data, err := session.DecodeData[commands.CommandRunData](event)
			if err != nil {
				t.Fatalf("decode command/run: %v", err)
			}
			out = append(out, commandEvent{Type: event.Type, Run: &data})
		case commands.EventCommandDone:
			data, err := session.DecodeData[commands.CommandDoneData](event)
			if err != nil {
				t.Fatalf("decode command/done: %v", err)
			}
			out = append(out, commandEvent{Type: event.Type, Done: &data})
		}
	}
	return out
}

// eventTypesOf reports the Session event types in order.
func (b *commandBench) eventTypesOf(t *testing.T, sessionID string) []string {
	t.Helper()
	agent, live := b.liveAgent(t, sessionID)
	if !live {
		return nil
	}
	var out []string
	for _, event := range agent.Session().Events() {
		out = append(out, event.Type)
	}
	return out
}

// textOf is a pointer helper for result text assertions.
func textOf(value string) *string { return &value }

// scriptedAttachments is DSH's `{ saveImages }` stub: it records every batch
// and returns the given references.
type scriptedAttachments struct {
	attachment.Unsupported
	mu      sync.Mutex
	batches [][]attachment.SaveImageAttachment
	refs    []attachment.ImageAttachmentRef
	// block, when non-nil, holds SaveImages until it is closed (DSH's
	// `entered` / `release` pair).
	entered chan struct{}
	release chan struct{}
	// fail, when non-nil, is returned by SaveImages.
	fail error
}

// ImageLimits implements attachment.AttachmentStore.
func (*scriptedAttachments) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{MaxImagesPerMessage: 8}
}

// ValidateImage implements attachment.AttachmentStore.
func (*scriptedAttachments) ValidateImage(attachment.SaveImageAttachment) error { return nil }

// SaveImages implements attachment.AttachmentStore.
func (s *scriptedAttachments) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	if s.entered != nil {
		s.entered <- struct{}{}
	}
	if s.release != nil {
		<-s.release
	}
	s.mu.Lock()
	s.batches = append(s.batches, inputs)
	refs := s.refs
	failure := s.fail
	s.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if refs != nil {
		return refs, nil
	}
	out := make([]attachment.ImageAttachmentRef, len(inputs))
	for index, input := range inputs {
		out[index] = attachment.ImageAttachmentRef{
			AttachmentID: attachment.AttachmentID(fmt.Sprintf("sha256:%d", index)),
			MediaType:    input.MediaType, Bytes: len(input.Data), Width: 1, Height: 1, Name: input.Name,
		}
	}
	return out, nil
}

// SaveImage implements attachment.AttachmentStore.
func (s *scriptedAttachments) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	refs, err := s.SaveImages([]attachment.SaveImageAttachment{input})
	if err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	return refs[0], nil
}

// ReadImage implements attachment.AttachmentStore.
func (*scriptedAttachments) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, nil
}

// batchCount reports the number of recorded SaveImages calls.
func (s *scriptedAttachments) batchCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.batches)
}

// batch returns one recorded batch.
func (s *scriptedAttachments) batch(index int) []attachment.SaveImageAttachment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.batches[index]
}

// provideAttachments installs an attachment store for the composition.
func (b *commandBench) provideAttachments(store attachment.AttachmentStore) {
	b.t.Helper()
	if _, err := cordis.Provide(b.ctx, attachment.Key, store); err != nil {
		b.t.Fatal(err)
	}
}

// TestQueryAcceptsLeadingWhitespaceThroughTheWireEndpoint is DSH's `accepts
// leading whitespace through the query wire endpoint` (three separators).
func TestQueryAcceptsLeadingWhitespaceThroughTheWireEndpoint(t *testing.T) {
	for _, prefix := range []string{" ", "\t\n", "\u3000"} {
		t.Run(fmt.Sprintf("%q", prefix), func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
				Description: "Fixture command",
				Handler:     recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			encoded, err := json.Marshal(prefix + "/compact")
			if err != nil {
				t.Fatal(err)
			}
			result, err := bench.query(t, fmt.Sprintf(
				`{"sessionId":"query-space","contentBlocks":[{"type":"text","text":%s}]}`, encoded))
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
				result.Execution.Result.Kind != commands.KindSuccess {
				t.Fatalf("result = %+v", result)
			}
			if recorder.count() != 1 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			if raw := recorder.at(0).RawInput; raw != "" {
				t.Fatalf("rawInput = %q", raw)
			}
		})
	}
}

// TestQueryReturnsTheLoggedNativeResultWithoutAModelTurn is DSH's `returns the
// logged native %s without a model turn` (success and error).
func TestQueryReturnsTheLoggedNativeResultWithoutAModelTurn(t *testing.T) {
	for _, kind := range []string{commands.KindSuccess, commands.KindError} {
		t.Run(kind, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
				Description: "Fixture command",
				Handler: recordingHandler(recorder, func(commands.CommandInvocation) (commands.CommandResult, error) {
					return commands.CommandResult{Kind: kind, Text: textOf("native outcome")}, nil
				}),
			})
			result, err := bench.queryText(t, "commands", "/compact")
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			agent := bench.agentOf(t, "commands")
			if recorder.count() != 1 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			invocation := recorder.at(0)
			if invocation.Agent.ID() != agent.ID() {
				t.Fatalf("invocation agent = %q, want %q", invocation.Agent.ID(), agent.ID())
			}
			if invocation.RawInput != "" || len(invocation.Attachments) != 0 {
				t.Fatalf("invocation = %+v", invocation)
			}
			if result.Kind != protocol.QueryKindCommand || result.Execution == nil {
				t.Fatalf("result = %+v", result)
			}
			if result.Execution.Result.Kind != kind || result.Execution.Result.Text == nil ||
				*result.Execution.Result.Text != "native outcome" {
				t.Fatalf("execution result = %+v", result.Execution.Result)
			}
			events := bench.lifecycleOf(t, "commands")
			if len(events) != 2 || events[0].Type != commands.EventCommandRun || events[1].Type != commands.EventCommandDone {
				t.Fatalf("events = %+v", events)
			}
			run := events[0].Run
			if run.CommandID != result.Execution.CommandID || run.Name != "compact" ||
				run.Args == nil || *run.Args != "" || run.Source.Kind != "user" {
				t.Fatalf("command/run = %+v", run)
			}
			done := events[1].Done
			if done.CommandID != result.Execution.CommandID || done.Kind != kind ||
				done.Text == nil || *done.Text != "native outcome" {
				t.Fatalf("command/done = %+v", done)
			}
			if requests := bench.adapter.Requests(); len(requests) != 0 {
				t.Fatalf("model requests = %d", len(requests))
			}
		})
	}
}

// TestQueryRejectsMalformedContentBeforeCreatingASession is DSH's `rejects
// malformed content before creating a Session`.
func TestQueryRejectsMalformedContentBeforeCreatingASession(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	// DSH's `image` fixture: { type: 'image', data: 'AQ==', mimeType: 'image/png' }.
	const image = `{"type":"image","data":"AQ==","mimeType":"image/png"}`
	cases := []string{
		`{"sessionId":"invalid-content"}`,
		`{"sessionId":"invalid-content","contentBlocks":null}`,
		`{"sessionId":"invalid-content","contentBlocks":{}}`,
		`{"sessionId":"invalid-content","contentBlocks":"image"}`,
		`{"sessionId":"invalid-content","contentBlocks":[]}`,
		`{"sessionId":"invalid-content","contentBlocks":[null]}`,
		`{"sessionId":"invalid-content","contentBlocks":[1]}`,
		`{"sessionId":"invalid-content","contentBlocks":[[]]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":1}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"text"}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"text","text":1}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"text","text":"go","extra":true}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"text","text":""}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"text","text":"  "},{"type":"text","text":"\n"}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"image","mimeType":"image/png"}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"image","attachment":null}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"image","attachment":[]}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"image","attachment":"missing"}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"image","data":1,"mimeType":"image/png"}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"image","data":"AQ=="}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[{"type":"image","data":"AQ==","mimeType":"image/svg+xml"}]}`,
		`{"sessionId":"invalid-content","contentBlocks":[` + strings.Replace(image, `"mimeType":"image/png"`, `"mimeType":"image/png","name":null`, 1) + `]}`,
		`{"sessionId":"invalid-content","contentBlocks":[` + strings.Replace(image, `"mimeType":"image/png"`, `"mimeType":"image/png","attachment":{"attachmentId":"other-session"}`, 1) + `]}`,
	}
	for index, params := range cases {
		if _, err := bench.query(t, params); err == nil {
			t.Fatalf("case %d (%s) was accepted", index, params)
		}
		if live := bench.liveAgents(t); len(live) != 0 {
			t.Fatalf("case %d created agents: %d", index, len(live))
		}
	}
}

// TestQueryLeavesCommandAttachmentSupportToTheNativeRegistry is DSH's `leaves
// command attachment support to the native registry for %s` (four raster
// types).
func TestQueryLeavesCommandAttachmentSupportToTheNativeRegistry(t *testing.T) {
	for _, mimeType := range []string{"image/png", "image/jpeg", "image/webp", "image/gif"} {
		t.Run(mimeType, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
				Description: "Fixture command",
				Handler:     recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			name := ""
			if mimeType != "image/png" {
				name = `,"name":"example"`
			}
			result, err := bench.query(t, fmt.Sprintf(
				`{"sessionId":"refused-image","contentBlocks":[{"type":"text","text":"/compact"},`+
					`{"type":"image","data":"AQ==","mimeType":%q%s}]}`, mimeType, name))
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
				result.Execution.Result.Kind != commands.KindError || result.Execution.Result.Text == nil ||
				*result.Execution.Result.Text != "/compact does not accept attachments" {
				t.Fatalf("result = %+v", result)
			}
			if recorder.count() != 0 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			events := bench.lifecycleOf(t, "refused-image")
			if len(events) != 2 || events[0].Type != commands.EventCommandRun ||
				events[1].Type != commands.EventCommandDone {
				t.Fatalf("events = %+v", events)
			}
		})
	}
}

// TestQueryAdmitsNamedImagesThroughTheNativeCommandExecutor is DSH's `admits
// named images through the native command executor in %s order`.
func TestQueryAdmitsNamedImagesThroughTheNativeCommandExecutor(t *testing.T) {
	for _, order := range []string{"image-first", "text-first"} {
		t.Run(order, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			ref := attachment.ImageAttachmentRef{
				AttachmentID: attachment.AttachmentID("image"), MediaType: attachment.MediaPNG,
				Bytes: 1, Width: 1, Height: 1, Name: textOf("diagram.png"),
			}
			store := &scriptedAttachments{refs: []attachment.ImageAttachmentRef{ref}}
			bench.provideAttachments(store)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "plan", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPlan),
				Description: "Plan", Input: &commands.CommandInputDescriptor{Hint: "Task", Attachments: true},
				Handler: recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			attachments := `{"type":"image","data":"AQ==","mimeType":"image/png","name":"diagram.png"}`
			text := `{"type":"text","text":"/plan inspect"}`
			blocks := attachments + "," + text
			if order == "text-first" {
				blocks = text + "," + attachments
			}
			result, err := bench.query(t, fmt.Sprintf(
				`{"sessionId":"images","contentBlocks":[%s]}`, blocks))
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
				result.Execution.Result.Kind != commands.KindSuccess {
				t.Fatalf("result = %+v", result)
			}
			if store.batchCount() != 1 {
				t.Fatalf("SaveImages calls = %d", store.batchCount())
			}
			saved := store.batch(0)
			if len(saved) != 1 || string(saved[0].Data) != "\x01" ||
				saved[0].MediaType != attachment.MediaPNG || saved[0].Name == nil ||
				*saved[0].Name != "diagram.png" {
				t.Fatalf("saved = %+v", saved)
			}
			if recorder.count() != 1 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			invocation := recorder.at(0)
			if invocation.RawInput != " inspect" {
				t.Fatalf("rawInput = %q", invocation.RawInput)
			}
			if len(invocation.Attachments) != 1 || invocation.Attachments[0].Type != llm.BlockImage ||
				invocation.Attachments[0].Image == nil ||
				invocation.Attachments[0].Image.AttachmentID != ref.AttachmentID {
				t.Fatalf("attachments = %+v", invocation.Attachments)
			}
		})
	}
}

// TestQueryRejectsRecognizedCommandWithUnsupportedContent is DSH's `rejects a
// recognized command with unsupported content %j without executing or falling
// back` (five extra shapes).
func TestQueryRejectsRecognizedCommandWithUnsupportedContent(t *testing.T) {
	cases := []struct {
		name  string
		extra string
	}{
		{"text paragraph", `{"type":"text","text":"another command paragraph"}`},
		{"empty text", `{"type":"text","text":""}`},
		{"stored image", `{"type":"image","attachment":{"attachmentId":"stored-image","mediaType":"image/png","bytes":1,"width":1,"height":1}}`},
		{"stored file", `{"type":"file","attachment":{"attachmentId":"stored-file","name":"notes.txt","bytes":1}}`},
		{"reasoning", `{"type":"reasoning","text":"earlier reasoning"}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			store := &scriptedAttachments{}
			bench.provideAttachments(store)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "plan", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPlan),
				Description: "Plan", Input: &commands.CommandInputDescriptor{Hint: "Task", Attachments: true},
				Handler: recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			_, err := bench.query(t, fmt.Sprintf(
				`{"sessionId":"refused-content","contentBlocks":[`+
					`{"type":"image","data":"AQ==","mimeType":"image/png"},`+
					`{"type":"text","text":"/plan off"},%s]}`, testCase.extra))
			if err == nil || err.Error() != ErrCommandAttachmentShape.Error() {
				t.Fatalf("query error = %v", err)
			}
			if recorder.count() != 0 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			if store.batchCount() != 0 {
				t.Fatalf("SaveImages calls = %d", store.batchCount())
			}
			// DSH compares the whole snapshot, which is empty because its Agent
			// creation records no Session event of its own; the Go registry
			// records `model/selection` up front, so compare the command
			// lifecycle only (no run, no done, no execution).
			if events := bench.lifecycleOf(t, "refused-content"); len(events) != 0 {
				t.Fatalf("command events = %+v", events)
			}
		})
	}
}

// TestQueryCancelsCommandWhoseImageAdmissionOverlapsShutdown is DSH's `cancels a
// command whose image admission overlaps shutdown before invoking its handler`.
func TestQueryCancelsCommandWhoseImageAdmissionOverlapsShutdown(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	store := &scriptedAttachments{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
		refs: []attachment.ImageAttachmentRef{{
			AttachmentID: attachment.AttachmentID("image"), MediaType: attachment.MediaPNG,
			Bytes: 1, Width: 1, Height: 1,
		}},
	}
	bench.provideAttachments(store)
	recorder := &invocationRecorder{}
	bench.register(commands.CommandDefinition{
		Name: "plan", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPlan),
		Description: "Plan", Input: &commands.CommandInputDescriptor{Hint: "Task", Attachments: true},
		Handler: recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
	})
	type queryOutcome struct {
		result protocol.SessionQueryResult
		err    error
	}
	queries := make(chan queryOutcome, 1)
	go func() {
		result, err := bench.server.Query(protocol.SessionQueryParams{
			SessionID: "image-shutdown",
			ContentBlocks: []protocol.SdkPromptContentBlock{
				protocol.NewPromptContentBlock(llm.TextBlock("/plan inspect")),
				protocol.NewPromptContentBlockImage(protocol.NewEncodedImageBlock("AQ==", protocol.MimePNG)),
			},
		})
		queries <- queryOutcome{result: result, err: err}
	}()
	<-store.entered
	shutdown := make(chan error, 1)
	go func() { shutdown <- bench.server.Shutdown() }()
	waitForShutdownStart(t, bench.server)
	close(store.release)
	outcome := <-queries
	if outcome.err == nil || !strings.Contains(outcome.err.Error(), "shutting down") {
		t.Fatalf("query error = %v", outcome.err)
	}
	if err := <-shutdown; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if recorder.count() != 0 {
		t.Fatalf("handler calls = %d", recorder.count())
	}
	if live := bench.liveAgents(t); len(live) != 0 {
		t.Fatalf("live agents = %d", len(live))
	}
}

// waitForShutdownStart blocks until the server has begun shutting down, which
// is DSH's synchronous `AbortController.abort()` inside `shutdown()`.
func waitForShutdownStart(t *testing.T, server *Server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !server.isShuttingDown() {
		if time.Now().After(deadline) {
			t.Fatal("server never began shutting down")
		}
		time.Sleep(time.Millisecond)
	}
}

// initializeWith runs `server.initialize({cwd, provider, model})`.
func (b *commandBench) initializeWith(t *testing.T, provider, model string) {
	t.Helper()
	if _, err := b.server.Initialize(protocol.InitializeParams{
		CWD: b.workspace, Provider: provider, Model: model,
	}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
}

// TestQueryAcceptsEnglishAndChineseAliasesAndDeliversLifecycleBeforeResolution
// is DSH's `accepts the %s English and Chinese aliases and delivers their
// lifecycle before resolution` (compact, permission, plan, goal).
func TestQueryAcceptsEnglishAndChineseAliasesAndDeliversLifecycleBeforeResolution(t *testing.T) {
	cases := []struct{ name, definitionID, line, alias string }{
		{"compact", "@deepseek-ai/dsh-command-compact", "/compact", "/压缩"},
		{"permission", "@deepseek-ai/dsh-permission-presets", "/permission read-only", "/权限 read-only"},
		{"plan", "@deepseek-ai/dsh-plan-mode", "/plan", "/计划"},
		{"goal", "@deepseek-ai/dsh-command-goal", "/goal", "/目标"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: testCase.name, DefinitionID: commands.CommandDefinitionId(testCase.definitionID),
				Description: "Fixture command",
				Handler:     recordingHandler(recorder, succeedWith(commands.Success("native outcome"))),
			})
			const sessionID = "alias-command"
			result, err := bench.queryText(t, sessionID, testCase.line)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
				result.Execution.Result.Kind != commands.KindSuccess ||
				result.Execution.Result.Text == nil || *result.Execution.Result.Text != "native outcome" {
				t.Fatalf("result = %+v", result)
			}
			if recorder.count() != 1 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			// The DSH case snapshots the notifications received at the moment
			// `session/query` resolves; the recording transport is written
			// synchronously by the Session listener, so the frames present after
			// the call returned are exactly that set.
			before := len(bench.transport.Notifications(protocol.NotificationSessionEvent))
			aliasResult, err := bench.queryText(t, sessionID, testCase.alias)
			if err != nil {
				t.Fatalf("alias query: %v", err)
			}
			if recorder.count() != 2 {
				t.Fatalf("handler calls after alias = %d", recorder.count())
			}
			commandID := recorder.at(1).CommandID
			if aliasResult.Kind != protocol.QueryKindCommand || aliasResult.Execution == nil ||
				aliasResult.Execution.CommandID != commandID ||
				aliasResult.Execution.Result.Text == nil || *aliasResult.Execution.Result.Text != "native outcome" {
				t.Fatalf("alias result = %+v", aliasResult)
			}
			frames := bench.transport.Notifications(protocol.NotificationSessionEvent)[before:]
			if len(frames) != 2 {
				t.Fatalf("session.event frames at resolution = %d", len(frames))
			}
			var run protocol.SessionEventNotification
			if err := json.Unmarshal(frames[0], &run); err != nil {
				t.Fatal(err)
			}
			var done protocol.SessionEventNotification
			if err := json.Unmarshal(frames[1], &done); err != nil {
				t.Fatal(err)
			}
			runData, err := session.DecodeData[commands.CommandRunData](run.Event)
			if err != nil {
				t.Fatal(err)
			}
			doneData, err := session.DecodeData[commands.CommandDoneData](done.Event)
			if err != nil {
				t.Fatal(err)
			}
			if run.Event.Type != commands.EventCommandRun || run.SessionID != sessionID {
				t.Fatalf("first frame = %+v", run)
			}
			if runData.CommandID != commandID || runData.Name != testCase.name {
				t.Fatalf("command/run = %+v", runData)
			}
			if done.Event.Type != commands.EventCommandDone || doneData.CommandID != commandID ||
				doneData.Kind != commands.KindSuccess {
				t.Fatalf("command/done = %+v", doneData)
			}
			events := bench.lifecycleOf(t, sessionID)
			if len(events) != 4 || events[0].Type != commands.EventCommandRun ||
				events[1].Type != commands.EventCommandDone || events[2].Type != commands.EventCommandRun ||
				events[3].Type != commands.EventCommandDone {
				t.Fatalf("events = %+v", events)
			}
		})
	}
}

// TestQueryDispatchesRenamedDefinitionThroughRegisteredNameAndAliases is DSH's
// `dispatches the renamed %s definition through its registered name and
// aliases`.
func TestQueryDispatchesRenamedDefinitionThroughRegisteredNameAndAliases(t *testing.T) {
	cases := []struct{ name, id, alias, args string }{
		{"compact", "@deepseek-ai/dsh-command-compact", "压缩", ""},
		{"permission", "@deepseek-ai/dsh-permission-presets", "权限", " read-only"},
		{"plan", "@deepseek-ai/dsh-plan-mode", "计划", " task"},
		{"goal", "@deepseek-ai/dsh-command-goal", "目标", " task"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			registered := "renamed-" + testCase.name
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: registered, DefinitionID: commands.CommandDefinitionId(testCase.id),
				Description: "Renamed builtin",
				Handler:     recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			for _, token := range []string{testCase.name, testCase.alias, registered} {
				result, err := bench.queryText(t, "renamed", "/"+token+testCase.args)
				if err != nil {
					t.Fatalf("query /%s: %v", token, err)
				}
				if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
					result.Execution.Result.Kind != commands.KindSuccess {
					t.Fatalf("query /%s result = %+v", token, result)
				}
			}
			if recorder.count() != 3 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			for index := 0; index < 3; index++ {
				if raw := recorder.at(index).RawInput; raw != testCase.args {
					t.Fatalf("rawInput[%d] = %q", index, raw)
				}
			}
			events := bench.lifecycleOf(t, "renamed")
			if len(events) != 6 {
				t.Fatalf("events = %+v", events)
			}
			for index, event := range events {
				switch {
				case index%2 == 0 && event.Type == commands.EventCommandRun && event.Run != nil:
					if event.Run.Name != registered {
						t.Fatalf("run name = %q", event.Run.Name)
					}
				case index%2 == 1 && event.Type == commands.EventCommandDone && event.Done != nil:
				default:
					t.Fatalf("unexpected event %d = %+v", index, event)
				}
			}
		})
	}
}

// TestQueryKeepsUnrelatedDefinitionOutsideNativeDispatch is DSH's `keeps an
// unrelated definition named %s outside native SDK dispatch`.
func TestQueryKeepsUnrelatedDefinitionOutsideNativeDispatch(t *testing.T) {
	cases := []struct{ name, args string }{
		{"compact", ""}, {"permission", " read-only"}, {"plan", " task"}, {"goal", " task"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.registerAdapter([]string{"query-model"})
			bench.initializeWith(t, "query-model", "model")
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: testCase.name, DefinitionID: commands.CommandDefinitionId("example/" + testCase.name),
				Description: "Unrelated command",
				Handler:     recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			line := "/" + testCase.name + testCase.args
			result, err := bench.queryText(t, "unrelated", line)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindPrompt {
				t.Fatalf("result = %+v", result)
			}
			if err := bench.server.Wait(protocol.SessionWaitParams{SessionID: "unrelated"}); err != nil {
				t.Fatalf("wait: %v", err)
			}
			if recorder.count() != 0 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			requests := bench.adapter.Requests()
			if len(requests) != 1 {
				t.Fatalf("model requests = %d", len(requests))
			}
			if !messagesContainText(requests[0].Messages, llm.RoleUser, line) {
				t.Fatalf("model request lacks %q", line)
			}
			if events := bench.lifecycleOf(t, "unrelated"); len(events) != 0 {
				t.Fatalf("command events = %+v", events)
			}
		})
	}
}

// messagesContainText reports whether one message of role carries exactly text.
func messagesContainText(messages []llm.Message, role string, text string) bool {
	for _, message := range messages {
		if string(message.Role) != role {
			continue
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockText && block.Text == text {
				return true
			}
		}
	}
	return false
}

// TestQueryKeepsRenamedPermissionCommandWithoutAPresetAsOrdinaryInput is DSH's
// `keeps a renamed permission command without a preset as ordinary input`.
func TestQueryKeepsRenamedPermissionCommandWithoutAPresetAsOrdinaryInput(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.registerAdapter([]string{"query-model"})
	bench.initializeWith(t, "query-model", "model")
	recorder := &invocationRecorder{}
	bench.register(commands.CommandDefinition{
		Name: "access", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPermission),
		Description: "Permission",
		Handler:     recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
	})
	result, err := bench.queryText(t, "empty-preset", "/access")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if result.Kind != protocol.QueryKindPrompt {
		t.Fatalf("result = %+v", result)
	}
	if err := bench.server.Wait(protocol.SessionWaitParams{SessionID: "empty-preset"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if recorder.count() != 0 {
		t.Fatalf("handler calls = %d", recorder.count())
	}
	requests := bench.adapter.Requests()
	if len(requests) != 1 || !messagesContainText(requests[0].Messages, llm.RoleUser, "/access") {
		t.Fatalf("model requests = %d", len(requests))
	}
	if events := bench.lifecycleOf(t, "empty-preset"); len(events) != 0 {
		t.Fatalf("command events = %+v", events)
	}
}

// TestQueryReportsExecutionUnavailableAfterCatalogResolution is DSH's `reports
// an execution unavailable after catalog resolution`.
func TestQueryReportsExecutionUnavailableAfterCatalogResolution(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	bench.register(commands.CommandDefinition{
		Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
		Description: "Fixture command",
		Handler:     succeedWith(commands.SuccessSilent()),
	})
	// Go-only seam for `vi.spyOn(ctx.commands, 'execute')`.
	bench.server.commandExecuteHook = func(context.Context, coreagent.Agent, string, []commands.CommandSubmitAttachment) (*commands.CommandExecution, error) {
		return nil, nil
	}
	_, err := bench.queryText(t, "commands", "/compact")
	if err == nil || !strings.Contains(err.Error(), "selected command is unavailable") {
		t.Fatalf("query error = %v", err)
	}
}

// TestQueryPassesExplicitPermissionInputToTheNativeHandler is DSH's `passes
// explicit permission input to the native handler`.
func TestQueryPassesExplicitPermissionInputToTheNativeHandler(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	recorder := &invocationRecorder{}
	bench.register(commands.CommandDefinition{
		Name: "permission", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPermission),
		Description: "Fixture permission", Input: &commands.CommandInputDescriptor{Hint: "Preset"},
		Handler: recordingHandler(recorder, func(commands.CommandInvocation) (commands.CommandResult, error) {
			return commands.Failure("native preset refusal"), nil
		}),
	})
	result, err := bench.queryText(t, "permission", "/permission  deployment-preset")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if recorder.count() != 1 {
		t.Fatalf("handler calls = %d", recorder.count())
	}
	if raw := recorder.at(0).RawInput; raw != "  deployment-preset" {
		t.Fatalf("rawInput = %q", raw)
	}
	if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
		result.Execution.Result.Kind != commands.KindError || result.Execution.Result.Text == nil ||
		*result.Execution.Result.Text != "native preset refusal" {
		t.Fatalf("result = %+v", result)
	}
	events := bench.lifecycleOf(t, "permission")
	if len(events) != 2 || events[0].Type != commands.EventCommandRun ||
		events[1].Type != commands.EventCommandDone {
		t.Fatalf("events = %+v", events)
	}
}

// TestQueryDelegatesPlanWithoutReconstructingModelInput is DSH's `delegates %s
// without reconstructing model input`.
func TestQueryDelegatesPlanWithoutReconstructingModelInput(t *testing.T) {
	for _, line := range []string{"/plan", "/plan off", "/plan  explain the change"} {
		t.Run(line, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "plan", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPlan),
				Description: "Plan", Input: &commands.CommandInputDescriptor{Hint: "[off|message]"},
				Handler: recordingHandler(recorder, succeedWith(commands.Success("native plan result"))),
			})
			result, err := bench.queryText(t, "plan", line)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
				result.Execution.Result.Text == nil || *result.Execution.Result.Text != "native plan result" {
				t.Fatalf("result = %+v", result)
			}
			if recorder.count() != 1 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			if raw, want := recorder.at(0).RawInput, line[len("/plan"):]; raw != want {
				t.Fatalf("rawInput = %q, want %q", raw, want)
			}
			events := bench.lifecycleOf(t, "plan")
			if len(events) != 2 || events[0].Type != commands.EventCommandRun ||
				events[1].Type != commands.EventCommandDone {
				t.Fatalf("events = %+v", events)
			}
		})
	}
}

// TestQueryExecutesUnicodeSeparatedInputThroughItsNativeHandler is DSH's
// `executes Unicode-separated input %j through its native handler`.
func TestQueryExecutesUnicodeSeparatedInputThroughItsNativeHandler(t *testing.T) {
	cases := []struct{ line, name, definitionID, rawInput string }{
		{"/plan\u3000Inspect\u3000the\nchange", "plan", "@deepseek-ai/dsh-plan-mode", " Inspect\u3000the\nchange"},
		{"/计划\u00a0\t设计\u00a0方案", "plan", "@deepseek-ai/dsh-plan-mode", " \t设计\u00a0方案"},
		{"/goal\u2003Finish\u3000the task", "goal", "@deepseek-ai/dsh-command-goal", " Finish\u3000the task"},
		{"/目标\u3000\u00a0完成任务", "goal", "@deepseek-ai/dsh-command-goal", " \u00a0完成任务"},
		{"/permission\u00a0read-only", "permission", "@deepseek-ai/dsh-permission-presets", " read-only"},
		{"/权限\u202f\tread-only", "permission", "@deepseek-ai/dsh-permission-presets", " \tread-only"},
	}
	for _, testCase := range cases {
		t.Run(testCase.line, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: testCase.name, DefinitionID: commands.CommandDefinitionId(testCase.definitionID),
				Description: "Fixture command", Input: &commands.CommandInputDescriptor{Hint: "Input"},
				Handler: recordingHandler(recorder, succeedWith(commands.Success("native outcome"))),
			})
			result, err := bench.queryText(t, "unicode-command", testCase.line)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
				result.Execution.Result.Text == nil || *result.Execution.Result.Text != "native outcome" {
				t.Fatalf("result = %+v", result)
			}
			if recorder.count() != 1 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			if raw := recorder.at(0).RawInput; raw != testCase.rawInput {
				t.Fatalf("rawInput = %q, want %q", raw, testCase.rawInput)
			}
			events := bench.lifecycleOf(t, "unicode-command")
			if len(events) != 2 || events[0].Type != commands.EventCommandRun ||
				events[1].Type != commands.EventCommandDone {
				t.Fatalf("events = %+v", events)
			}
			if events[0].Run.Name != testCase.name || events[0].Run.Args == nil ||
				*events[0].Run.Args != testCase.rawInput {
				t.Fatalf("command/run = %+v", events[0].Run)
			}
			if events[1].Done.Kind != commands.KindSuccess || events[1].Done.Text == nil ||
				*events[1].Done.Text != "native outcome" {
				t.Fatalf("command/done = %+v", events[1].Done)
			}
		})
	}
}

// TestQueryPassesArgumentsUnchangedAndPropagatesHandlerFailures is DSH's `passes
// arguments unchanged and propagates handler failures`.
func TestQueryPassesArgumentsUnchangedAndPropagatesHandlerFailures(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	bench.register(commands.CommandDefinition{
		Name: "plan", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPlan),
		Description: "Plan",
		Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
			return commands.CommandResult{}, fmt.Errorf("handler saw:%s", invocation.RawInput)
		},
	})
	_, err := bench.queryText(t, "commands", "/plan  extra")
	if err == nil || !strings.Contains(err.Error(), "handler saw:  extra") {
		t.Fatalf("query error = %v", err)
	}
	events := bench.lifecycleOf(t, "commands")
	if len(events) == 0 || events[len(events)-1].Type != commands.EventCommandDone {
		t.Fatalf("events = %+v", events)
	}
}

// TestQueryRejectsADisposedAgentRetainedByTheSDKHandle is DSH's `rejects a
// disposed Agent retained by the SDK handle`.
func TestQueryRejectsADisposedAgentRetainedByTheSDKHandle(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	bench.register(commands.CommandDefinition{
		Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
		Description: "Fixture command",
		Handler:     succeedWith(commands.SuccessSilent()),
	})
	if _, err := bench.queryText(t, "commands", "/compact"); err != nil {
		t.Fatalf("query: %v", err)
	}
	// DSH's `h.loop.dispose()`: disposing the loop disposes its Agents, while
	// the SDK handle keeps the record.
	if err := bench.loopFiber.Dispose(); err != nil {
		t.Fatalf("dispose loop: %v", err)
	}
	_, err := bench.queryText(t, "commands", "/compact")
	if err == nil || !strings.Contains(err.Error(), "disposed outside the server") {
		t.Fatalf("query error = %v", err)
	}
}

// TestQueryCancelsAnInFlightCommandOnShutdownAndRejectsLaterAdmission is DSH's
// `cancels an in-flight command on shutdown and rejects later admission`.
func TestQueryCancelsAnInFlightCommandOnShutdownAndRejectsLaterAdmission(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	entered := make(chan struct{}, 1)
	var cancelled atomic.Int32
	bench.register(commands.CommandDefinition{
		Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
		Description: "Fixture command",
		Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
			entered <- struct{}{}
			<-invocation.Signal.Done()
			cancelled.Add(1)
			return commands.CommandResult{}, errors.New("fixture command aborted")
		},
	})
	queries := make(chan error, 1)
	go func() {
		_, err := bench.queryText(t, "commands", "/compact")
		queries <- err
	}()
	<-entered
	if _, err := bench.server.GetWorkingDirectory(protocol.SessionWorkingDirectoryParams{SessionID: "commands"}); err != nil {
		t.Fatalf("getWorkingDirectory: %v", err)
	}
	if err := bench.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := <-queries; err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("query error = %v", err)
	}
	if cancelled.Load() != 1 {
		t.Fatalf("handler cancellations = %d", cancelled.Load())
	}
	if live := bench.liveAgents(t); len(live) != 0 {
		t.Fatalf("live agents = %d", len(live))
	}
	if _, err := bench.queryText(t, "commands", "/compact"); err == nil ||
		!strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("later query error = %v", err)
	}
}

// TestQueryDoesNotExecuteWhileSessionIsBeingCreatedAtShutdown is DSH's `does not
// execute %s while its Session is being created at shutdown` (command and
// prompt).
func TestQueryDoesNotExecuteWhileSessionIsBeingCreatedAtShutdown(t *testing.T) {
	for _, entry := range []string{"command", "prompt"} {
		t.Run(entry, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.initialize(t)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
				Description: "Fixture command",
				Handler:     recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			created := make(chan struct{})
			release := make(chan struct{})
			// Go-only seam for the `vi.spyOn(ctx.agents, 'create')` wrapper.
			bench.server.sessionCreateHook = func(string) {
				close(created)
				<-release
			}
			line := "/compact"
			if entry == "prompt" {
				line = "ordinary input"
			}
			queries := make(chan error, 1)
			go func() {
				_, err := bench.queryText(t, "commands", line)
				queries <- err
			}()
			<-created
			shutdown := make(chan error, 1)
			go func() { shutdown <- bench.server.Shutdown() }()
			waitForShutdownStart(t, bench.server)
			close(release)
			if err := <-queries; err == nil || !strings.Contains(err.Error(), "shutting down") {
				t.Fatalf("query error = %v", err)
			}
			if err := <-shutdown; err != nil {
				t.Fatalf("shutdown: %v", err)
			}
			if recorder.count() != 0 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			if live := bench.liveAgents(t); len(live) != 0 {
				t.Fatalf("live agents = %d", len(live))
			}
		})
	}
}

// TestQueryRejectsInvalidQueryFields is the `SDK query dispatch` case `rejects
// invalid query fields %j`.
func TestQueryRejectsInvalidQueryFields(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	const message = "session/query requires a non-empty sessionId and contentBlocks, with an optional timeZone"
	cases := []string{
		`null`,
		`{}`,
		`{"sessionId":"","contentBlocks":[{"type":"text","text":"go"}]}`,
		`{"sessionId":"q","text":"go"}`,
		`{"sessionId":"q","contentBlocks":[{"type":"text","text":"go"}],"delivery":"queue"}`,
		`{"sessionId":"q","contentBlocks":[{"type":"text","text":"go"}],"permission":"full"}`,
		`{"sessionId":"q","contentBlocks":[{"type":"text","text":"go"}],"attachments":[]}`,
	}
	for _, params := range cases {
		if _, err := bench.query(t, params); err == nil || err.Error() != message {
			t.Fatalf("query %s error = %v", params, err)
		}
	}
	if _, err := bench.server.HandleRequest(protocol.MethodSessionQuery, nil); err == nil {
		t.Fatal("session/query without params was accepted")
	}
	if live := bench.liveAgents(t); len(live) != 0 {
		t.Fatalf("live agents = %d", len(live))
	}
}

// TestQueryPreservesTextWithoutARegistryAndRequiresALiveServer is DSH's
// `preserves %s without a command registry and requires a live initialized
// server`.
func TestQueryPreservesTextWithoutARegistryAndRequiresALiveServer(t *testing.T) {
	for _, text := range []string{"/compact", "/permission read-only"} {
		t.Run(text, func(t *testing.T) {
			bench := newCommandBench(t, false)
			if _, err := bench.queryText(t, "q", text); err == nil ||
				!strings.Contains(err.Error(), "not initialized") {
				t.Fatalf("uninitialized query error = %v", err)
			}
			bench.registerAdapter([]string{"query-model"})
			bench.initializeWith(t, "query-model", "model")
			result, err := bench.queryText(t, "q", text)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindPrompt {
				t.Fatalf("result = %+v", result)
			}
			if err := bench.server.Wait(protocol.SessionWaitParams{SessionID: "q"}); err != nil {
				t.Fatalf("wait: %v", err)
			}
			if requests := bench.adapter.Requests(); len(requests) != 1 {
				t.Fatalf("model requests = %d", len(requests))
			}
			if err := bench.server.Shutdown(); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
			if _, err := bench.queryText(t, "q", text); err == nil ||
				!strings.Contains(err.Error(), "shutting down") {
				t.Fatalf("post-shutdown query error = %v", err)
			}
		})
	}
}

// TestQueryReturnsTheNativeCommandResultWithoutCreatingAPrompt is DSH's
// `returns the native command result without creating a prompt`.
func TestQueryReturnsTheNativeCommandResultWithoutCreatingAPrompt(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	bench.register(commands.CommandDefinition{
		Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
		Description: "Fixture command",
		Handler:     succeedWith(commands.Failure("native refusal")),
	})
	result, err := bench.queryText(t, "q", " \n/compact\t ")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if result.Kind != protocol.QueryKindCommand || result.Execution == nil ||
		result.Execution.Result.Kind != commands.KindError || result.Execution.Result.Text == nil ||
		*result.Execution.Result.Text != "native refusal" {
		t.Fatalf("result = %+v", result)
	}
	events := bench.lifecycleOf(t, "q")
	if len(events) != 2 || events[0].Type != commands.EventCommandRun ||
		events[1].Type != commands.EventCommandDone {
		t.Fatalf("events = %+v", events)
	}
	if requests := bench.adapter.Requests(); len(requests) != 0 {
		t.Fatalf("model requests = %d", len(requests))
	}
}

// TestQueryPreservesUnclaimedQueryText is DSH's `preserves unclaimed query text
// %j`.
func TestQueryPreservesUnclaimedQueryText(t *testing.T) {
	for _, text := range []string{"ordinary text", "/unknown", " \n/compact extra\t "} {
		t.Run(text, func(t *testing.T) {
			bench := newCommandBench(t, true)
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
				Description: "Fixture command",
				Handler: recordingHandler(recorder, func(commands.CommandInvocation) (commands.CommandResult, error) {
					return commands.CommandResult{}, errors.New("Must not execute a command")
				}),
			})
			bench.registerAdapter([]string{"query-model"})
			bench.initializeWith(t, "query-model", "model")
			result, err := bench.queryText(t, "q", text)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindPrompt {
				t.Fatalf("result = %+v", result)
			}
			if err := bench.server.Wait(protocol.SessionWaitParams{SessionID: "q"}); err != nil {
				t.Fatalf("wait: %v", err)
			}
			if requests := bench.adapter.Requests(); len(requests) != 1 ||
				!messagesContainText(requests[0].Messages, llm.RoleUser, text) {
				t.Fatalf("model requests = %d", len(requests))
			}
			if recorder.count() != 0 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			if events := bench.lifecycleOf(t, "q"); len(events) != 0 {
				t.Fatalf("command events = %+v", events)
			}
		})
	}
}

// TestQueryQueuesOrdinaryMixedBlocksInTheirOriginalOrder is DSH's `queues
// ordinary mixed blocks in their original order`.
func TestQueryQueuesOrdinaryMixedBlocksInTheirOriginalOrder(t *testing.T) {
	bench := newCommandBench(t, true)
	bench.initialize(t)
	bench.register(commands.CommandDefinition{
		Name: "compact", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinCompact),
		Description: "Fixture command",
		Handler:     succeedWith(commands.SuccessSilent()),
	})
	if _, err := bench.queryText(t, "commands", "/compact"); err != nil {
		t.Fatalf("command query: %v", err)
	}
	storedFirst := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("first"), MediaType: attachment.MediaPNG,
		Bytes: 1, Width: 1, Height: 1,
	}
	storedSecond := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("second"), MediaType: attachment.MediaPNG,
		Bytes: 1, Width: 1, Height: 1,
	}
	store := &scriptedAttachments{refs: []attachment.ImageAttachmentRef{storedFirst, storedSecond}}
	bench.provideAttachments(store)
	blocks := []string{
		`{"type":"text","text":"Keep the original ordering."}`,
		`{"type":"image","data":"AQ==","mimeType":"image/png"}`,
		`{"type":"text","text":"/compact"}`,
		`{"type":"image","attachment":{"attachmentId":"first","mediaType":"image/png","bytes":1,"width":1,"height":1}}`,
		`{"type":"image","data":"Ag==","mimeType":"image/png"}`,
		`{"type":"file","attachment":{"attachmentId":"saved-file","name":"notes.txt","bytes":1}}`,
		`{"type":"reasoning","text":"existing content"}`,
	}
	result, err := bench.query(t, `{"sessionId":"commands","contentBlocks":[`+strings.Join(blocks, ",")+`]}`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if result.Kind != protocol.QueryKindPrompt {
		t.Fatalf("result = %+v", result)
	}
	if store.batchCount() != 1 {
		t.Fatalf("SaveImages calls = %d", store.batchCount())
	}
	saved := store.batch(0)
	if len(saved) != 2 || string(saved[0].Data) != "\x01" || string(saved[1].Data) != "\x02" ||
		saved[0].MediaType != attachment.MediaPNG || saved[1].MediaType != attachment.MediaPNG {
		t.Fatalf("saved = %+v", saved)
	}
	// DSH asserts the queued input, i.e. the durable content before the model
	// request projection; the projection renders a file block to a text handle,
	// so read the session log once the turn admitted the message. The scripted
	// model has no entry, so the turn itself fails after admission.
	_ = bench.server.Wait(protocol.SessionWaitParams{SessionID: "commands"})
	content := durableUserContentContaining(t, bench, "commands", "Keep the original ordering.")
	want := []string{llm.BlockText, llm.BlockImage, llm.BlockText, llm.BlockImage, llm.BlockImage, llm.BlockFile, llm.BlockReasoning}
	if len(content) != len(want) {
		t.Fatalf("admitted content = %+v", content)
	}
	for index, block := range content {
		if string(block.Type) != want[index] {
			t.Fatalf("block %d type = %q, want %q (%+v)", index, block.Type, want[index], content)
		}
	}
	if content[1].Image == nil || content[1].Image.AttachmentID != storedFirst.AttachmentID ||
		content[4].Image == nil || content[4].Image.AttachmentID != storedSecond.AttachmentID {
		t.Fatalf("image order = %+v %+v", content[1].Image, content[4].Image)
	}
	if content[3].Image == nil || content[3].Image.AttachmentID != "first" {
		t.Fatalf("durable reference lost: %+v", content[3].Image)
	}
	events := bench.lifecycleOf(t, "commands")
	if len(events) != 2 || events[0].Type != commands.EventCommandRun ||
		events[1].Type != commands.EventCommandDone {
		t.Fatalf("command events = %+v", events)
	}
}

// durableUserContentContaining returns the durable content of the Session's
// user message holding text.
func durableUserContentContaining(t *testing.T, bench *commandBench, sessionID, text string) []llm.ContentBlock {
	t.Helper()
	agent := bench.agentOf(t, sessionID)
	for _, event := range agent.Session().Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatalf("decode user/message: %v", err)
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockText && block.Text == text {
				return message.Content
			}
		}
	}
	t.Fatalf("no durable user message containing %q", text)
	return nil
}

// TestQueryPreservesExistingPromptBehaviorForUnimplementedInput is DSH's
// `preserves existing prompt behavior for unimplemented input %s`.
func TestQueryPreservesExistingPromptBehaviorForUnimplementedInput(t *testing.T) {
	for _, text := range []string{"/feedback inspect", "/model", "/file", "/export", "/permission", " \n/权限\t "} {
		t.Run(text, func(t *testing.T) {
			bench := newCommandBench(t, true)
			bench.registerAdapter([]string{"query-model"})
			bench.initializeWith(t, "query-model", "model")
			recorder := &invocationRecorder{}
			bench.register(commands.CommandDefinition{
				Name: "feedback", Description: "Feedback", Input: &commands.CommandInputDescriptor{Hint: "Task"},
				Handler: recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			bench.register(commands.CommandDefinition{
				Name: "permission", DefinitionID: commands.BuiltinDefinitionID(commands.BuiltinPermission),
				Description: "Permission", Input: &commands.CommandInputDescriptor{Hint: "Preset"},
				Handler: recordingHandler(recorder, succeedWith(commands.SuccessSilent())),
			})
			result, err := bench.queryText(t, "q", text)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if result.Kind != protocol.QueryKindPrompt {
				t.Fatalf("result = %+v", result)
			}
			if err := bench.server.Wait(protocol.SessionWaitParams{SessionID: "q"}); err != nil {
				t.Fatalf("wait: %v", err)
			}
			if recorder.count() != 0 {
				t.Fatalf("handler calls = %d", recorder.count())
			}
			requests := bench.adapter.Requests()
			if len(requests) != 1 || !messagesContainText(requests[0].Messages, llm.RoleUser, text) {
				t.Fatalf("model requests = %d", len(requests))
			}
			if events := bench.lifecycleOf(t, "q"); len(events) != 0 {
				t.Fatalf("command events = %+v", events)
			}
		})
	}
}
