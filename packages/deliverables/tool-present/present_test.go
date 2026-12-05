// Port of DSH packages/deliverables/tool-present/tests/present.spec.ts:
// explicit deliveries commit only after a successful final tool result.

package toolpresent

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// spyFileSystem wraps the local backend so a test can count byte reads and
// replace one Stat answer (DSH `vi.spyOn(ctx.fs, ...)`).
type spyFileSystem struct {
	dshfs.FileSystem
	readBytes atomic.Int32
	nextStat  atomic.Pointer[dshfs.FsInfo]
}

func (s *spyFileSystem) ReadBytes(ctx context.Context, target dshfs.FsTarget, maxBytes int64) ([]byte, error) {
	s.readBytes.Add(1)
	return s.FileSystem.ReadBytes(ctx, target, maxBytes)
}

func (s *spyFileSystem) Stat(ctx context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	// The working-directory service also stats the Session directory; the
	// replaced answer applies to the presented file only.
	if strings.HasSuffix(target.DisplayPath, "source") {
		if info := s.nextStat.Swap(nil); info != nil {
			return info, nil
		}
	}
	return s.FileSystem.Stat(ctx, target)
}

type fsPlugin struct{ fs *spyFileSystem }

func (fsPlugin) Name() string { return "spy-fs" }
func (p fsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(dshfs.Key, dshfs.FileSystem(p.fs))
	return err
}

type emptyPlugin struct{}

func (emptyPlugin) Name() string                                { return "agent-scope" }
func (emptyPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

func mustMount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mount(t, ctx, plugin, config)
	if err != nil {
		t.Fatalf("mount %s: %v", plugin.Name(), err)
	}
	return fiber
}

type world struct {
	root     cordis.Context
	dir      string
	fs       *spyFileSystem
	fiber    *cordis.Fiber
	svc      *tools.ToolsService
	owner    *agenttest.Stub
	ownerCtx cordis.Context
	calls    int
}

func realpath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func (w *world) agent(t *testing.T, id string, cwd string) (*agenttest.Stub, cordis.Context) {
	t.Helper()
	sessions, _ := cordis.Get(w.root, session.Key)
	var meta *session.SessionHeaderMeta
	if cwd != "" {
		meta = &session.SessionHeaderMeta{Cwd: cwd}
	}
	s, err := sessions.Create(w.root, session.SessionID(id), &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		t.Fatal(err)
	}
	holder := mustMount(t, w.root, emptyPlugin{}, nil)
	holderCtx, _ := holder.Context()
	stub := agenttest.WithSession(holderCtx, s)
	scoped, err := scope.CreateScope(w.root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(w.root, agent.Key)
	if _, err := agents.Register(w.root, stub); err != nil {
		t.Fatal(err)
	}
	return stub, scoped.Ctx
}

func setup(t *testing.T) *world {
	t.Helper()
	dir := realpath(t, t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustMount(t, root, session.Plugin{}, nil)
	mustMount(t, root, sessionprojection.Plugin{}, nil)
	mustMount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mustMount(t, root, &tools.Plugin{}, nil)
	mustMount(t, root, toolregistrynative.Plugin{}, nil)
	mustMount(t, root, &agent.Plugin{}, nil)
	local, err := fslocal.NewLocalFileSystem(root, fslocal.Config{Cwd: dir, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyFileSystem{FileSystem: local}
	mustMount(t, root, fsPlugin{spy}, nil)
	mustMount(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir})
	fiber := mustMount(t, root, &Plugin{}, map[string]any{"maxFiles": 2})
	svc, _ := cordis.Get(root, tools.Key)
	w := &world{root: root, dir: dir, fs: spy, fiber: fiber, svc: svc}
	w.owner, w.ownerCtx = w.agent(t, "present-owner", dir)
	appendEvent(t, w.owner.Session(), "turn/start", map[string]any{"turn": 1})
	return w
}

func appendEvent(t *testing.T, s *session.Session, kind string, data any) {
	t.Helper()
	if _, err := s.Append(kind, data, nil); err != nil {
		t.Fatal(err)
	}
}

func (w *world) executeAs(t *testing.T, owner agent.Agent, files any) tools.ToolExecutionResult {
	t.Helper()
	w.calls++
	args, _ := json.Marshal(map[string]any{"files": files})
	input := tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID("call-" + string(rune('a'+w.calls))), Name: "present", Arguments: string(args)}},
		Signal: context.Background(),
	}
	if owner != nil {
		input.Agent = owner
	}
	result, err := w.svc.Execute(input)
	if err != nil {
		t.Fatal(err)
	}
	return result.Results[0].Result
}

