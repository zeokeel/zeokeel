// Go-only test glue for the M2 end-to-end journey (HANDOFF.md §3 阶段 1.8).
//
// There is no DSH package behind this directory: it composes the REAL host —
// the real transport (internal/gatewaytest), core/session,
// session-persistence-jsonl, core/agent-loop, core/tools, the native tool
// root, the real `bash` tool (tool-bash-persistent over the real PTY),
// sandbox-local (bwrap/Landlock), sandbox-policy, user-approval and
// permission-presets — and drives it from outside through the same Remote
// methods a browser uses. Only the model is scripted: `scriptedAdapter`
// replaces the provider so the journey runs with no network and no API key
// (DSH decision D13).

package m2journey

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	bashsandbox "github.com/zeokeel/zeokeel/packages/shell/bash-sandbox"
	toolbashpersistent "github.com/zeokeel/zeokeel/packages/shell/tool-bash-persistent"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	terminalbash "github.com/zeokeel/zeokeel/packages/terminal/terminal-bash"
)

// --- scripted model adapter ------------------------------------------------

// scriptStep decides one model call's chunks. The journey reads the request so
// the script stays correct no matter how many bookkeeping calls the loop makes.
type scriptStep func(options *llm.GenerateOptions) []llm.StreamChunk

// scriptedAdapter is a fake LlmAdapter: each call consumes the next step and
// every request is recorded. A missing step resolves to a final text answer,
// so an unexpected extra call cannot hang the journey.
type scriptedAdapter struct {
	mu       sync.Mutex
	steps    []scriptStep
	fallback string
	requests []*llm.GenerateOptions
}

// Stream implements llm.LlmAdapter.
func (a *scriptedAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	var step scriptStep
	if len(a.steps) > 0 {
		step, a.steps = a.steps[0], a.steps[1:]
	}
	fallback := a.fallback
	a.mu.Unlock()
	chunks := textChunks(fallback)
	if step != nil {
		chunks = step(options)
	}
	return llm.ChunksOf(chunks...)
}

// Calls returns how many model calls the loop made.
func (a *scriptedAdapter) Calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

// Requests returns the recorded model calls.
func (a *scriptedAdapter) Requests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.requests...)
}

// textChunks streams one text block the way a provider does: block start,
// per-rune deltas, block end, usage, finish.
func textChunks(text string) []llm.StreamChunk {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, r := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
	}
	return append(chunks,
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 12, OutputTokens: len([]rune(text))}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	)
}

// toolCallChunks streams one optional text block and one tool call whose
// arguments arrive split over two deltas, then finishes with `tool_calls` —
// the wire shape the loop assembles tool calls from.
func toolCallChunks(callID, name string, args any, text string) []llm.StreamChunk {
	encoded, _ := json.Marshal(args)
	arguments := string(encoded)
	var chunks []llm.StreamChunk
	index := 0
	if text != "" {
		chunks = append(chunks,
			llm.BlockStartChunk(index, llm.BlockText),
			llm.TextDeltaChunk(index, text),
			llm.BlockEndChunk(index, llm.TextBlock(text)),
		)
		index++
	}
	id := llm.ToolCallID(callID)
	split := min(7, len(arguments)/2)
	return append(chunks,
		llm.BlockStartChunk(index, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(index, id, &name, arguments[:split]),
		llm.ToolCallDeltaChunk(index, id, nil, arguments[split:]),
		llm.BlockEndChunk(index, llm.ToolCallBlock(id, name, arguments)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 12, OutputTokens: 9}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	)
}

// toolResultTexts returns the text of every tool-result message in the
// request, oldest first. Tool results are `tool`-sourced messages carrying
// text blocks (DSH `MessageSource` kind `tool`).
func toolResultTexts(options *llm.GenerateOptions) []string {
	var texts []string
	for _, message := range options.Messages {
		if message.Source.Kind != llm.SourceTool {
			continue
		}
		var text strings.Builder
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				text.WriteString(block.Text)
			}
		}
		texts = append(texts, text.String())
	}
	return texts
}

// --- composition ----------------------------------------------------------

