// Test harness for the port of DSH tests/agent-instructions.spec.ts. The
// agent-loop testkit is not ported: stub Agents over real Sessions carry an
// in-memory inbox, and the working-directory fixture is the Plugin.Ensure
// seam (DSH provideWorkingDirectoryFixture: the Session's header cwd).

package agentinstructions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// sk is the per-candidate reconciliation scope key.
func sk(directory, candidateName string) string { return CandidateScopeKey(directory, candidateName) }

// ug is the default harness-home user-global display path; d is how many
// bytes longer it is than DSH's `~/.dsh/AGENTS.md`, for budget arithmetic
// ported from DSH expectations.
var (
	ug = homepaths.DefaultDshHomeDisplay + "/AGENTS.md"
	d  = len(ug) - len("~/.dsh/AGENTS.md")
)

// envHome is the `$ZEOKEEL_HOME/AGENTS.md` display (DSH `$DSH_HOME/AGENTS.md`).
var envHome = "$ZEOKEEL_HOME/AGENTS.md"

const baselineIntro = agentInstructionsIntro
const additionalGuidance = additionalInstructionsGuidance

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// isolateHomes pins an absent shared agents root and harness home (DSH's
// beforeEach `DSH_AGENTS_HOME` stub plus pinHarnessHome).
func isolateHomes(t *testing.T) string {
	t.Helper()
	home := tempDir(t)
	t.Setenv("ZEOKEEL_HOME", home)
	t.Setenv("DSH_AGENTS_HOME", filepath.Join(tempDir(t), "absent-agents"))
	return home
}

func pinHarnessHome(t *testing.T, home string) { t.Setenv("ZEOKEEL_HOME", home) }
func pinAgentsHome(t *testing.T, home string)  { t.Setenv("DSH_AGENTS_HOME", home) }

func blocksText(blocks []llm.ContentBlock) string {
	parts := make([]string, len(blocks))
	for i, block := range blocks {
		if block.Type == "text" {
			parts[i] = block.Text
		}
	}
	return strings.Join(parts, "\n")
}

// --- in-memory inbox and stub agent ---

type memInbox struct {
	mu       sync.Mutex
	nextTurn []llm.Message
	nextStep []llm.Message
}

func (b *memInbox) list(target coreagent.InboxTarget) *[]llm.Message {
	if target == coreagent.NextTurn {
		return &b.nextTurn
	}
	return &b.nextStep
}

func (b *memInbox) NextTurn() []llm.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.nextTurn)
}

func (b *memInbox) NextStep() []llm.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.nextStep)
}

func (b *memInbox) Clear() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextTurn, b.nextStep = nil, nil
	return nil
}

func (b *memInbox) Append(target coreagent.InboxTarget, message llm.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.list(target)
	*list = append(*list, message)
	return nil
}

func (b *memInbox) Prepend(target coreagent.InboxTarget, message llm.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.list(target)
	*list = append([]llm.Message{message}, *list...)
	return nil
}

func (b *memInbox) Replace(id llm.MessageID, message llm.Message) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, list := range []*[]llm.Message{&b.nextTurn, &b.nextStep} {
		for i := range *list {
			if (*list)[i].ID == id {
				(*list)[i] = message
				return true, nil
			}
		}
	}
	return false, nil
}

func (b *memInbox) Remove(id llm.MessageID) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, list := range []*[]llm.Message{&b.nextTurn, &b.nextStep} {
		for i := range *list {
			if (*list)[i].ID == id {
				*list = slices.Delete(*list, i, i+1)
				return true, nil
			}
		}
	}
	return false, nil
}

func (b *memInbox) Splice(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message) ([]llm.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.list(target)
	removed := slices.Clone((*list)[start : start+deleteCount])
	*list = slices.Replace(*list, start, start+deleteCount, inserted...)
	return removed, nil
}

// claim drains next-step (the loop's claim).
func (b *memInbox) claim() []llm.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	claimed := b.nextStep
	b.nextStep = nil
	return claimed
}

type testAgent struct {
	*agenttest.Stub
	inbox testInbox
}

func (a *testAgent) Inbox() coreagent.Inbox { return a.inbox }

// --- recording provider ---

type fsEntry struct {
	typ     string
	content *string
	version FsVersion
}

// recordingFS is DSH's RecordingFileSystem test provider.
type recordingFS struct {
	dshfs.BaseFileSystem
	mu               sync.Mutex
	entries          map[string]fsEntry
	missingOnResolve map[string]bool
	throwOnStat      map[string]bool
	throwOnRead      map[string]bool
	omitSizes        map[string]bool
	failStatOnce     map[string]bool
	readTargets      []string
	statTargets      []string
	signals          int
	// block makes StreamText wait for cancellation (BlockingReadFileSystem).
	block   bool
	started chan struct{}
}

