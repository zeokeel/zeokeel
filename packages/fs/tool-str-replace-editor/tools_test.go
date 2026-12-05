// Port of DSH packages/fs/tool-str-replace-editor/tests/tools.spec.ts.

package toolstrreplaceeditor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	fsobservationpolicy "github.com/zeokeel/zeokeel/packages/fs/fs-observation-policy"
	fssandbox "github.com/zeokeel/zeokeel/packages/fs/fs-sandbox"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

var callNumber atomic.Int64

// testFS wraps the local backend so a case can replace one method, as the
// DSH spec does by assigning `ctx.fs.stat` and friends.
type testFS struct {
	dshfs.FileSystem
	stat      func(ctx context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error)
	listDir   func(ctx context.Context, target dshfs.FsTarget) ([]dshfs.FsDirEntry, error)
	writeText func() error
	mode      sandbox.SandboxMode
}

func (f *testFS) Stat(ctx context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	if f.stat != nil {
		return f.stat(ctx, target)
	}
	return f.FileSystem.Stat(ctx, target)
}

func (f *testFS) ListDir(ctx context.Context, target dshfs.FsTarget) ([]dshfs.FsDirEntry, error) {
	if f.listDir != nil {
		return f.listDir(ctx, target)
	}
	return f.FileSystem.ListDir(ctx, target)
}

func (f *testFS) WriteText(ctx context.Context, target dshfs.FsTarget, content string, expected *dshfs.FsWriteIntent, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
	if f.writeText != nil {
		return dshfs.FsWriteOutcome{}, f.writeText()
	}
	return f.FileSystem.WriteText(ctx, target, content, expected, policy)
}

func (f *testFS) SandboxMode() sandbox.SandboxMode {
	if f.mode != "" {
		return f.mode
	}
	return f.FileSystem.SandboxMode()
}

type localPlugin struct {
	root string
	fs   *testFS
}

func (*localPlugin) Name() string { return "test-local-fs" }

func (p *localPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local, err := fslocal.NewLocalFileSystem(ctx, fslocal.Config{Cwd: p.root, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		return err
	}
	p.fs = &testFS{FileSystem: local}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(p.fs))
	return err
}

type fixture struct {
	ctx   cordis.Context
	root  string
	fiber *cordis.Fiber
	owner agent.Agent
	fs    *testFS
	svc   *tools.ToolsService
}

type setupOptions struct {
	fsPolicy    bool
	sandboxMode sandbox.SandboxMode
	root        string
}

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func base(t *testing.T, root string) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sp.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	return ctx
}

