// Go-only test harness: the DSH tests' FakeFs, the executeToolFixture
// equivalent (one call through the real ToolsService batch), and real
// Sessions behind agenttest stubs instead of the agent-loop testkit.

package toolfs

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fsobservationpolicy "github.com/zeokeel/zeokeel/packages/fs/fs-observation-policy"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// fakeFs is the DSH FakeFs: an in-memory provider keyed `key:<path>` whose
// display path is `/abs/<path>`; absolute paths not holding a file stat as
// directories (session working directories).
type fakeFs struct {
	dshfs.BaseFileSystem
	mu           sync.Mutex
	files        map[string]string
	rejectWith   error
	writeIntents []*dshfs.FsWriteIntent
	editIntents  []*dshfs.FsVersion
	stamped      []*sandbox.SandboxExecutionPolicy
	mode         sandbox.SandboxMode
	statFn       func(target dshfs.FsTarget) (*dshfs.FsInfo, error)
	processFn    func(target dshfs.FsTarget) string
	displayFn    func(path string) string
	readCalls    int
	streamCalls  int
	fileStats    int
}

func newFakeFs() *fakeFs { return &fakeFs{files: map[string]string{}} }

func (f *fakeFs) set(path, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files["key:"+path] = content
}

func (f *fakeFs) get(path string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	content, ok := f.files["key:"+path]
	return content, ok
}

func (f *fakeFs) armed() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rejectWith
}

func (f *fakeFs) SandboxMode() sandbox.SandboxMode { return f.mode }

func (f *fakeFs) Resolve(_ context.Context, path string, _ dshfs.ResolveOptions) (dshfs.FsTarget, error) {
	display := "/abs/" + path
	if f.displayFn != nil {
		display = f.displayFn(path)
	}
	return dshfs.FsTarget{TargetKey: dshfs.FsTargetKey("key:" + path), DisplayPath: display}, nil
}

func (f *fakeFs) ProcessPath(target dshfs.FsTarget) string {
	if f.processFn != nil && !strings.HasPrefix(string(target.TargetKey), "key:/") {
		return f.processFn(target)
	}
	return target.DisplayPath
}

func (f *fakeFs) FileURL(target dshfs.FsTarget) string { return "file://" + string(target.TargetKey) }

func (f *fakeFs) Contains(parent, child dshfs.FsTarget) bool {
	return child.TargetKey == parent.TargetKey || strings.HasPrefix(string(child.TargetKey), string(parent.TargetKey)+"/")
}

func (f *fakeFs) Stat(_ context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	key := string(target.TargetKey)
	f.mu.Lock()
	content, ok := f.files[key]
	f.mu.Unlock()
	if !ok && strings.HasPrefix(key, "key:/") {
		return &dshfs.FsInfo{Version: "dir", Type: "directory"}, nil
	}
	f.mu.Lock()
	f.fileStats++
	f.mu.Unlock()
	if err := f.armed(); err != nil {
		return nil, err
	}
	if f.statFn != nil {
		return f.statFn(target)
	}
	if !ok {
		return nil, nil
	}
	size := int64(len(content))
	return &dshfs.FsInfo{Version: "v1", Type: "file", Size: &size}, nil
}

func (f *fakeFs) Lstat(_ context.Context, path string, _ dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
	content, ok := f.get(path)
	if !ok {
		return nil, nil
	}
	size := int64(len(content))
	return &dshfs.FsPathInfo{Version: "v1", Type: "file", Size: &size}, nil
}

func (f *fakeFs) ReadText(_ context.Context, target dshfs.FsTarget) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCalls++
	return f.files[string(target.TargetKey)], nil
}

func (f *fakeFs) StreamText(_ context.Context, target dshfs.FsTarget) (dshfs.TextStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streamCalls++
	content := f.files[string(target.TargetKey)]
	return iter.Seq2[string, error](func(yield func(string, error) bool) { yield(content, nil) }), nil
}