func newRecordingFS() *recordingFS {
	return &recordingFS{
		entries: map[string]fsEntry{}, missingOnResolve: map[string]bool{}, throwOnStat: map[string]bool{},
		throwOnRead: map[string]bool{}, omitSizes: map[string]bool{}, failStatOnce: map[string]bool{},
		started: make(chan struct{}, 16),
	}
}

func (f *recordingFS) file(path, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[path] = fsEntry{typ: "file", content: &content}
}

func (f *recordingFS) versioned(path, content string, version FsVersion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[path] = fsEntry{typ: "file", content: &content, version: version}
}

func (f *recordingFS) dir(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[path] = fsEntry{typ: "directory"}
}

func (f *recordingFS) remove(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.entries, path)
}

func (f *recordingFS) resetStats() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statTargets = nil
}

func (f *recordingFS) stats(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, target := range f.statTargets {
		if target == path {
			n++
		}
	}
	return n
}

func (f *recordingFS) reads(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, target := range f.readTargets {
		if target == path {
			n++
		}
	}
	return n
}

func (f *recordingFS) Resolve(ctx context.Context, path string, opts dshfs.ResolveOptions) (dshfs.FsTarget, error) {
	if ctx.Err() != nil {
		return dshfs.FsTarget{}, context.Cause(ctx)
	}
	base := opts.Cwd
	if base == "" {
		base = string(filepath.Separator)
	}
	absolute := path
	if !filepath.IsAbs(path) {
		absolute = filepath.Join(base, path)
	}
	absolute = filepath.Clean(absolute)
	f.mu.Lock()
	missing := f.missingOnResolve[absolute]
	f.mu.Unlock()
	if missing {
		return dshfs.FsTarget{}, dshfs.NewFsError("not found: "+absolute, "FS_NOT_FOUND", nil)
	}
	return dshfs.FsTarget{TargetKey: dshfs.FsTargetKey(absolute), DisplayPath: absolute}, nil
}

func (f *recordingFS) ProcessPath(target dshfs.FsTarget) string { return string(target.TargetKey) }
func (f *recordingFS) FileURL(target dshfs.FsTarget) string {
	return "file://" + string(target.TargetKey)
}
func (f *recordingFS) Contains(parent, child dshfs.FsTarget) bool {
	rel := nodeRelative(string(parent.TargetKey), string(child.TargetKey))
	return rel == "" || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel))
}

func (f *recordingFS) Stat(ctx context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	key := string(target.TargetKey)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statTargets = append(f.statTargets, key)
	if f.failStatOnce[key] {
		delete(f.failStatOnce, key)
		return nil, errors.New("stat failed once: " + target.DisplayPath)
	}
	if f.throwOnStat[key] {
		return nil, errors.New("stat failed: " + target.DisplayPath)
	}
	entry, ok := f.entries[key]
	if !ok {
		return nil, nil
	}
	content := ""
	if entry.content != nil {
		content = *entry.content
	}
	version := entry.version
	if version == "" {
		version = FsVersion("v:" + key + ":" + entry.typ + ":" + content)
	}
	info := &dshfs.FsInfo{Version: version, Type: entry.typ}
	if entry.content != nil && !f.omitSizes[key] {
		size := int64(len(content))
		info.Size = &size
	}
	return info, nil
}

func (f *recordingFS) Lstat(ctx context.Context, path string, opts dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
	target, err := f.Resolve(ctx, path, opts)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat(ctx, target)
	if err != nil || info == nil {
		return nil, err
	}
	return &dshfs.FsPathInfo{Version: info.Version, Type: info.Type, Size: info.Size}, nil
}

func (f *recordingFS) ReadText(ctx context.Context, target dshfs.FsTarget) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if entry, ok := f.entries[string(target.TargetKey)]; ok && entry.content != nil {
		return *entry.content, nil
	}
	return "", nil
}

func (f *recordingFS) StreamText(ctx context.Context, target dshfs.FsTarget) (dshfs.TextStream, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	key := string(target.TargetKey)
	f.mu.Lock()
	f.readTargets = append(f.readTargets, key)
	throw := f.throwOnRead[key]
	block := f.block
	content := ""
	if entry, ok := f.entries[key]; ok && entry.content != nil {
		content = *entry.content
	}
	f.mu.Unlock()
	if block {
		f.started <- struct{}{}
		return func(yield func(string, error) bool) {
			<-ctx.Done()
			yield("", context.Cause(ctx))
		}, nil
	}
	if throw {
		return nil, errors.New("read failed: " + target.DisplayPath)
	}
	return iter.Seq2[string, error](func(yield func(string, error) bool) {
		midpoint := (len(content) + 1) / 2
		if !yield(content[:midpoint], nil) {
			return
		}
		if ctx.Err() != nil {
			yield("", context.Cause(ctx))
			return
		}
		yield(content[midpoint:], nil)
	}), nil
}