func setup(t *testing.T, config map[string]any, options setupOptions) *fixture {
	t.Helper()
	root := options.root
	if root == "" {
		root = t.TempDir()
	}
	ctx := base(t, root)
	f := &fixture{ctx: ctx, root: root}
	if options.sandboxMode == "" {
		local := &localPlugin{root: root}
		mount(t, ctx, local, nil)
		f.fs = local.fs
	} else {
		mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": options.sandboxMode, "workspaceRoot": root})
		mount(t, ctx, fssandbox.Plugin{}, map[string]any{"cwd": root})
	}
	if options.fsPolicy {
		mount(t, ctx, fsobservationpolicy.Plugin{}, nil)
	}
	if config == nil {
		config = map[string]any{}
	}
	f.fiber = mount(t, ctx, &Plugin{}, config)
	f.svc, _ = cordis.Get(ctx, tools.Key)
	id := session.SessionID(fmt.Sprintf("str-replace-editor-owner-%d", callNumber.Load()))
	s, err := session.NewSession(id, nil, &session.SessionHeader{Version: session.SessionFormatVersion, ID: id, Cwd: root}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.owner = agenttest.WithSession(ctx, s)
	return f
}

func (f *fixture) call(t *testing.T, owner agent.Agent, args any) tools.ToolExecutionResult {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("str-replace-editor-%d", callNumber.Add(1))
	batch, err := f.svc.Execute(tools.ToolBatchInput{
		Signal: context.Background(),
		Agent:  owner,
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(id), Name: "str_replace_editor", Arguments: string(encoded)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return batch.Results[0].Result
}

func text(result tools.ToolExecutionResult) string {
	var out strings.Builder
	for _, block := range result.Content {
		if block.Type == "text" {
			out.WriteString(block.Text)
		}
	}
	return out.String()
}

func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

func code(result tools.ToolExecutionResult) string { return info(result).Code }

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

type obj = map[string]any

func marshal(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func present(t *testing.T, definition *tools.ToolDefinition, args any) string {
	t.Helper()
	encoded, _ := json.Marshal(args)
	return marshal(t, definition.PresentCall(encoded))
}

func TestRegistersTheStandaloneSchemaAndConfigurableDescription(t *testing.T) {
	f := setup(t, obj{"description": "custom editor description"}, setupOptions{})
	all, err := f.svc.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Name != "str_replace_editor" || all[0].Description != "custom editor description" {
		t.Fatal(all)
	}
	var schema struct {
		Properties map[string]struct {
			OneOf []struct {
				Type  string `json:"type"`
				Items *struct {
					Type string `json:"type"`
				} `json:"items"`
			} `json:"oneOf"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(all[0].Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties["replace_all"]; ok {
		t.Fatal("replace_all present")
	}
	types := func(name string) []string {
		var out []string
		for _, option := range schema.Properties[name].OneOf {
			out = append(out, option.Type)
		}
		return out
	}
	for name, want := range map[string][]string{
		"file_text": {"string", "null"}, "insert_line": {"integer", "null"}, "new_str": {"string", "null"},
		"old_str": {"string", "null"}, "view_range": {"array", "null"},
	} {
		if got := types(name); !reflect.DeepEqual(got, want) {
			t.Fatal(name, got)
		}
	}
	if schema.Properties["view_range"].OneOf[0].Items.Type != "integer" {
		t.Fatal("view_range items")
	}
	definition := all[0]
	cases := []struct {
		args any
		want string
	}{
		{obj{"command": "view", "path": "/workspace/a.txt", "file_text": nil, "insert_line": nil, "new_str": nil, "old_str": nil, "view_range": nil},
			`{"card":"generic","title":"view /workspace/a.txt","kind":"read","locations":[{"path":"/workspace/a.txt"}]}`},
		{obj{"command": "create", "path": "/workspace/a.txt", "file_text": "hello", "insert_line": nil, "new_str": nil, "old_str": nil, "view_range": nil},
			`{"card":"diff","title":"create /workspace/a.txt","diffs":[{"path":"/workspace/a.txt","oldText":null,"newText":"hello"}],"locations":[{"path":"/workspace/a.txt"}]}`},
		{obj{"command": "str_replace", "path": "/workspace/a.txt", "old_str": "old", "new_str": "new", "file_text": nil, "insert_line": nil, "view_range": nil},
			`{"card":"diff","title":"str_replace /workspace/a.txt","diffs":[{"path":"/workspace/a.txt","oldText":"old","newText":"new"}],"locations":[{"path":"/workspace/a.txt"}]}`},
		{obj{"command": "insert", "path": "/workspace/a.txt", "insert_line": nil, "new_str": "x"},
			`{"card":"generic","title":"insert /workspace/a.txt","kind":"edit","locations":[{"path":"/workspace/a.txt"}]}`},
		{obj{"command": "insert", "path": "/workspace/a.txt", "insert_line": 0, "new_str": "x", "file_text": nil, "old_str": nil, "view_range": nil},
			`{"card":"generic","title":"insert /workspace/a.txt","kind":"edit","locations":[{"path":"/workspace/a.txt","line":1}]}`},
		{obj{"command": "create", "path": "/workspace/empty.txt"},
			`{"card":"diff","title":"create /workspace/empty.txt","diffs":[{"path":"/workspace/empty.txt","oldText":null,"newText":""}],"locations":[{"path":"/workspace/empty.txt"}]}`},
		{obj{"command": "str_replace", "path": "/workspace/a.txt"},
			`{"card":"diff","title":"str_replace /workspace/a.txt","diffs":[{"path":"/workspace/a.txt","oldText":null,"newText":""}],"locations":[{"path":"/workspace/a.txt"}]}`},
		{obj{"command": "insert", "path": "/workspace/a.txt"},
			`{"card":"generic","title":"insert /workspace/a.txt","kind":"edit","locations":[{"path":"/workspace/a.txt"}]}`},
	}
	for _, c := range cases {
		if got := present(t, definition, c.args); got != c.want {
			t.Fatalf("%v\n got %s\nwant %s", c.args, got, c.want)
		}
	}
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if all, _ := f.svc.GetAll(nil); len(all) != 0 {
		t.Fatal(all)
	}
	if got, _ := f.svc.Get("str_replace_editor", nil); got != nil {
		t.Fatal("still registered")
	}
}

func TestCreatesViewsReplacesAndInsertsWithCanonicalOutput(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	sample := filepath.Join(f.root, "sample.txt")
	if got := text(f.call(t, f.owner, obj{"command": "create", "path": sample, "file_text": "one\ntwo\nthree\n", "insert_line": nil, "new_str": nil, "old_str": nil, "view_range": nil})); got != "New file created successfully at: "+sample {
		t.Fatal(got)
	}
	if got := text(f.call(t, f.owner, obj{"command": "view", "path": sample, "file_text": nil, "insert_line": nil, "new_str": nil, "old_str": nil, "view_range": nil})); !strings.Contains(got, "     2  two") {
		t.Fatal(got)
	}
	want := strings.Join([]string{
		"Here's the content of " + sample + " with line numbers (which has a total of 4 lines) with view_range=[2, -1]:",
		"     2  two", "     3  three", "     4  ", "",
	}, "\n")
	if got := text(f.call(t, f.owner, obj{"command": "view", "path": sample, "view_range": []int{2, -1}})); got != want {
		t.Fatalf("%q", got)
	}
	edited := "The file " + sample + " has been edited successfully."
	if got := text(f.call(t, f.owner, obj{"command": "str_replace", "path": sample, "old_str": "two", "new_str": "TWO", "file_text": nil, "insert_line": nil, "view_range": nil})); got != edited {
		t.Fatal(got)
	}
	if got := text(f.call(t, f.owner, obj{"command": "str_replace", "path": sample, "old_str": "TWO"})); got != edited {
		t.Fatal(got)
	}
	if got := text(f.call(t, f.owner, obj{"command": "insert", "path": sample, "insert_line": 1, "new_str": "between", "file_text": nil, "old_str": nil, "view_range": nil})); got != edited {
		t.Fatal(got)
	}
	if got := readFile(t, sample); got != "one\nbetween\n\nthree\n" {
		t.Fatalf("%q", got)
	}
}

func TestFailedViewRecordsAbsenceSoCreateCanRecover(t *testing.T) {
	f := setup(t, nil, setupOptions{fsPolicy: true})
	sample := filepath.Join(f.root, "deleted.txt")
	writeFile(t, sample, "original")
	if f.call(t, f.owner, obj{"command": "view", "path": sample}).IsError {
		t.Fatal("view failed")
	}
	if err := os.Remove(sample); err != nil {
		t.Fatal(err)
	}
	if missing := f.call(t, f.owner, obj{"command": "view", "path": sample}); !missing.IsError || code(missing) != "FS_NOT_FOUND" {
		t.Fatal(missing)
	}
	if edit := f.call(t, f.owner, obj{"command": "str_replace", "path": sample, "old_str": "original", "new_str": "edited"}); !edit.IsError || code(edit) != "FS_NOT_FOUND" {
		t.Fatal(edit)
	}
	if created := f.call(t, f.owner, obj{"command": "create", "path": sample, "file_text": "fresh"}); created.IsError {
		t.Fatal(text(created))
	}
	if got := readFile(t, sample); got != "fresh" {
		t.Fatal(got)
	}
}

func TestWritesReplacementTextLiterally(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	sample := filepath.Join(f.root, "literal.txt")
	replacement := "$&|$`|$'|$$"
	writeFile(t, sample, "before OLD after")
	if result := f.call(t, f.owner, obj{"command": "str_replace", "path": sample, "old_str": "OLD", "new_str": replacement}); result.IsError {
		t.Fatal(text(result))
	}
	if got := readFile(t, sample); got != "before "+replacement+" after" {
		t.Fatal(got)
	}
}

func TestListsVisibleEntriesToDepthTwoAndClips(t *testing.T) {
	f := setup(t, obj{"maxOutputChars": 10_000}, setupOptions{})
	dir := filepath.Join(f.root, "dir")
	mkdirAll(t, filepath.Join(dir, "nested", "third"))
	mkdirAll(t, filepath.Join(dir, "node_modules", "pkg"))
	mkdirAll(t, filepath.Join(dir, "node_modules_old"))
	mkdirAll(t, filepath.Join(dir, "__pycache__"))
	mkdirAll(t, filepath.Join(dir, "__pycache__backup"))
	writeFile(t, filepath.Join(dir, "visible.txt"), "ok")
	writeFile(t, filepath.Join(dir, ".hidden"), "hidden")
	writeFile(t, filepath.Join(dir, "nested", "child.txt"), "child")
	writeFile(t, filepath.Join(dir, "nested", "third", "too-deep.txt"), "deep")
	writeFile(t, filepath.Join(dir, "node_modules", "pkg", "index.js"), "hidden dependency")
	writeFile(t, filepath.Join(dir, "node_modules_old", "kept.js"), "visible source")
	writeFile(t, filepath.Join(dir, "__pycache__", "module.pyc"), "cache")
	writeFile(t, filepath.Join(dir, "__pycache__backup", "kept.py"), "visible source")
	local := f.fs.FileSystem
	otherTarget, err := local.Resolve(context.Background(), filepath.Join(dir, "other"), dshfs.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f.fs.listDir = func(ctx context.Context, target dshfs.FsTarget) ([]dshfs.FsDirEntry, error) {
		entries, err := local.ListDir(ctx, target)
		if err != nil || target.DisplayPath != dir {
			return entries, err
		}
		slices.Reverse(entries)
		return append([]dshfs.FsDirEntry{
			{Name: "same-target", Type: "other", Target: otherTarget},
			{Name: "other", Type: "other", Target: otherTarget},
		}, entries...), nil
	}
	listing := text(f.call(t, f.owner, obj{"command": "view", "path": dir}))
	for _, absent := range []string{".hidden", "too-deep.txt", "index.js", "module.pyc"} {
		if strings.Contains(listing, absent) {
			t.Fatal(absent, listing)
		}
	}
	for _, present := range []string{filepath.Join("node_modules_old", "kept.js"), filepath.Join("__pycache__backup", "kept.py")} {
		if !strings.Contains(listing, present) {
			t.Fatal(present, listing)
		}
	}
	wantPrefix := "Here're the files and directories up to 2 levels deep in " + dir + ", excluding hidden items, node_modules, and Python cache directories:\nd\t" + dir + "\n"
	if !strings.HasPrefix(listing, wantPrefix) || !strings.HasSuffix(listing, "\n\n") {
		t.Fatalf("%q", listing)
	}

	clipped := setup(t, obj{"maxOutputChars": 10}, setupOptions{})
	writeFile(t, filepath.Join(clipped.root, "large.txt"), strings.Repeat("x", 100))
	if got := text(clipped.call(t, clipped.owner, obj{"command": "view", "path": filepath.Join(clipped.root, "large.txt")})); !strings.Contains(got, "<response clipped>") {
		t.Fatal(got)
	}
}

func TestClipsAViewWithoutSplittingASurrogatePair(t *testing.T) {
	wide := setup(t, obj{"maxOutputChars": 10_000}, setupOptions{})
	file := filepath.Join(wide.root, "emoji.txt")
	writeFile(t, file, strings.Repeat("😀", 4)+"tail")
	untruncated := text(wide.call(t, wide.owner, obj{"command": "view", "path": file}))
	prefix := untruncated[:strings.Index(untruncated, "😀")]
	// The cap lands on the high surrogate of the first emoji.
	splitAt := utf16Len(prefix) + 1
	clipped := setup(t, obj{"maxOutputChars": splitAt}, setupOptions{root: wide.root})
	rendered := text(clipped.call(t, clipped.owner, obj{"command": "view", "path": file}))
	if !strings.HasPrefix(rendered, prefix+"<response clipped>") {
		t.Fatalf("%q", rendered)
	}
}

func TestMatchesCanonicalEmptyLineRangeAndEndInsertBehavior(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	empty := filepath.Join(f.root, "empty.txt")
	newline := filepath.Join(f.root, "newline.txt")
	plain := filepath.Join(f.root, "plain.txt")
	writeFile(t, empty, "")
	writeFile(t, newline, "\n")
	writeFile(t, plain, "one\ntwo")
	if got := text(f.call(t, f.owner, obj{"command": "view", "path": empty})); !strings.Contains(got, "(which has a total of 1 lines):\n     1  \n") {
		t.Fatal(got)
	}
	if got := text(f.call(t, f.owner, obj{"command": "view", "path": newline})); !strings.Contains(got, "(which has a total of 2 lines):\n     1  \n     2  \n") {
		t.Fatal(got)
	}
	if got := text(f.call(t, f.owner, obj{"command": "view", "path": plain, "view_range": []int{1, 2}})); !strings.Contains(got, "     2  two") {
		t.Fatal(got)
	}
	if got := text(f.call(t, nil, obj{"command": "view", "path": plain})); !strings.Contains(got, "     1  one") {
		t.Fatal(got)
	}
	if result := f.call(t, nil, obj{"command": "create", "path": filepath.Join(f.root, "ownerless.txt"), "file_text": "ownerless"}); result.IsError {
		t.Fatal(text(result))
	}
	f.call(t, f.owner, obj{"command": "insert", "path": plain, "insert_line": 2, "new_str": "three"})
	if got := readFile(t, plain); got != "one\ntwo\nthree" {
		t.Fatalf("%q", got)
	}
	writeFile(t, newline, "one\n")
	f.call(t, f.owner, obj{"command": "insert", "path": newline, "insert_line": 2, "new_str": "three"})
	if got := readFile(t, newline); got != "one\n\nthree" {
		t.Fatalf("%q", got)
	}
}

func TestUsesOldStrOnlyReplacementFailuresAndRejectsRelativePaths(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	ambiguous := filepath.Join(f.root, "ambiguous.txt")
	writeFile(t, ambiguous, "same\nother\nsame")
	missing := f.call(t, f.owner, obj{"command": "str_replace", "path": ambiguous, "old_str": "absent", "new_str": "x"})
	if !missing.IsError || !strings.Contains(text(missing), "old_str `absent` did not appear verbatim in "+ambiguous) || strings.Contains(text(missing), "old_string") {
		t.Fatal(text(missing))
	}
	repeated := f.call(t, f.owner, obj{"command": "str_replace", "path": ambiguous, "old_str": "same", "new_str": "x"})
	if !repeated.IsError || !strings.Contains(text(repeated), "Multiple occurrences of old_str `same` in lines [1, 3]") || strings.Contains(text(repeated), "replace_all") {
		t.Fatal(text(repeated))
	}
	writeFile(t, ambiguous, "alpha\nbeta\nmiddle\nalpha\nbeta")
	if got := text(f.call(t, f.owner, obj{"command": "str_replace", "path": ambiguous, "old_str": "alpha\nbeta", "new_str": "x"})); !strings.Contains(got, "Multiple occurrences of old_str `alpha\nbeta` in lines [1, 4]") {
		t.Fatal(got)
	}
	mixed := filepath.Join(f.root, "mixed-eol.txt")
	writeFile(t, mixed, "alpha\r\nbeta\nmiddle\nalpha\nbeta")
	if result := f.call(t, f.owner, obj{"command": "str_replace", "path": mixed, "old_str": "alpha\r\nbeta", "new_str": "replaced"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := readFile(t, mixed); got != "replaced\nmiddle\nalpha\nbeta" {
		t.Fatalf("%q", got)
	}
	relative := f.call(t, f.owner, obj{"command": "view", "path": "ambiguous.txt"})
	if !relative.IsError || !strings.Contains(text(relative), "is not an absolute path") || info(relative) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatal(relative)
	}
	if got := readFile(t, ambiguous); got != "alpha\nbeta\nmiddle\nalpha\nbeta" {
		t.Fatal(got)
	}
}

func TestReportsInvalidCommandsOrArgumentsWithoutMutatingFiles(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	ambiguous := filepath.Join(f.root, "ambiguous.txt")
	empty := filepath.Join(f.root, "empty.txt")
	trailing := filepath.Join(f.root, "trailing-newline.txt")
	threeLines := filepath.Join(f.root, "three-lines.txt")
	directory := filepath.Join(f.root, "directory")
	writeFile(t, ambiguous, "same same")
	writeFile(t, empty, "")
	writeFile(t, trailing, "one\n")
	writeFile(t, threeLines, "one\ntwo\nthree")
	mkdirAll(t, directory)
	args := tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}
	fsErr := func(code string) tools.ToolErrorInfo { return tools.ToolErrorInfo{Name: "FsError", Code: code} }
	cases := []struct {
		args obj
		info tools.ToolErrorInfo
	}{
		{obj{"command": nil, "path": ambiguous}, args},
		{obj{"command": "view", "path": nil}, args},
		{obj{"command": "view", "path": ""}, args},
		{obj{"command": "view", "path": filepath.Join(f.root, "missing.txt")}, fsErr("FS_NOT_FOUND")},
		{obj{"command": "view", "path": ambiguous, "view_range": []int{1}}, args},
		{obj{"command": "view", "path": ambiguous, "view_range": []int{0, 1}}, args},
		{obj{"command": "view", "path": ambiguous, "view_range": []float64{1.5, 2}}, args},
		{obj{"command": "view", "path": threeLines, "view_range": []int{1, 99}}, args},
		{obj{"command": "view", "path": threeLines, "view_range": []int{2, 1}}, args},
		{obj{"command": "view", "path": directory, "view_range": []int{1, 1}}, args},
		{obj{"command": "create", "path": filepath.Join(f.root, "new.txt")}, args},
		{obj{"command": "create", "path": filepath.Join(f.root, "new.txt"), "file_text": nil}, args},
		{obj{"command": "create", "path": ambiguous, "file_text": "overwrite"}, fsErr("FS_ALREADY_EXISTS")},
		{obj{"command": "str_replace", "path": ambiguous, "new_str": "x"}, args},
		{obj{"command": "str_replace", "path": ambiguous, "old_str": nil, "new_str": "x"}, args},
		{obj{"command": "str_replace", "path": ambiguous, "old_str": "same same", "new_str": nil}, args},
		{obj{"command": "str_replace", "path": ambiguous, "old_str": "", "new_str": "x"}, args},
		{obj{"command": "insert", "path": ambiguous, "new_str": "x"}, args},
		{obj{"command": "insert", "path": ambiguous, "insert_line": nil, "new_str": "x"}, args},
		{obj{"command": "insert", "path": ambiguous, "insert_line": 0, "new_str": nil}, args},
		{obj{"command": "insert", "path": ambiguous, "insert_line": -1, "new_str": "x"}, args},
		{obj{"command": "insert", "path": ambiguous, "insert_line": 1.5, "new_str": "x"}, args},
		{obj{"command": "insert", "path": ambiguous, "insert_line": 99, "new_str": "x"}, args},
		{obj{"command": "insert", "path": empty, "insert_line": 2, "new_str": "x"}, args},
		{obj{"command": "insert", "path": directory, "insert_line": 0, "new_str": "x"}, fsErr("FS_NOT_REGULAR_FILE")},
	}
	for _, c := range cases {
		result := f.call(t, f.owner, c.args)
		if !result.IsError || info(result) != c.info {
			t.Fatalf("%v: %+v %s", c.args, info(result), text(result))
		}
	}
	if got := readFile(t, ambiguous); got != "same same" {
		t.Fatal(got)
	}
	f.fs.stat = func(context.Context, dshfs.FsTarget) (*dshfs.FsInfo, error) {
		return &dshfs.FsInfo{Version: "special", Type: "other"}, nil
	}
	special := filepath.Join(f.root, "special")
	for _, args := range []obj{
		{"command": "view", "path": special},
		{"command": "str_replace", "path": special, "old_str": "x", "new_str": "y"},
		{"command": "insert", "path": special, "insert_line": 0, "new_str": "x"},
	} {
		if result := f.call(t, f.owner, args); code(result) != "FS_NOT_REGULAR_FILE" {
			t.Fatal(args, info(result))
		}
	}
}

func TestDelegatesReadBeforeEditDecisionsToFsObservationPolicy(t *testing.T) {
	f := setup(t, nil, setupOptions{fsPolicy: true})
	existing := filepath.Join(f.root, "existing.txt")
	created := filepath.Join(f.root, "created.txt")
	writeFile(t, existing, "before")
	if blind := f.call(t, f.owner, obj{"command": "str_replace", "path": existing, "old_str": "before", "new_str": "after"}); code(blind) != "FS_NOT_OBSERVED" {
		t.Fatal(info(blind))
	}
	if got := readFile(t, existing); got != "before" {
		t.Fatal(got)
	}
	f.call(t, f.owner, obj{"command": "view", "path": existing})
	if result := f.call(t, f.owner, obj{"command": "str_replace", "path": existing, "old_str": "before", "new_str": "after"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := readFile(t, existing); got != "after" {
		t.Fatal(got)
	}
	if result := f.call(t, f.owner, obj{"command": "insert", "path": existing, "insert_line": 1, "new_str": "tail"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := readFile(t, existing); got != "after\ntail" {
		t.Fatal(got)
	}
	if result := f.call(t, f.owner, obj{"command": "create", "path": created, "file_text": "new"}); result.IsError {
		t.Fatal(text(result))
	}
	if got := readFile(t, created); got != "new" {
		t.Fatal(got)
	}
}

func TestPassesTheSessionSandboxPolicyToEveryMutation(t *testing.T) {
	f := setup(t, nil, setupOptions{sandboxMode: sandbox.ModeReadOnly})
	result := f.call(t, f.owner, obj{"command": "create", "path": filepath.Join(f.root, "blocked.txt"), "file_text": "blocked"})
	if code(result) != "FS_SANDBOX_DENIED" || !strings.Contains(text(result), "[sandbox: file access denied under read-only mode]") {
		t.Fatal(info(result), text(result))
	}
	if ownerless := f.call(t, nil, obj{"command": "create", "path": filepath.Join(f.root, "ownerless-blocked.txt"), "file_text": "blocked"}); code(ownerless) != "FS_SANDBOX_DENIED" {
		t.Fatal(info(ownerless))
	}
}

func TestPreservesTabsOutsideTheEditedRegion(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	path := filepath.Join(f.root, "Makefile")
	writeFile(t, path, "target:\n\told\nremove\n")
	if got := text(f.call(t, f.owner, obj{"command": "view", "path": path})); !strings.Contains(got, "     2  \told") {
		t.Fatal(got)
	}
	f.call(t, f.owner, obj{"command": "str_replace", "path": path, "old_str": "\told", "new_str": "\tnew"})
	f.call(t, f.owner, obj{"command": "str_replace", "path": path, "old_str": "remove\n"})
	f.call(t, f.owner, obj{"command": "insert", "path": path, "insert_line": 1, "new_str": "\tkept"})
	if got := readFile(t, path); got != "target:\n\tkept\n\tnew\n" {
		t.Fatalf("%q", got)
	}
}

func TestReportsMissingSandboxPolicyCompositionDuringStartup(t *testing.T) {
	root := t.TempDir()
	ctx := base(t, root)
	local := &localPlugin{root: root}
	mount(t, ctx, local, nil)
	local.fs.mode = sandbox.ModeReadOnly
	fiber, err := ctx.Plugin(&Plugin{}, map[string]any{})
	if err == nil {
		err = fiber.Error()
	}
	if err == nil || !strings.Contains(err.Error(), "the mounted filesystem confines but ctx.sandboxPolicy is missing") {
		t.Fatal(err)
	}
}

func TestReportsAFileCreatedAfterTheAbsenceCheckAsAlreadyExists(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	path := filepath.Join(f.root, "raced.txt")
	writeFile(t, path, "concurrent")
	var first atomic.Bool
	first.Store(true)
	local := f.fs.FileSystem
	f.fs.stat = func(ctx context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
		if !first.Swap(false) {
			return local.Stat(ctx, target)
		}
		return nil, nil
	}
	// The bare provider writes unconditionally; the guarded default
	// (`createIfAbsent`) must report the concurrent file.
	result := f.call(t, f.owner, obj{"command": "create", "path": path, "file_text": "mine"})
	if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "FsError", Code: "FS_ALREADY_EXISTS"}) || !strings.Contains(text(result), "File already exists at: "+path) {
		t.Fatal(info(result), text(result))
	}
	if got := readFile(t, path); got != "concurrent" {
		t.Fatal(got)
	}
}

func TestMapsUnexpectedBackendWriteFailuresForReplaceAndInsert(t *testing.T) {
	f := setup(t, nil, setupOptions{})
	path := filepath.Join(f.root, "backend-error.txt")
	writeFile(t, path, "old\n")
	f.fs.writeText = func() error { return errors.New("backend write failed") }
	for _, args := range []obj{
		{"command": "str_replace", "path": path, "old_str": "old", "new_str": "new"},
		{"command": "insert", "path": path, "insert_line": 1, "new_str": "new"},
	} {
		if result := f.call(t, f.owner, args); !result.IsError || !strings.Contains(text(result), "backend write failed") {
			t.Fatal(text(result))
		}
	}
}

func TestRejectsInvalidPluginConfig(t *testing.T) {
	for config, message := range map[string]map[string]any{
		"maxOutputChars must be a positive safe integer": {"maxOutputChars": 0},
		"description must be non-empty":                  {"description": " "},
	} {
		err := (&Plugin{}).Activate(cordis.Root(), message)
		if err == nil || !strings.Contains(err.Error(), config) {
			t.Fatal(err)
		}
	}
}