// journeyHost is one composed M2 host plus the services the test inspects.
type journeyHost struct {
	*Host
	home        string
	workspace   string
	compression string
	sessions    *session.SessionStore
	projections *sp.SessionProjectionRegistry
	agents      *coreagent.AgentRegistry
	llm         *llm.LlmRuntime
	tools       *tools.ToolsService
	approval    *userapproval.ApprovalService
	presets     *permissionpresets.PermissionPresetService
	policy      *sandboxpolicy.SandboxPolicyService
	// observer is the second backend view used for Stat.
	observer sessionpersistence.SessionPersistence
}

// Host aliases the transport harness so the journey reads naturally.
type Host = gatewaytest.Host

// options are the knobs the scripted and live journey variants share.
type options struct {
	// adapter is the scripted model; ignored when register is set.
	adapter llm.LlmAdapter
	// provider and model name the route the loop asks for.
	provider string
	model    string
	// register mounts model provider plugins instead of the fake adapter.
	register func(t *testing.T, h *journeyHost)
	// extra steps are mounted last (real provider plugins for the live run).
	extra []gatewaytest.Step
	// mode is the sandbox mode the composition starts from.
	mode string
	// compression is the JSONL artifact encoding: "zstd" is DSH's shipped
	// default, "none" keeps the artifact readable in a failing run.
	compression string
}

// scratch creates a real disk scratch directory bwrap can bind. /tmp is a
// tmpfs with a very small quota on this host and bwrap replaces it outright,
// so t.TempDir() (GOTMPDIR) is the only safe base.
func scratch(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if dir == "/tmp" || len(dir) > 5 && dir[:5] == "/tmp/" {
		t.Skipf("scratch dir %q is under /tmp, which the sandbox replaces", dir)
	}
	return dir
}

// journeyRoots picks the two directories the journey writes into. With
// ZEOKEEL_M2_HOME set (tools/e2e/dsh-reads-zeokeel-session.sh) the journey keeps
// its home across processes so the published DSH binary can open it; otherwise
// every run is self-contained under t.TempDir().
func journeyRoots(t *testing.T) (home, workspace string) {
	t.Helper()
	if root := os.Getenv("ZEOKEEL_M2_HOME"); root != "" {
		home = filepath.Join(root, "home")
		workspace = filepath.Join(root, "workspace")
		for _, dir := range []string{home, workspace} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return home, workspace
	}
	return scratch(t), scratch(t)
}