func (f *recordingFS) unsupported() error {
	return dshfs.NewFsError("unsupported by test provider", "FS_IO_ERROR", nil)
}

func (f *recordingFS) ReadBytes(context.Context, dshfs.FsTarget, int64) ([]byte, error) {
	return nil, f.unsupported()
}
func (f *recordingFS) ReadByteRange(context.Context, dshfs.FsTarget, dshfs.ByteRange) ([]byte, error) {
	return nil, f.unsupported()
}
func (f *recordingFS) ListDir(context.Context, dshfs.FsTarget) ([]dshfs.FsDirEntry, error) {
	return nil, nil
}
func (f *recordingFS) WriteText(context.Context, dshfs.FsTarget, string, *dshfs.FsWriteIntent, *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
	return dshfs.FsWriteOutcome{}, f.unsupported()
}
func (f *recordingFS) EditText(context.Context, dshfs.FsTarget, dshfs.FsEditRequest, *dshfs.FsVersion, *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	return dshfs.FsEditOutcome{}, f.unsupported()
}
func (f *recordingFS) PatchText(context.Context, dshfs.FsTarget, []fspatch.PatchHunk, *dshfs.FsVersion, *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	return dshfs.FsEditOutcome{}, f.unsupported()
}
func (f *recordingFS) DeleteFile(context.Context, dshfs.FsTarget, *dshfs.FsVersion, *sandbox.SandboxExecutionPolicy) (dshfs.FsDeleteOutcome, error) {
	return dshfs.FsDeleteOutcome{}, f.unsupported()
}
func (f *recordingFS) MoveFile(context.Context, dshfs.FsTarget, dshfs.FsTarget, dshfs.MoveOptions, *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
	return dshfs.FsMoveOutcome{}, f.unsupported()
}

var _ dshfs.FileSystem = (*recordingFS)(nil)

// --- bench ---

type fsKind int

const (
	fsLocal fsKind = iota
	fsRecording
	fsNone
)

type bench struct {
	t        *testing.T
	root     cordis.Context
	sessions *session.SessionStore
	agents   *coreagent.AgentRegistry
	fs       *recordingFS
	fiber    *cordis.Fiber
	n        int
}

func mountPlugin(root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("plugin did not activate")
		}
	}
	return fiber, err
}

func headerCwd(_ context.Context, agent coreagent.Agent) (string, error) {
	if cwd := agent.Session().Header().Cwd; cwd != "" {
		return cwd, nil
	}
	return os.Getwd()
}

// newBench mounts sessions, projections, agents, the selected provider, the
// working-directory fixture, and (unless config is nil) the plugin.
func newBench(t *testing.T, kind fsKind, config map[string]any) *bench {
	t.Helper()
	b, err := tryBench(t, kind, config)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func tryBench(t *testing.T, kind fsKind, config map[string]any) (*bench, error) {
	t.Helper()
	b := &bench{t: t, root: cordis.Root()}
	t.Cleanup(func() { _ = b.root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sessionprojection.Plugin{}} {
		if _, err := mountPlugin(b.root, plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	agents, err := agenttest.Mount(b.root)
	if err != nil {
		t.Fatal(err)
	}
	b.agents = agents
	b.sessions, _ = cordis.Get(b.root, session.Key)
	switch kind {
	case fsLocal:
		if _, err := mountPlugin(b.root, fslocal.Plugin{}, map[string]any{"cwd": string(filepath.Separator)}); err != nil {
			t.Fatal(err)
		}
	case fsRecording:
		b.fs = newRecordingFS()
		if _, err := b.root.Provide(dshfs.Key, dshfs.FileSystem(b.fs)); err != nil {
			t.Fatal(err)
		}
	}
	// DSH provideWorkingDirectoryFixture: the service is only an injection
	// token here; Plugin.Ensure reads the Session header.
	if _, err := b.root.Provide(workingdirectory.Key, &workingdirectory.WorkingDirectoryService{}); err != nil {
		t.Fatal(err)
	}
	if config != nil {
		b.fiber, err = mountPlugin(b.root, &Plugin{Ensure: headerCwd}, config)
	}
	return b, err
}

// agent creates a stub agent over a real Session with cwd and seed events.
func (b *bench) agent(cwd string, seed []session.SessionEvent) *testAgent {
	b.t.Helper()
	b.n++
	options := &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}}
	if seed != nil {
		options.Seed = seed
	}
	s, err := b.sessions.Create(b.root, session.SessionID(fmt.Sprintf("agent-instructions-%d", b.n)), options)
	if err != nil {
		b.t.Fatal(err)
	}
	agent := &testAgent{Stub: agenttest.WithSession(b.root, s), inbox: &memInbox{}}
	dispose, err := b.agents.Register(b.root, agent)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(dispose)
	return agent
}

func (b *bench) preStep(agent *testAgent, c context.Context, messages []llm.Message, step int, terminal coreagent.PreStepDecision) (coreagent.PreStepDecision, error) {
	if c == nil {
		c = context.Background()
	}
	payload := coreagent.PreStepPayload{Messages: messages, Turn: 1, Step: step, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}}
	return coreagent.Waterfall(coreagent.AgentEvents(b.root, agent, nil), c, coreagent.EventPreStep, payload,
		func(context.Context) (coreagent.PreStepDecision, error) { return terminal, nil })
}

// sync runs DSH syncAgentInstructions: an empty first pre-step.
func (b *bench) sync(agent *testAgent) {
	b.t.Helper()
	if _, err := b.preStep(agent, nil, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}); err != nil {
		b.t.Fatal(err)
	}
}