func (w *world) execute(t *testing.T, files any) tools.ToolExecutionResult {
	t.Helper()
	return w.executeAs(t, w.owner, files)
}

func deliveries(t *testing.T, s *session.Session) []PresentedData {
	t.Helper()
	var out []PresentedData
	for _, event := range s.Events() {
		if event.Type != EventPresented {
			continue
		}
		data, err := session.DecodeData[PresentedData](event)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func str(s string) *string { return &s }

func TestDeclaresBinaryFilesWithoutReadingAndRecordsOneDelivery(t *testing.T) {
	w := setup(t)
	write(t, filepath.Join(w.dir, "报告.docx"), []byte{80, 75, 0, 255})
	result := w.execute(t, []map[string]any{{"path": "报告.docx", "description": "Report"}})
	if result.IsError {
		t.Fatalf("present failed: %+v", result.Error)
	}
	var value presentValue
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatal(err)
	}
	want := []PresentedFile{{Path: realpath(t, filepath.Join(w.dir, "报告.docx")), Description: str("Report")}}
	if !reflect.DeepEqual(value.Files, want) {
		t.Fatalf("files %+v", value.Files)
	}
	got := deliveries(t, w.owner.Session())
	if len(got) != 1 || !reflect.DeepEqual(got[0].Files, want) || got[0].Turn != 1 || got[0].CallID != "call-b" {
		t.Fatalf("deliveries %+v", got)
	}
	if text := result.Content[0].Text; text != "Presented "+want[0].Path {
		t.Fatalf("content %q", text)
	}
	if w.fs.readBytes.Load() != 0 {
		t.Fatal("present read file contents")
	}
	if err := w.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.svc.Get("present", w.owner); got != nil {
		t.Fatal("present still registered after dispose")
	}
}

func TestIgnoresADifferentPresentDefinitionInTheAgentScope(t *testing.T) {
	w := setup(t)
	itemSchema := tools.ValueSchemaSpec{Type: "string"}
	replacement, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, presentValueStrings]{
		Name: "present", Description: "Scoped replacement.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, presentValueStrings]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("turn", tools.ValueSchemaSpec{Type: "integer", Required: true}),
					tools.Prop("files", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &itemSchema}),
				},
			},
			Render: func(map[string]any, presentValueStrings) []llm.ContentBlock { return nil },
		},
		Execute: func(map[string]any, *tools.ToolExecution) (presentValueStrings, error) {
			return presentValueStrings{Turn: 1, Files: []string{}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Register(w.ownerCtx, replacement); err != nil {
		t.Fatal(err)
	}
	if result := w.execute(t, []any{}); result.IsError {
		t.Fatalf("replacement failed: %+v", result.Error)
	}
	if got := deliveries(t, w.owner.Session()); len(got) != 0 {
		t.Fatalf("deliveries %+v", got)
	}
}

type presentValueStrings struct {
	Turn  int      `json:"turn"`
	Files []string `json:"files"`
}

func TestRecordsOnceWhenAncestorAndAgentScopesBothMountPresent(t *testing.T) {
	w := setup(t)
	mustMount(t, w.ownerCtx, &Plugin{}, map[string]any{"maxFiles": 2})
	write(t, filepath.Join(w.dir, "a"), []byte("a"))
	if result := w.execute(t, []map[string]any{{"path": "a"}}); result.IsError {
		t.Fatalf("present failed: %+v", result.Error)
	}
	got := deliveries(t, w.owner.Session())
	if len(got) != 1 || got[0].Files[0].Path != realpath(t, filepath.Join(w.dir, "a")) {
		t.Fatalf("deliveries %+v", got)
	}
}

func TestDoesNotPublishAfterPostExecuteBlocks(t *testing.T) {
	w := setup(t)
	write(t, filepath.Join(w.dir, "a"), []byte("a"))
	if _, err := tools.OnPostExecute(w.root, func(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if _, err := next(); err != nil {
			return tools.PostToolDecision{}, err
		}
		return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("blocked")}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if result := w.execute(t, []map[string]any{{"path": "a"}}); !result.IsError {
		t.Fatal("blocked call succeeded")
	}
	if got := deliveries(t, w.owner.Session()); len(got) != 0 {
		t.Fatalf("deliveries %+v", got)
	}
}

func TestRejectsMissingNonFileEmptyAndExcessiveInputs(t *testing.T) {
	w := setup(t)
	write(t, filepath.Join(w.dir, "large"), []byte("four"))
	if err := os.Symlink(os.TempDir(), filepath.Join(w.dir, "outside")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	invalidArgs := tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}
	notRegular := tools.ToolErrorInfo{Name: "FsError", Code: "FS_NOT_REGULAR_FILE"}
	for _, c := range []struct {
		files any
		info  tools.ToolErrorInfo
	}{
		{[]any{}, invalidArgs},
		{[]map[string]any{{"path": ""}}, invalidArgs},
		{[]map[string]any{{"path": "missing"}}, tools.ToolErrorInfo{Name: "FsError", Code: "FS_NOT_FOUND"}},
		{[]map[string]any{{"path": "."}}, notRegular},
		{[]map[string]any{{"path": "outside"}}, notRegular},
		{[]map[string]any{{"path": "large"}, {"path": "large"}, {"path": "large"}}, invalidArgs},
	} {
		result := w.execute(t, c.files)
		if !result.IsError || info(result) != c.info {
			t.Fatalf("%v: %+v %+v", c.files, result.IsError, result.Error)
		}
	}
	missing := w.execute(t, []map[string]any{{"path": "missing"}})
	if want := "Cannot present missing: file not found. Check the path, create the file if needed, and retry."; missing.Error.Message != want {
		t.Fatalf("message %q", missing.Error.Message)
	}
	empty := w.execute(t, []any{})
	if want := "invalid arguments: present accepts 1 to 2 files"; empty.Error.Message != want {
		t.Fatalf("message %q", empty.Error.Message)
	}
	if got := deliveries(t, w.owner.Session()); len(got) != 0 {
		t.Fatalf("deliveries %+v", got)
	}
}

func TestValidatesDeploymentLimitsBeforeRegistering(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, value := range []float64{0, 1.5, math.Inf(1)} {
		err := Apply(root, Config{MaxFiles: value})
		if err == nil || !strings.Contains(err.Error(), "positive integer maxFiles") {
			t.Fatalf("%v: %v", value, err)
		}
	}
}

func TestRequiresAnAgentAnOpenTurnAndAWorkspace(t *testing.T) {
	w := setup(t)
	contextUnavailable := tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"}
	detached := w.executeAs(t, nil, []map[string]any{{"path": "a"}})
	if !detached.IsError || info(detached) != contextUnavailable {
		t.Fatalf("detached %+v", detached.Error)
	}
	appendEvent(t, w.owner.Session(), "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}})
	closed := w.execute(t, []map[string]any{{"path": "a"}})
	if !closed.IsError || info(closed) != contextUnavailable {
		t.Fatalf("closed %+v", closed.Error)
	}
	noWorkspace, _ := w.agent(t, "no-workspace", "")
	appendEvent(t, noWorkspace.Session(), "turn/start", map[string]any{"turn": 1})
	if absent := w.executeAs(t, noWorkspace, []map[string]any{{"path": "a"}}); !absent.IsError {
		t.Fatal("no-workspace call succeeded")
	}
}

func TestDeclaresFilesOutsideTheSessionDirectory(t *testing.T) {
	w := setup(t)
	outside := t.TempDir()
	file := filepath.Join(outside, "report.txt")
	write(t, file, []byte("external report"))
	rel, err := filepath.Rel(w.dir, file)
	if err != nil {
		t.Fatal(err)
	}
	if result := w.execute(t, []map[string]any{{"path": file}, {"path": rel}}); result.IsError {
		t.Fatalf("present failed: %+v", result.Error)
	}
	resolved := realpath(t, file)
	got := deliveries(t, w.owner.Session())
	if len(got) != 1 || !reflect.DeepEqual(got[0].Files, []PresentedFile{{Path: resolved}, {Path: resolved}}) {
		t.Fatalf("deliveries %+v", got)
	}
}

func TestRefusesAFinalSymlinkToAnOrdinaryFile(t *testing.T) {
	w := setup(t)
	write(t, filepath.Join(w.dir, "source"), []byte("source"))
	if err := os.Symlink(filepath.Join(w.dir, "source"), filepath.Join(w.dir, "link")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	result := w.execute(t, []map[string]any{{"path": "link"}})
	if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "FsError", Code: "FS_NOT_REGULAR_FILE"}) {
		t.Fatalf("%+v", result.Error)
	}
}

func TestRefusesAFileReplacedByADirectoryAfterInspection(t *testing.T) {
	w := setup(t)
	write(t, filepath.Join(w.dir, "source"), []byte("source"))
	target, err := w.fs.Resolve(context.Background(), w.dir, dshfs.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	directory, err := w.fs.Stat(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	w.fs.nextStat.Store(directory)
	result := w.execute(t, []map[string]any{{"path": "source"}})
	if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "FsError", Code: "FS_NOT_REGULAR_FILE"}) {
		t.Fatalf("%+v", result.Error)
	}
}