// composeJourney mounts the whole M2 composition and returns it.
func composeJourney(t *testing.T, opts options) *journeyHost {
	t.Helper()
	if _, err := os.Stat(terminalbash.DEFAULT_BASH_SHELL); err != nil {
		t.Skipf("the persistent bash tool needs %s: %v", terminalbash.DEFAULT_BASH_SHELL, err)
	}
	home, workspace := journeyRoots(t)
	compressionOrNone := opts.compression
	if compressionOrNone == "" {
		compressionOrNone = "none"
	}

	h := &journeyHost{home: home, workspace: workspace, compression: compressionOrNone}
	steps := []gatewaytest.Step{
		{Plugin: session.Plugin{}, Config: nil},
		{Plugin: sp.Plugin{}, Config: nil},
		{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{
			"root":        home + "/sessions",
			"compression": compressionOrNone,
		}},
		{Plugin: &coreagent.Plugin{}, Config: nil},
		{Plugin: llm.Plugin{}, Config: nil},
		{Plugin: &systemprompt.Plugin{}, Config: nil},
		{Plugin: &tools.Plugin{}, Config: nil},
		{Plugin: toolregistrynative.Plugin{}, Config: nil},
		{Plugin: subprocesslocal.Plugin{}, Config: nil},
		{Plugin: fslocal.Plugin{}, Config: nil},
		// The real confining providers: bwrap/Landlock behind `ctx.sandbox`,
		// the per-session mode behind `ctx.sandboxPolicy`, and the sandboxing
		// bash executor behind `ctx.shell` (permission-presets requires it).
		{Plugin: &sandboxlocal.Plugin{}, Config: map[string]any{}},
		{Plugin: &sandboxpolicy.Plugin{}, Config: map[string]any{
			"mode": opts.mode, "workspaceRoot": workspace,
		}},
		{Plugin: &bashsandbox.Plugin{}, Config: map[string]any{}},
		{Plugin: &workingdirectory.Plugin{}, Config: map[string]any{"defaultDirectory": workspace}},
		// The real `bash` tool over the real PTY: terminal-bash spawns the
		// shell confined by ctx.sandbox at the Session's mode.
		{Plugin: &terminal.Plugin{}, Config: nil},
		{Plugin: &terminalbash.Plugin{}, Config: map[string]any{
			"pollIntervalMs": 10, "exactProbeAfterMs": 20,
			"idleSilenceMs": 3000, "handoffGraceMs": 100,
			"scrollbackLines": 20000, "timeoutMs": 20000, "disposeGraceMs": 500,
		}},
		{Plugin: &toolbashpersistent.Plugin{}, Config: map[string]any{"timeoutMs": 30000}},
		// The approval plane: the service the tools pipeline asks and the
		// preset table that owns the sandbox/approval knobs.
		{Plugin: &userapproval.Plugin{}, Config: map[string]any{"policy": "ask"}},
		{Plugin: &permissionpresets.Plugin{}, Config: map[string]any{"presets": presetTable()}},
		{Plugin: &commands.Plugin{}, Config: nil},
		{Plugin: &sessiontitle.Plugin{}, Config: map[string]any{
			"fallbackMaxWords": 8, "fallbackMaxBytes": 64, "maxTitleBytes": 200,
		}},
		{Plugin: remoteaccess.Plugin{}, Config: nil},
		{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": opts.provider, "model": opts.model,
		}},
		{Plugin: &agentloop.Plugin{}, Config: map[string]any{"agents": []any{}}},
		{Plugin: provideAttachmentStore{}, Config: nil},
		{Plugin: provideSessionQuery{}, Config: nil},
		{Plugin: fileupload.Plugin{}, Config: nil},
		{Plugin: workspacetest.Plugin{}, Config: nil},
		{Plugin: &sessioncontroller.Plugin{}, Config: nil},
	}
	steps = append(steps, opts.extra...)
	h.Host = gatewaytest.Compose(t, steps...)
	ctx := h.Host.Root
	get(t, ctx, session.Key, &h.sessions)
	get(t, ctx, sp.Key, &h.projections)
	get(t, ctx, coreagent.Key, &h.agents)
	get(t, ctx, llm.Key, &h.llm)
	get(t, ctx, tools.Key, &h.tools)
	get(t, ctx, userapproval.Key, &h.approval)
	get(t, ctx, permissionpresets.Key, &h.presets)
	get(t, ctx, sandboxpolicy.Key, &h.policy)
	if opts.register != nil {
		opts.register(t, h)
		return h
	}
	if opts.adapter != nil {
		if _, err := h.llm.RegisterAdapter(ctx, []string{opts.provider}, opts.adapter); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// get fetches one service into out.
func get[T any](t *testing.T, ctx cordis.Context, key cordis.ServiceKey[T], out *T) {
	t.Helper()
	value, ok := cordis.Get(ctx, key)
	if !ok {
		t.Fatalf("service %q is not available", key.Name())
	}
	*out = value
}

// persistenceRoot is the JSONL root the composition was given.
func (h *journeyHost) persistenceRoot() string { return h.home + "/sessions" }

// openStored reopens one Session through a FRESH persistence instance rooted at
// the same directory: the durable artifact read by a process that shares no
// memory with the writer.
func (h *journeyHost) openStored(t *testing.T, id session.SessionID) (session.SessionHeader, []session.SessionEvent) {
	t.Helper()
	backend, err := sessionpersistencejsonl.NewJsonlSessionPersistence(
		sessionpersistencejsonl.Config{Root: h.persistenceRoot(), Compression: sessionpersistencejsonl.JsonlCompression(h.compression)},
		sessionpersistencejsonl.NewJsonlBackendTracker("m2-journey-reopen"),
		func(string) {},
	)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := backend.Open(context.Background(), id, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatalf("reopen %s: %v", id, err)
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatalf("replay %s: %v", id, err)
	}
	return handle.Header(), read.Events
}

// presetTable is the base bundle's preset table (HANDOFF §7 D1: verbatim DSH).
func presetTable() map[string]any {
	return map[string]any{
		"read-only": map[string]any{"sandbox": "read-only", "approval": "ask"},
		"workspace-write": map[string]any{
			"sandbox": "workspace-write", "approval": "ask",
			"name":        "workspace-write",
			"description": "Write inside the workspace and permitted temporary directories; wider retries require approval.",
		},
		"danger-full-access": map[string]any{
			"sandbox": "danger-full-access", "approval": "never",
			"name":        "danger-full-access",
			"description": "Full file access without approval prompts.",
		},
	}
}

// provideAttachmentStore is the attachment seam the list projection reads.
type provideAttachmentStore struct{}

func (provideAttachmentStore) Name() string { return "m2-attachments" }

func (provideAttachmentStore) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(unsupportedAttachments{}))
	return err
}