func (f *fakeFs) ReadBytes(_ context.Context, target dshfs.FsTarget, maxBytes int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := []byte(f.files[string(target.TargetKey)])
	if int64(len(data)) > maxBytes {
		return nil, dshfs.NewFsError("too large: "+target.DisplayPath, "FS_TOO_LARGE", nil)
	}
	return data, nil
}

func (f *fakeFs) ReadByteRange(_ context.Context, target dshfs.FsTarget, window dshfs.ByteRange) ([]byte, error) {
	data := []byte(f.files[string(target.TargetKey)])
	end := min(int64(len(data)), window.Offset+window.Length)
	return data[min(window.Offset, end):end], nil
}

func (f *fakeFs) ListDir(context.Context, dshfs.FsTarget) ([]dshfs.FsDirEntry, error) {
	return nil, nil
}

func (f *fakeFs) WriteText(_ context.Context, target dshfs.FsTarget, content string, expected *dshfs.FsWriteIntent, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
	f.mu.Lock()
	if f.mode != "" {
		f.stamped = append(f.stamped, policy)
	}
	f.mu.Unlock()
	if err := f.armed(); err != nil {
		return dshfs.FsWriteOutcome{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writeIntents = append(f.writeIntents, expected)
	before, existed := f.files[string(target.TargetKey)]
	f.files[string(target.TargetKey)] = content
	outcome := dshfs.FsWriteOutcome{Operation: "create", Version: "v2", After: content}
	if existed {
		outcome.Operation = "update"
		outcome.Before = &before
	}
	return outcome, nil
}

func (f *fakeFs) EditText(_ context.Context, target dshfs.FsTarget, edit dshfs.FsEditRequest, expected *dshfs.FsVersion, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	f.mu.Lock()
	if f.mode != "" {
		f.stamped = append(f.stamped, policy)
	}
	f.mu.Unlock()
	if err := f.armed(); err != nil {
		return dshfs.FsEditOutcome{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.editIntents = append(f.editIntents, expected)
	content := f.files[string(target.TargetKey)]
	after := strings.ReplaceAll(content, edit.OldString, edit.NewString)
	f.files[string(target.TargetKey)] = after
	return dshfs.FsEditOutcome{Version: "v3", Before: content, After: after}, nil
}

func (f *fakeFs) PatchText(context.Context, dshfs.FsTarget, []fspatch.PatchHunk, *dshfs.FsVersion, *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	return dshfs.FsEditOutcome{}, dshfs.NewFsError("patch unsupported by test provider", "FS_IO_ERROR", nil)
}

func (f *fakeFs) DeleteFile(context.Context, dshfs.FsTarget, *dshfs.FsVersion, *sandbox.SandboxExecutionPolicy) (dshfs.FsDeleteOutcome, error) {
	return dshfs.FsDeleteOutcome{}, dshfs.NewFsError("delete unsupported by test provider", "FS_IO_ERROR", nil)
}

func (f *fakeFs) MoveFile(context.Context, dshfs.FsTarget, dshfs.FsTarget, dshfs.MoveOptions, *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
	return dshfs.FsMoveOutcome{}, dshfs.NewFsError("move unsupported by test provider", "FS_IO_ERROR", nil)
}

// fsProvider mounts a FileSystem value as `ctx.fs`.
type fsProvider struct{ fs dshfs.FileSystem }

func (fsProvider) Name() string { return "test-fs" }

func (p fsProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(dshfs.Key, p.fs)
	return err
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mountErr(root, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func mountErr(root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	if m, ok := config.(map[string]any); ok && m == nil {
		config = nil
	}
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = fmt.Errorf("%s did not activate (%v)", plugin.Name(), fiber.State())
		}
	}
	return fiber, err
}

// env is one mounted composition.
type env struct {
	t        *testing.T
	root     cordis.Context
	svc      *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
	sessions *session.SessionStore
	toolFs   *cordis.Fiber
	n        atomic.Int64
}

// base mounts session, projections, system prompt, tools and the native root.
func base(t *testing.T, promptConfig cordis.Value) *env {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	if promptConfig == nil {
		promptConfig = map[string]any{"includeHarnessIdentity": false}
	}
	mount(t, root, &systemprompt.Plugin{}, promptConfig)
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	e := &env{t: t, root: root}
	e.svc, _ = cordis.Get(root, tools.Key)
	e.prompt, _ = cordis.Get(root, systemprompt.Key)
	e.sessions, _ = cordis.Get(root, session.Key)
	return e
}

// withFs mounts the filesystem and the working-directory service.
func (e *env) withFs(fs dshfs.FileSystem, defaultDirectory string) *env {
	mount(e.t, e.root, fsProvider{fs}, nil)
	mount(e.t, e.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": defaultDirectory})
	return e
}

func (e *env) policy() *env {
	mount(e.t, e.root, &fsobservationpolicy.Plugin{}, nil)
	return e
}

func (e *env) toolfs(config map[string]any) *env {
	e.toolFs = mount(e.t, e.root, &Plugin{}, config)
	return e
}

// agent creates a real Session with the given cwd behind a stub Agent.
func (e *env) agent(cwd string) *agenttest.Stub {
	e.t.Helper()
	id := fmt.Sprintf("agent-%d", e.n.Add(1))
	s, err := e.sessions.Create(e.root, session.SessionID(id), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}})
	if err != nil {
		e.t.Fatal(err)
	}
	return agenttest.WithSession(e.root, s)
}

// call runs one tool call through the ToolsService (DSH executeToolFixture).
func (e *env) call(agent coreagent.Agent, name string, args any) tools.ToolExecutionResult {
	return e.callSignal(context.Background(), agent, name, args)
}

func (e *env) callSignal(signal context.Context, agent coreagent.Agent, name string, args any) tools.ToolExecutionResult {
	e.t.Helper()
	raw, ok := args.(string)
	if !ok {
		data, err := json.Marshal(args)
		if err != nil {
			e.t.Fatal(err)
		}
		raw = string(data)
	}
	id := llm.ToolCallID(fmt.Sprintf("call-%d", e.n.Add(1)))
	input := tools.ToolBatchInput{Calls: []llm.ContentBlock{{Type: "tool-call", ID: id, Name: name, Arguments: raw}}, Signal: signal}
	if agent != nil {
		input.Agent = agent
	}
	batch, err := e.svc.Execute(input)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(batch.Results) != 1 {
		e.t.Fatalf("results: %+v", batch.Results)
	}
	return batch.Results[0].Result
}

func (e *env) definition(name string) *tools.ToolDefinition {
	e.t.Helper()
	all, err := e.svc.GetAll(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, definition := range all {
		if definition.Name == name {
			return definition
		}
	}
	return nil
}

func (e *env) toolNames() []string {
	all, err := e.svc.GetAll(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	names := []string{}
	for _, definition := range all {
		names = append(names, definition.Name)
	}
	return names
}

func text(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

func code(result tools.ToolExecutionResult) string {
	if result.Error == nil || result.Error.Info == nil {
		return ""
	}
	return result.Error.Info.Code
}

func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

func toJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func compactJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return toJSON(t, value)
}

// sameJSON compares a raw JSON value with an expectation literal
// semantically (key order ignored).
func sameJSON(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	if compactJSON(t, got) != compactJSON(t, json.RawMessage(want)) {
		t.Fatalf("json mismatch\n got: %s\nwant: %s", got, want)
	}
}

// sameView compares a view's wire JSON with an expectation literal.
func sameView(t *testing.T, view any, want string) {
	t.Helper()
	if want == "null" {
		if view != nil {
			t.Fatalf("expected no view, got %s", toJSON(t, view))
		}
		return
	}
	sameJSON(t, json.RawMessage(toJSON(t, view)), want)
}