// pending is DSH agentInstructionsOf after a sync.
func (b *bench) pending(agent *testAgent) llm.Message {
	b.t.Helper()
	b.sync(agent)
	for _, message := range agent.inbox.NextStep() {
		if message.Source.Kind == Name {
			return message
		}
	}
	b.t.Fatalf("no pending agent-instructions context in %v", agent.inbox.NextStep())
	return llm.Message{}
}

func appendMessage(t *testing.T, s *session.Session, message llm.Message) {
	t.Helper()
	if _, err := s.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
}

// appendAdditionalContexts syncs and commits the pending workspace context.
func (b *bench) appendAdditionalContexts(agent *testAgent) {
	b.t.Helper()
	b.sync(agent)
	for _, claimed := range agent.inbox.claim() {
		if claimed.Source.Kind == Name {
			appendMessage(b.t, agent.Session(), claimed)
		}
	}
}

// composeBaselinePrefix is DSH composeBaselinePrefix: queue, claim, enter
// step 2, and commit the entered messages; it returns the derived prefix.
func (b *bench) composeBaselinePrefix(agent *testAgent) []llm.Message {
	b.t.Helper()
	b.sync(agent)
	claimed := agent.inbox.claim()
	decision, err := b.preStep(agent, nil, claimed, 2, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: claimed})
	if err != nil {
		b.t.Fatal(err)
	}
	if decision.Kind == coreagent.DecisionEnter {
		for _, message := range decision.Messages {
			appendMessage(b.t, agent.Session(), message)
		}
	}
	return b.derived(agent)
}

func (b *bench) derived(agent *testAgent) []llm.Message {
	b.t.Helper()
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		b.t.Fatal(err)
	}
	return messages
}

func (b *bench) derivedText(agent *testAgent) string {
	messages := b.derived(agent)
	if len(messages) == 0 {
		return ""
	}
	return blocksText(messages[0].Content)
}

// contexts are the committed agent-instructions messages.
func contexts(t *testing.T, s *session.Session) []llm.Message {
	t.Helper()
	var out []llm.Message
	for _, event := range s.Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind == Name {
			out = append(out, message)
		}
	}
	return out
}

func baselines(t *testing.T, s *session.Session) []llm.Message {
	var out []llm.Message
	for _, message := range contexts(t, s) {
		if source, _ := sourceOf(message.Source); source.baseline {
			out = append(out, message)
		}
	}
	return out
}

func changesOf(t *testing.T, message llm.Message) []AgentInstructionChange {
	t.Helper()
	source, ok := sourceOf(message.Source)
	if !ok {
		t.Fatalf("not an agent-instructions source: %s", message.Source.Raw)
	}
	return source.changes
}

// hasChange reports whether a change with the action, scope and (when
// non-empty) path is present.
func hasChange(changes []AgentInstructionChange, action, scope, path string) bool {
	for _, change := range changes {
		if change.Action == action && change.Scope == scope && (path == "" || change.Path == path) {
			return true
		}
	}
	return false
}

// emitResult emits one `tools/result` for a file tool call.
func (b *bench) emitResult(agent coreagent.Agent, name, filePath string, isError bool, signal context.Context) *tools.ToolExecution {
	args, _ := json.Marshal(map[string]string{"file_path": filePath})
	if signal == nil {
		signal = context.Background()
	}
	exec := &tools.ToolExecution{CallID: llm.ToolCallID("call-" + name), Name: name, Arguments: args, Signal: signal}
	if agent != nil {
		exec.Agent = agent
	}
	b.root.Emit(tools.EventResult, exec, tools.ToolExecutionResult{IsError: isError, Content: []llm.ContentBlock{llm.TextBlock("ok")}})
	return exec
}

// eventually polls cond for up to 10s.
func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func removeFile(path string) error { return os.Remove(path) }