// unsupportedAttachments serves image limits and refuses every store call; the
// journey never attaches a file.
type unsupportedAttachments struct{ attachment.Unsupported }

func (unsupportedAttachments) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{
		MaxImageBytes:        4 << 20,
		MaxImagesPerMessage:  10,
		MaxMessageImageBytes: 16 << 20,
		MaxImagePixels:       4096 * 4096,
		MaxImageDimension:    4096,
		MediaTypes:           []attachment.ImageMediaType{"image/png"},
	}
}

func (unsupportedAttachments) ValidateImage(attachment.SaveImageAttachment) error {
	return errors.New("the journey never attaches an image")
}

func (unsupportedAttachments) SaveImages([]attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return nil, errors.New("the journey never attaches an image")
}

func (unsupportedAttachments) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return attachment.ImageAttachmentRef{}, errors.New("the journey never attaches an image")
}

func (unsupportedAttachments) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("Image attachment not found.", "NOT_FOUND", nil)
}

// provideSessionQuery is the full-text seam; the journey never searches.
type provideSessionQuery struct{}

func (provideSessionQuery) Name() string { return "m2-session-query" }

func (provideSessionQuery) Activate(ctx cordis.Context, _ cordis.Value) error {
	engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearch{})
	if err != nil {
		return err
	}
	return engine.Provide()
}

// stubSearch is the session-query search backend double.
type stubSearch struct{}

func (stubSearch) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, errors.New("stub backend")
}

func (stubSearch) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, errors.New("stub backend")
}

// --- journey driving ------------------------------------------------------

// call posts one unary Remote call and returns its response envelope.
func (h *journeyHost) call(t *testing.T, endpoint, args string) string {
	t.Helper()
	status, body := h.Host.Call(t, endpoint, args)
	if status != 200 {
		t.Fatalf("%s: status %d body %s", endpoint, status, body)
	}
	if !json.Valid([]byte(body)) {
		t.Fatalf("%s: body is not JSON: %s", endpoint, body)
	}
	return body
}

// createSession creates one Session through `session/create` and returns its id.
func (h *journeyHost) createSession(t *testing.T) string {
	t.Helper()
	body := h.call(t, "session/create", `{"request":{"cwd":`+jsonString(h.workspace)+`}}`)
	var created struct {
		Result struct {
			Ok    bool `json:"ok"`
			Value struct {
				SessionID string `json:"sessionId"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatalf("session/create body %s: %v", body, err)
	}
	if !created.Result.Ok || created.Result.Value.SessionID == "" {
		t.Fatalf("session/create did not create a Session: %s", body)
	}
	return created.Result.Value.SessionID
}

// prompt sends one text prompt through `session/prompt`.
func (h *journeyHost) prompt(t *testing.T, sessionID, requestID, text string) {
	t.Helper()
	body := h.call(t, "session/prompt",
		`{"request":{"requestId":`+jsonString(requestID)+`,"sessionId":`+jsonString(sessionID)+
			`,"mode":"queue","content":[{"type":"text","text":`+jsonString(text)+`}]}}`)
	if !strings.Contains(body, `"accepted":true`) {
		t.Fatalf("session/prompt was not accepted: %s", body)
	}
}

// setPreset switches the Session's permission preset through the real Remote
// method a browser calls (`permissionPresets/set`), the one path that writes
// both the sandbox mode and the approval policy.
func (h *journeyHost) setPreset(t *testing.T, sessionID, preset string) string {
	t.Helper()
	body := h.call(t, "permissionPresets/set",
		`{"request":{"sessionId":`+jsonString(sessionID)+`,"preset":`+jsonString(preset)+`}}`)
	if !strings.Contains(body, `"currentValue":`+jsonString(preset)) {
		t.Fatalf("permissionPresets/set %s: %s", preset, body)
	}
	return body
}

// state reads `session/state`.
func (h *journeyHost) state(t *testing.T, sessionID string) (string, error) {
	t.Helper()
	status, body := h.Host.Call(t, "session/state", `{"request":{"sessionId":`+jsonString(sessionID)+`}}`)
	if status != 200 {
		return body, errors.New(body)
	}
	return body, nil
}

// waitIdle waits until the live Agent reports not running.
func (h *journeyHost) waitIdle(t *testing.T, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		body, err := h.state(t, sessionID)
		if err == nil && strings.Contains(body, `"running":false`) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Session %s never became idle: %s (%v)", sessionID, body, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitStored flushes the Session and waits for its durable artifact to exist,
// then reports its path and size. Live writes are batched (DSH
// `LiveWriteBatchMaxDelay`), so the durability barrier comes first.
func (h *journeyHost) waitStored(t *testing.T, live *session.Session) (string, int64) {
	t.Helper()
	if _, err := h.sessions.Flush(context.Background(), live); err != nil {
		t.Fatalf("session flush: %v", err)
	}
	ctx := context.Background()
	deadline := time.Now().Add(15 * time.Second)
	for {
		snapshot, err := h.persistenceByName(t).Stat(ctx, live.ID())
		if err == nil && snapshot != nil && snapshot.Location != nil {
			size := int64(0)
			if snapshot.SizeBytes != nil {
				size = *snapshot.SizeBytes
			}
			return snapshot.Location.Path, size
		}
		if time.Now().After(deadline) {
			t.Fatalf("no durable artifact for %s under %s (%v)", live.ID(), h.persistenceRoot(), err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// waitReplay reopens the Session through a fresh persistence instance until the
// replay holds every event this process appended, and returns the header and
// the replayed log. Retrying is the durability boundary itself: the batched
// writer may still be finishing when the artifact first appears.
func (h *journeyHost) waitReplay(t *testing.T, live *session.Session) (session.SessionHeader, []session.SessionEvent) {
	t.Helper()
	expected := len(live.Events())
	deadline := time.Now().Add(20 * time.Second)
	for {
		header, replayed := h.openStored(t, live.ID())
		if len(replayed) >= expected {
			if len(replayed) > expected {
				t.Fatalf("replayed %d events, the live log holds %d", len(replayed), expected)
			}
			return header, replayed
		}
		if time.Now().After(deadline) {
			t.Fatalf("replayed only %d of %d events within the deadline", len(replayed), expected)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// persistenceByName is a second, observation-only backend view over the same
// root: it answers Stat without taking ownership. It is built once per host.
func (h *journeyHost) persistenceByName(t *testing.T) sessionpersistence.SessionPersistence {
	t.Helper()
	if h.observer != nil {
		return h.observer
	}
	backend, err := sessionpersistencejsonl.NewJsonlSessionPersistence(
		sessionpersistencejsonl.Config{Root: h.persistenceRoot(), Compression: sessionpersistencejsonl.JsonlCompression(h.compression)},
		sessionpersistencejsonl.NewJsonlBackendTracker("m2-journey-stat"),
		func(string) {},
	)
	if err != nil {
		t.Fatal(err)
	}
	h.observer = backend
	return backend
}

// jsonString JSON-quotes one string for embedding in a request body.
func jsonString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
