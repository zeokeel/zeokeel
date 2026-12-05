// Port of DSH packages/fs/tool-fs/tests/tools.spec.ts: consumer API tests
// over a fake provider and the real policy collaborator — schemas,
// validation, formatting, typed errors, intent dispatch, observation-driven
// authorization, presentation, read caps, and sandbox escalation.

package toolfs

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

const workDir = "/work"

func setupFake(t *testing.T, config map[string]any) (*env, *fakeFs) {
	t.Helper()
	fs := newFakeFs()
	e := base(t, nil).withFs(fs, workDir).policy().toolfs(config)
	return e, fs
}

func TestRegistrationOmitsDisabledToolsAndGuidance(t *testing.T) {
	cases := []struct {
		config   map[string]any
		tools    []string
		excluded string
	}{
		{map[string]any{"read": false}, []string{"apply_patch", "edit", "write"}, "read"},
		{map[string]any{"write": false}, []string{"apply_patch", "edit", "read"}, "write"},
		{map[string]any{"edit": false}, []string{"read", "write"}, "edit"},
		{map[string]any{"applyPatch": false}, []string{"edit", "read", "write"}, "apply_patch"},
		{map[string]any{"edit": false, "applyPatch": true}, []string{"apply_patch", "read", "write"}, "edit"},
		{map[string]any{"read": false, "readImage": false, "write": false, "edit": false}, []string{}, "read"},
	}
	for _, c := range cases {
		e, _ := setupFake(t, c.config)
		names := e.toolNames()
		slices.Sort(names)
		if !reflect.DeepEqual(names, c.tools) {
			t.Fatalf("%v: tools %v", c.config, names)
		}
		assembly, err := e.prompt.Assemble(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		sections := []string{}
		for _, section := range assembly.Sections {
			if strings.HasPrefix(section.Name, "tool:") {
				sections = append(sections, section.Name)
			}
		}
		slices.Sort(sections)
		want := []string{}
		for _, name := range c.tools {
			want = append(want, "tool:"+name)
		}
		if !reflect.DeepEqual(sections, want) {
			t.Fatalf("%v: sections %v", c.config, sections)
		}
		if !e.call(nil, c.excluded, map[string]any{"file_path": "a.txt"}).IsError {
			t.Fatalf("%v: %s must be unavailable", c.config, c.excluded)
		}
	}
}

func TestRejectsNonBooleanSwitchesAtConfigurationParsing(t *testing.T) {
	for _, config := range []map[string]any{{"read": "false"}, {"readImage": 1}, {"write": []any{}}, {"edit": map[string]any{}}, {"applyPatch": "true"}} {
		fs := newFakeFs()
		e := base(t, nil).withFs(fs, workDir)
		if _, err := mountErr(e.root, &Plugin{}, config); err == nil {
			t.Fatalf("%v must be rejected", config)
		}
	}
}

func TestRegistersAllFourToolsAndApplyPatchFollowsEdit(t *testing.T) {
	e, _ := setupFake(t, nil)
	names := e.toolNames()
	slices.Sort(names)
	if !reflect.DeepEqual(names, []string{"apply_patch", "edit", "read", "write"}) {
		t.Fatal(names)
	}
}

func TestRequestsFilePathBeforeContentFields(t *testing.T) {
	e, _ := setupFake(t, nil)
	for _, c := range []struct {
		name   string
		fields []string
		hint   string
	}{
		{"write", []string{"content"}, "Provide `file_path` before `content` in the arguments."},
		{"edit", []string{"old_string", "new_string"}, "Provide `file_path` before `old_string` and `new_string` in the arguments."},
	} {
		raw := string(e.definition(c.name).Parameters)
		var schema struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal([]byte(raw), &schema); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(schema.Required, append([]string{"file_path"}, c.fields...)) {
			t.Fatalf("%s required %v", c.name, schema.Required)
		}
		order := []string{"file_path"}
		order = append(order, c.fields...)
		last := -1
		for _, key := range order {
			index := strings.Index(raw, `"`+key+`":{`)
			if index < last {
				t.Fatalf("%s: %s out of order in %s", c.name, key, raw)
			}
			last = index
		}
		if !strings.Contains(string(schema.Properties["file_path"]), c.hint) {
			t.Fatalf("%s hint missing", c.name)
		}
	}
}

func TestDeclaresReadParallelSafeWhileWriteEditStayExclusive(t *testing.T) {
	e, _ := setupFake(t, nil)
	pipeline, err := tools.NewToolExecutionPipeline(e.root, tools.ToolExecutionSource{
		Get: func(name string, _ any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return e.definition(name), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, args, mode string
	}{
		{"read", `{"file_path":"a.txt"}`, tools.ModeParallel},
		{"write", `{"file_path":"a.txt","content":"x"}`, tools.ModeExclusive},
		{"edit", `{"file_path":"a.txt","old_string":"x","new_string":"y"}`, tools.ModeExclusive},
	} {
		mode := pipeline.ExecutionMode(tools.ToolExecutionInput{Signal: context.Background(), CallID: "c", Name: c.name, Arguments: json.RawMessage(c.args)})
		if mode.Kind != c.mode {
			t.Fatalf("%s: %v", c.name, mode)
		}
	}
}

func TestStaysPendingUntilFsExistsAndUnregistersOnDisposal(t *testing.T) {
	e := base(t, map[string]any{})
	fiber, err := e.root.Plugin(&Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() == 0 && len(e.toolNames()) != 0 {
		t.Fatal("must stay pending")
	}
	if len(e.toolNames()) != 0 {
		t.Fatal("no tools without ctx.fs")
	}
	e.withFs(newFakeFs(), workDir).policy()
	if len(e.toolNames()) != 4 {
		t.Fatalf("after fs: %v", e.toolNames())
	}
	sectionNames := func() []string {
		assembly, err := e.prompt.Assemble(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, section := range assembly.Sections {
			if !section.Retire {
				names = append(names, section.Name)
			}
		}
		slices.Sort(names)
		return names
	}
	if got := sectionNames(); !reflect.DeepEqual(got, []string{"deployment:persona-prefix", "deployment:persona-suffix", "harness:identity", "tool:apply_patch", "tool:edit", "tool:read", "tool:write"}) {
		t.Fatal(got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(e.toolNames()) != 0 {
		t.Fatal("disposal must withdraw schemas")
	}
	if got := sectionNames(); !reflect.DeepEqual(got, []string{"deployment:persona-prefix", "deployment:persona-suffix", "harness:identity"}) {
		t.Fatal(got)
	}
}

func TestReadFormatsLineNumberedContentWithAFooter(t *testing.T) {
	e, fs := setupFake(t, nil)
	fs.set("a.txt", "hello\nworld")
	result := e.call(nil, "read", map[string]any{"file_path": "a.txt"})
	if result.IsError {
		t.Fatal(text(result))
	}
	sameJSON(t, result.Value, `{"path":"/abs/a.txt","offset":1,"lines":[{"number":1,"text":"hello"},{"number":2,"text":"world"}],"totalLines":2}`)
	if got := text(result); got != "<path>/abs/a.txt</path>\n<type>file</type>\n<content>\n1: hello\n2: world\n\n(End of file - total 2 lines)\n</content>" {
		t.Fatalf("%q", got)
	}
}

func TestReadEmptyFileReturnsExplicitEmptyWindow(t *testing.T) {
	e, fs := setupFake(t, nil)
	fs.set("empty.txt", "")
	result := e.call(nil, "read", map[string]any{"file_path": "empty.txt"})
	if string(result.Value) != `{"path":"/abs/empty.txt","offset":1,"lines":[],"totalLines":0}` {
		t.Fatalf("%s", result.Value)
	}
	if !strings.Contains(text(result), "(End of file - total 0 lines)") {
		t.Fatal(text(result))
	}
}

func TestReadArgumentValidation(t *testing.T) {
	e, _ := setupFake(t, nil)
	for _, c := range []struct {
		args string
		want string
	}{
		{`{"file_path":"a.txt","offset":0}`, "offset must be a positive integer"},
		{`{"file_path":"a.txt","offset":1.5}`, "must be a positive integer"},
		{`{"file_path":"a.txt","limit":0}`, "must be a positive integer"},
		{`{"file_path":"a.txt","limit":-3}`, "must be a positive integer"},
		{`{"file_path":"a.txt","limit":99999}`, "less than or equal to 2000"},
		{`{"file_path":"   "}`, "file_path must be a non-empty string"},
	} {
		result := e.call(nil, "read", c.args)
		if !result.IsError || !strings.Contains(text(result), c.want) {
			t.Fatalf("%s: %s", c.args, text(result))
		}
		if info(result) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
			t.Fatalf("%s: %+v", c.args, info(result))
		}
	}
}

func TestReadRecordsObservedStateSoAFollowUpEditIsAuthorized(t *testing.T) {
	e, fs := setupFake(t, nil)
	agent := e.agent(workDir)
	fs.set("a.txt", "hello")
	if e.call(agent, "read", map[string]any{"file_path": "a.txt"}).IsError {
		t.Fatal("read failed")
	}
	edited := e.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "hello", "new_string": "bye"})
	if edited.IsError {
		t.Fatal(text(edited))
	}
	if len(fs.editIntents) != 1 || fs.editIntents[0] == nil || *fs.editIntents[0] != "v1" {
		t.Fatalf("%v", fs.editIntents)
	}
}

func TestReadFailures(t *testing.T) {
	e, fs := setupFake(t, nil)
	if got := code(e.call(nil, "read", map[string]any{"file_path": "missing.txt"})); got != "FS_NOT_FOUND" {
		t.Fatal(got)
	}
	fs.set("d", "")
	fs.statFn = func(dshfs.FsTarget) (*dshfs.FsInfo, error) {
		return &dshfs.FsInfo{Version: "v1", Type: "directory"}, nil
	}
	if got := code(e.call(nil, "read", map[string]any{"file_path": "d"})); got != "FS_NOT_REGULAR_FILE" {
		t.Fatal(got)
	}
}

func TestReadStreamsLargeOrSizelessFiles(t *testing.T) {
	e, fs := setupFake(t, nil)
	fs.set("big.txt", "alpha\nbeta")
	size := int64(STREAM_MIN_SIZE)
	fs.statFn = func(dshfs.FsTarget) (*dshfs.FsInfo, error) {
		return &dshfs.FsInfo{Version: "v1", Type: "file", Size: &size}, nil
	}
	result := e.call(nil, "read", map[string]any{"file_path": "big.txt"})
	if result.IsError || !strings.Contains(text(result), "1: alpha") || fs.streamCalls != 1 || fs.readCalls != 0 {
		t.Fatalf("%s stream=%d read=%d", text(result), fs.streamCalls, fs.readCalls)
	}
	fs.statFn = func(dshfs.FsTarget) (*dshfs.FsInfo, error) { return &dshfs.FsInfo{Version: "v1", Type: "file"}, nil }
	if result := e.call(nil, "read", map[string]any{"file_path": "big.txt"}); result.IsError || fs.streamCalls != 2 {
		t.Fatal("size-less files stream")
	}
}

func TestReadSurfacesAByteCappedReadAsATruncatedFooter(t *testing.T) {
	e, fs := setupFake(t, nil)
	fs.set("big.txt", strings.TrimSuffix(strings.Repeat(strings.Repeat("y", 100)+"\n", 2000), "\n"))
	if result := e.call(nil, "read", map[string]any{"file_path": "big.txt"}); !strings.Contains(text(result), "Output capped.") {
		t.Fatal(text(result))
	}
}

func TestReadPresentationMetaAndReadCard(t *testing.T) {
	e, fs := setupFake(t, nil)
	fs.set("a.ts", "const x = 1\nconst y = 2")
	result := e.call(nil, "read", map[string]any{"file_path": "a.ts"})
	if string(result.Meta) != `{"path":"/abs/a.ts","offset":1,"lines":[{"number":1,"text":"const x = 1"},{"number":2,"text":"const y = 2"}],"totalLines":2,"lang":"ts"}` {
		t.Fatalf("%s", result.Meta)
	}
	view := e.definition("read").PresentResult(json.RawMessage(`{"file_path":"a.ts"}`), tools.ToolResult{Content: result.Content, IsError: false, Meta: result.Meta})
	if got := toJSON(t, view); got != `{"card":"read","path":"/abs/a.ts","offset":1,"lines":[{"number":1,"text":"const x = 1"},{"number":2,"text":"const y = 2"}],"totalLines":2,"lang":"ts","content":[{"type":"text","text":"1: const x = 1\n2: const y = 2\n\n(End of file - total 2 lines)"}]}` {
		t.Fatal(got)
	}
	fs.set("notes", "plain")
	if result := e.call(nil, "read", map[string]any{"file_path": "notes"}); string(result.Meta) != `{"path":"/abs/notes","offset":1,"lines":[{"number":1,"text":"plain"}],"totalLines":1}` {
		t.Fatalf("%s", result.Meta)
	}
}

func TestFormatReadOutputFooterVariants(t *testing.T) {
	base := FileReadOutcome{Offset: 1, Lines: []FileTextLine{{1, "x"}}, TotalLines: 1}
	capped := base
	capped.TotalLines, capped.TruncatedByBytes = 99, true
	if !strings.Contains(FormatReadOutput("/f", capped), "(Output capped. Showing lines 1-1. Use offset=2 to continue.)") {
		t.Fatal("capped")
	}
	more := base
	more.TotalLines = 99
	if !strings.Contains(FormatReadOutput("/f", more), "(Showing lines 1-1 of 99. Use offset=2 to continue.)") {
		t.Fatal("more")
	}
	if !strings.Contains(FormatReadOutput("/f", base), "(End of file - total 1 lines)") {
		t.Fatal("eof")
	}
	empty := FormatReadOutput("/f", FileReadOutcome{Offset: 1, Lines: nil, TotalLines: 0})
	if !strings.Contains(empty, "(End of file - total 0 lines)") || strings.Contains(empty, ": ") {
		t.Fatal(empty)
	}
}

func TestWriteTool(t *testing.T) {
	e, fs := setupFake(t, nil)
	result := e.call(e.agent(workDir), "write", map[string]any{"file_path": "a.txt", "content": "hi"})
	if result.IsError {
		t.Fatal(text(result))
	}
	if string(result.Value) != `{"path":"/abs/a.txt","operation":"create","before":null,"after":"hi"}` {
		t.Fatalf("%s", result.Value)
	}
	if !strings.Contains(text(result), "Created file") || len(fs.writeIntents) != 1 || fs.writeIntents[0] == nil || fs.writeIntents[0].Kind != "createIfAbsent" {
		t.Fatalf("%s %v", text(result), fs.writeIntents)
	}
	blank := e.call(nil, "write", map[string]any{"file_path": "   ", "content": "hi"})
	if !blank.IsError || !strings.Contains(text(blank), "file_path must be a non-empty string") || info(blank) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatal(text(blank))
	}
	fs.rejectWith = dshfs.NewFsError("blocked", "FS_STALE_VERSION", nil)
	stale := e.call(nil, "write", map[string]any{"file_path": "a.txt", "content": "hi"})
	if !stale.IsError || info(stale) != (tools.ToolErrorInfo{Name: "FsError", Code: "FS_STALE_VERSION"}) || !strings.Contains(text(stale), "re-read the file, then retry") {
		t.Fatalf("%s %+v", text(stale), info(stale))
	}
}

func TestEditTool(t *testing.T) {
	e, fs := setupFake(t, nil)
	agent := e.agent(workDir)
	fs.set("a.txt", "a")
	e.call(agent, "read", map[string]any{"file_path": "a.txt"})
	result := e.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "a", "new_string": "b"})
	if string(result.Value) != `{"path":"/abs/a.txt","before":"a","after":"b"}` || text(result) != "The file /abs/a.txt has been updated successfully." {
		t.Fatalf("%s %s", result.Value, text(result))
	}
	fs.set("all.txt", "a a a")
	e.call(agent, "read", map[string]any{"file_path": "all.txt"})
	all := e.call(agent, "edit", map[string]any{"file_path": "all.txt", "old_string": "a", "new_string": "b", "replace_all": true})
	if text(all) != "The file /abs/all.txt has been updated. All occurrences were successfully replaced." {
		t.Fatal(text(all))
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"file_path": "a.txt", "old_string": "x", "new_string": "x"}, "must differ"},
		{map[string]any{"file_path": "a.txt", "old_string": "", "new_string": "x"}, "old_string must be a non-empty string"},
		{map[string]any{"file_path": "  ", "old_string": "a", "new_string": "b"}, "file_path must be a non-empty string"},
	} {
		result := e.call(nil, "edit", c.args)
		if !result.IsError || !strings.Contains(text(result), c.want) || info(result) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
			t.Fatalf("%v: %s", c.args, text(result))
		}
	}
	fs.set("unread.txt", "hello")
	if got := code(e.call(e.agent(workDir), "edit", map[string]any{"file_path": "unread.txt", "old_string": "a", "new_string": "b"})); got != "FS_NOT_OBSERVED" {
		t.Fatal(got)
	}
}

func TestPresentCallViews(t *testing.T) {
	e, _ := setupFake(t, nil)
	present := func(name, args string) any {
		return e.definition(name).PresentCall(json.RawMessage(args))
	}
	for _, c := range []struct{ name, args, want string }{
		{"read", `{"file_path":"src/a.ts","offset":12,"limit":40}`, `{"card":"generic","title":"Read src/a.ts (12 - 51)","kind":"read","locations":[{"path":"src/a.ts","line":12}]}`},
		{"read", `{"file_path":"a.txt"}`, `{"card":"generic","title":"Read a.txt","kind":"read","locations":[{"path":"a.txt","line":1}]}`},
		{"read", `{"file_path":"a.txt","offset":5}`, `{"card":"generic","title":"Read a.txt (from line 5)","kind":"read","locations":[{"path":"a.txt","line":5}]}`},
		{"read", `{"file_path":"a.txt","limit":10}`, `{"card":"generic","title":"Read a.txt (1 - 10)","kind":"read","locations":[{"path":"a.txt","line":1}]}`},
		{"write", `{"file_path":"out.txt","content":"hello"}`, `{"card":"diff","title":"Write out.txt","diffs":[{"path":"out.txt","oldText":null,"newText":"hello"}],"locations":[{"path":"out.txt"}]}`},
		{"edit", `{"file_path":"a.txt","old_string":"","new_string":"seed"}`, `{"card":"diff","title":"Edit a.txt","diffs":[{"path":"a.txt","oldText":null,"newText":"seed"}],"locations":[{"path":"a.txt"}]}`},
	} {
		if got := toJSON(t, present(c.name, c.args)); got != c.want {
			t.Fatalf("%s %s:\n got %s\nwant %s", c.name, c.args, got, c.want)
		}
	}
}

func TestReadPresentResultNarrowing(t *testing.T) {
	e, _ := setupFake(t, nil)
	present := func(args string, result tools.ToolResult) any {
		return e.definition("read").PresentResult(json.RawMessage(args), result)
	}
	meta := json.RawMessage(`{"path":"/tmp/a.ts","offset":1,"lines":[{"number":1,"text":"hello"}],"totalLines":1,"lang":"ts"}`)
	envelope := "<path>/tmp/a.ts</path>\n<type>file</type>\n<content>\n1: hello\n\n(End of file - total 1 lines)\n</content>"
	sameView(t, present(`{"file_path":"a.ts"}`, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock(envelope)}, Meta: meta}),
		`{"card":"read","path":"/tmp/a.ts","offset":1,"lines":[{"number":1,"text":"hello"}],"totalLines":1,"lang":"ts","content":[{"type":"text","text":"1: hello\n\n(End of file - total 1 lines)"}]}`)
	sameView(t, present(`{"file_path":"notes"}`, tools.ToolResult{
		Content: []llm.ContentBlock{llm.TextBlock("<path>/tmp/notes</path>\n<type>file</type>\n<content>\nbody\n</content>")},
		Meta:    json.RawMessage(`{"path":"/tmp/notes","offset":1,"lines":[{"number":1,"text":"body"}],"totalLines":1}`),
	}), `{"card":"read","path":"/tmp/notes","offset":1,"lines":[{"number":1,"text":"body"}],"totalLines":1,"content":[{"type":"text","text":"body"}]}`)
	shortEnvelope := "<path>/tmp/a.ts</path>\n<type>file</type>\n<content>\n1: hello\n</content>"
	for _, result := range []tools.ToolResult{
		{Content: []llm.ContentBlock{llm.TextBlock("malformed replay")}, Meta: meta},
		{Content: []llm.ContentBlock{llm.TextBlock(shortEnvelope)}},
		{Content: []llm.ContentBlock{llm.TextBlock(shortEnvelope)}, Meta: json.RawMessage(`{"path":"/tmp/a.ts","lines":"nope","totalLines":1}`)},
		{Content: []llm.ContentBlock{llm.TextBlock(envelope)}, IsError: true, Meta: meta},
		{Content: []llm.ContentBlock{llm.TextBlock(envelope), llm.TextBlock("second")}, Meta: meta},
		{Content: []llm.ContentBlock{llm.ReasoningBlock(envelope)}, Meta: meta},
	} {
		sameView(t, present(`{"file_path":"a.ts"}`, result), "null")
	}
}

func TestResultTimeContextualDiff(t *testing.T) {
	withContext := "a\nb\nc\nOLD\nd\ne\nf\n"
	hunk := `[{"path":"/abs/a.txt","oldText":"a\nb\nc\nOLD\nd\ne\nf","newText":"a\nb\nc\nNEW\nd\ne\nf"}]`

	t.Run("edit meta and presentResult", func(t *testing.T) {
		e, fs := setupFake(t, nil)
		agent := e.agent(workDir)
		fs.set("a.txt", withContext)
		e.call(agent, "read", map[string]any{"file_path": "a.txt"})
		result := e.call(agent, "edit", map[string]any{"file_path": "a.txt", "old_string": "OLD", "new_string": "NEW"})
		if string(result.Meta) != `{"path":"/abs/a.txt","diffs":`+hunk+`}` {
			t.Fatalf("%s", result.Meta)
		}
		view := e.definition("edit").PresentResult(json.RawMessage(`{"file_path":"a.txt","old_string":"OLD","new_string":"NEW"}`), tools.ToolResult{Content: result.Content, Meta: result.Meta})
		if got := toJSON(t, view); got != `{"card":"diff","title":"Edit a.txt","diffs":`+hunk+`}` {
			t.Fatal(got)
		}
	})

	t.Run("write overwrite", func(t *testing.T) {
		e, fs := setupFake(t, nil)
		agent := e.agent(workDir)
		fs.set("a.txt", withContext)
		e.call(agent, "read", map[string]any{"file_path": "a.txt"})
		result := e.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "a\nb\nc\nNEW\nd\ne\nf\n"})
		if string(result.Meta) != `{"operation":"update","path":"/abs/a.txt","diffs":`+hunk+`}` {
			t.Fatalf("%s", result.Meta)
		}
		view := e.definition("write").PresentResult(json.RawMessage(`{"file_path":"a.txt","content":"x"}`), tools.ToolResult{Content: result.Content, Meta: result.Meta})
		if got := toJSON(t, view); got != `{"card":"diff","title":"Write a.txt","diffs":`+hunk+`}` {
			t.Fatal(got)
		}
	})

	t.Run("write create and identical overwrite fall back to whole-file diffs", func(t *testing.T) {
		e, fs := setupFake(t, nil)
		agent := e.agent(workDir)
		created := e.call(agent, "write", map[string]any{"file_path": "new.txt", "content": "fresh\n"})
		if string(created.Meta) != `{"operation":"create","path":"/abs/new.txt","diffs":[]}` {
			t.Fatalf("%s", created.Meta)
		}
		view := e.definition("write").PresentResult(json.RawMessage(`{"file_path":"new.txt","content":"fresh\n"}`), tools.ToolResult{Meta: created.Meta})
		if got := toJSON(t, view); got != `{"card":"diff","title":"Write new.txt","diffs":[{"path":"/abs/new.txt","oldText":null,"newText":"fresh\n"}]}` {
			t.Fatal(got)
		}
		fs.set("a.txt", "same\n")
		e.call(agent, "read", map[string]any{"file_path": "a.txt"})
		same := e.call(agent, "write", map[string]any{"file_path": "a.txt", "content": "same\n"})
		if string(same.Meta) != `{"operation":"update","path":"/abs/a.txt","diffs":[]}` {
			t.Fatalf("%s", same.Meta)
		}
	})

	t.Run("error and malformed meta", func(t *testing.T) {
		e, _ := setupFake(t, nil)
		errorResult := tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("Error: boom")}, IsError: true}
		if e.definition("edit").PresentResult(json.RawMessage(`{"file_path":"a.txt","old_string":"x","new_string":"y"}`), errorResult) != nil ||
			e.definition("write").PresentResult(json.RawMessage(`{"file_path":"a.txt","content":"y"}`), errorResult) != nil {
			t.Fatal("errors present nothing")
		}
		bad := tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("ok")}, Meta: json.RawMessage(`{"diffs":"nope"}`)}
		if e.definition("edit").PresentResult(json.RawMessage(`{"file_path":"a.txt","old_string":"x","new_string":"y"}`), bad) != nil {
			t.Fatal("edit declines malformed meta")
		}
		if got := toJSON(t, e.definition("write").PresentResult(json.RawMessage(`{"file_path":"a.txt","content":"y"}`), bad)); got != `{"card":"diff","title":"Write a.txt","diffs":[{"path":"a.txt","oldText":null,"newText":"y"}]}` {
			t.Fatal(got)
		}
		for _, meta := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(`[]`)} {
			got := toJSON(t, e.definition("write").PresentResult(json.RawMessage(`{"file_path":"old.txt","content":"old result"}`), tools.ToolResult{Content: []llm.ContentBlock{}, Meta: meta}))
			if got != `{"card":"diff","title":"Write old.txt","diffs":[{"path":"old.txt","oldText":null,"newText":"old result"}]}` {
				t.Fatal(got)
			}
		}
	})

	t.Run("usable process paths under a different display label", func(t *testing.T) {
		e, fs := setupFake(t, nil)
		agent := e.agent(workDir)
		fs.set("note.txt", "initial")
		fs.displayFn = func(path string) string { return "pretty://" + path }
		fs.processFn = func(dshfs.FsTarget) string { return "/execution/current/note.txt" }
		for _, outcome := range []tools.ToolExecutionResult{
			e.call(agent, "read", map[string]any{"file_path": "note.txt"}),
			e.call(agent, "write", map[string]any{"file_path": "note.txt", "content": "written"}),
			e.call(agent, "edit", map[string]any{"file_path": "note.txt", "old_string": "written", "new_string": "edited"}),
		} {
			if outcome.IsError || !strings.Contains(string(outcome.Value), `"path":"/execution/current/note.txt"`) || !strings.Contains(string(outcome.Meta), `"path":"/execution/current/note.txt"`) {
				t.Fatalf("%s %s %s", text(outcome), outcome.Value, outcome.Meta)
			}
		}
		if content, _ := fs.get("note.txt"); content != "edited" {
			t.Fatal(content)
		}
	})
}

func TestReadCapsArePluginConfig(t *testing.T) {
	e, fs := setupFake(t, map[string]any{"readLimit": 2})
	fs.set("a.txt", "one\ntwo\nthree\nfour")
	if result := e.call(nil, "read", map[string]any{"file_path": "a.txt"}); !strings.Contains(text(result), "(Showing lines 1-2 of 4. Use offset=3 to continue.)") {
		t.Fatal(text(result))
	}
	overCap := e.call(nil, "read", map[string]any{"file_path": "a.txt", "limit": 3})
	if !overCap.IsError || !strings.Contains(text(overCap), "less than or equal to 2") {
		t.Fatal(text(overCap))
	}
	if !strings.Contains(string(e.definition("read").Parameters), "Defaults to 2.") {
		t.Fatal("schema names the configured limit")
	}

	e, fs = setupFake(t, map[string]any{"readMaxLineLength": 4})
	fs.set("a.txt", "abcdefgh")
	if result := e.call(nil, "read", map[string]any{"file_path": "a.txt"}); !strings.Contains(text(result), "1: abcd... (line truncated to 4 chars)") {
		t.Fatal(text(result))
	}

	e, fs = setupFake(t, map[string]any{"readMaxBytes": 9})
	fs.set("a.txt", "aaaa\nbbbb\ncccc")
	result := e.call(nil, "read", map[string]any{"file_path": "a.txt"})
	if result.IsError || !strings.Contains(string(result.Value), `"totalLines":3`) || !strings.Contains(text(result), "Output capped.") || strings.Contains(text(result), "cccc") {
		t.Fatal(text(result))
	}

	e, fs = setupFake(t, map[string]any{"readStreamMinSize": 5})
	fs.set("a.txt", "alpha\nbeta")
	if result := e.call(nil, "read", map[string]any{"file_path": "a.txt"}); result.IsError || fs.streamCalls != 1 || fs.readCalls != 0 {
		t.Fatal("configured threshold streams")
	}

	for _, c := range []struct {
		name   string
		config map[string]any
	}{
		{"readLimit", map[string]any{"readLimit": 0}},
		{"readLimit", map[string]any{"readLimit": 2.5}},
		{"readMaxLineLength", map[string]any{"readMaxLineLength": -1}},
		{"readStreamMinSize", map[string]any{"readStreamMinSize": 0}},
	} {
		e := base(t, nil).withFs(newFakeFs(), workDir)
		_, err := mountErr(e.root, &Plugin{}, c.config)
		if err == nil || !strings.Contains(err.Error(), "tool-fs: "+c.name+" must be a positive integer") {
			t.Fatalf("%v: %v", c.config, err)
		}
	}
}

// escalation fixtures (DSH `setupConfining` / `escalationAgent`).

type approvalAnswer struct {
	mu      sync.Mutex
	outcome userapproval.ApprovalOutcome
	asked   int
}

func setupConfining(t *testing.T, approval bool) (*env, *fakeFs, *approvalAnswer) {
	t.Helper()
	fs := newFakeFs()
	fs.mode = sandbox.ModeWorkspaceWrite
	e := base(t, nil)
	mount(t, e.root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "workspace-write"})
	e.withFs(fs, workDir).policy()
	answer := &approvalAnswer{outcome: userapproval.OutcomeAllowedOnce}
	if approval {
		mount(t, e.root, &userapproval.Plugin{}, nil)
		if _, err := userapproval.OnRequest(e.root, func(context.Context, userapproval.ApprovalRequestEvent, func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
			answer.mu.Lock()
			defer answer.mu.Unlock()
			answer.asked++
			return answer.outcome, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	e.toolfs(nil)
	return e, fs, answer
}

func (e *env) escalationAgent(mode sandbox.SandboxMode) *agenttest.Stub {
	e.t.Helper()
	agent := e.agent("/session-project")
	if _, err := agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		e.t.Fatal(err)
	}
	if mode != "" {
		if err := sandboxpolicy.SetSandboxMode(agent.Session(), mode); err != nil {
			e.t.Fatal(err)
		}
	}
	return agent
}

func stampedModes(fs *fakeFs) []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := []string{}
	for _, policy := range fs.stamped {
		if policy == nil {
			out = append(out, "<nil>")
			continue
		}
		out = append(out, policy.Mode+"@"+policy.WorkspaceRoot)
	}
	return out
}

func TestSandboxEscalation(t *testing.T) {
	t.Run("fails load without a sandbox-policy resolver", func(t *testing.T) {
		fs := newFakeFs()
		fs.mode = sandbox.ModeWorkspaceWrite
		e := base(t, nil).withFs(fs, workDir)
		_, err := mountErr(e.root, &Plugin{}, nil)
		if err == nil || !strings.HasSuffix(err.Error(), "tool-fs: the mounted filesystem confines but ctx.sandboxPolicy is missing") {
			t.Fatal(err)
		}
	})

	t.Run("advertisement", func(t *testing.T) {
		bare, _ := setupFake(t, nil)
		confining, _, _ := setupConfining(t, false)
		for _, name := range []string{"write", "edit", "apply_patch"} {
			if strings.Contains(string(bare.definition(name).Parameters), "sandbox_permissions") {
				t.Fatalf("%s advertises escalation without a confining backend", name)
			}
			if !strings.Contains(string(confining.definition(name).Parameters), `"enum":["workspace-write","danger-full-access"]`) ||
				!strings.Contains(string(confining.definition(name).Parameters), `"justification"`) {
				t.Fatalf("%s: %s", name, confining.definition(name).Parameters)
			}
		}
	})

	t.Run("stamps standing modes", func(t *testing.T) {
		e, fs, _ := setupConfining(t, false)
		e.call(e.escalationAgent(""), "write", map[string]any{"file_path": "a.txt", "content": "x"})
		e.call(e.escalationAgent(sandbox.ModeReadOnly), "write", map[string]any{"file_path": "b.txt", "content": "x"})
		if got := stampedModes(fs); !reflect.DeepEqual(got, []string{"workspace-write@/session-project", "read-only@/session-project"}) {
			t.Fatal(got)
		}
		if fs.stamped[0].SessionID == "" {
			t.Fatal("session id stamped")
		}
	})

	t.Run("denial maps to the shared marker", func(t *testing.T) {
		e, fs, _ := setupConfining(t, false)
		fs.rejectWith = dshfs.NewFsError("denied", "FS_SANDBOX_DENIED", nil)
		result := e.call(e.escalationAgent(""), "write", map[string]any{"file_path": "a.txt", "content": "x"})
		if !result.IsError || text(result) != "Error: [sandbox: file access denied under workspace-write mode]\n[sandbox: escalation available — retry this exact operation once with sandbox_permissions (the narrowest wider mode that suffices) + justification; the approval prompt asks the user]" {
			t.Fatalf("%q", text(result))
		}
		fs.rejectWith = dshfs.NewFsError("boom", "FS_IO_ERROR", nil)
		passthrough := e.call(e.escalationAgent(""), "write", map[string]any{"file_path": "a.txt", "content": "x"})
		if !strings.Contains(text(passthrough), "boom") || strings.Contains(text(passthrough), "[sandbox:") {
			t.Fatal(text(passthrough))
		}
	})

	t.Run("blank reason keeps read-only denial without approval", func(t *testing.T) {
		e, fs, answer := setupConfining(t, true)
		fs.rejectWith = dshfs.NewFsError("denied", "FS_SANDBOX_DENIED", nil)
		result := e.call(e.escalationAgent(sandbox.ModeReadOnly), "write", map[string]any{"file_path": "a.txt", "content": "x", "justification": ""})
		if !strings.Contains(text(result), "[sandbox: file access denied under read-only mode]") || answer.asked != 0 {
			t.Fatal(text(result))
		}
	})

	t.Run("approved escalation stamps the granted mode", func(t *testing.T) {
		e, fs, answer := setupConfining(t, true)
		result := e.call(e.escalationAgent(""), "write", map[string]any{"file_path": "a.txt", "content": "x", "sandbox_permissions": "danger-full-access", "justification": "the test needs it"})
		if result.IsError || answer.asked != 1 {
			t.Fatal(text(result))
		}
		if got := stampedModes(fs); !reflect.DeepEqual(got, []string{"danger-full-access@/session-project"}) {
			t.Fatal(got)
		}
	})

	t.Run("repeated or weaker modes need no approval", func(t *testing.T) {
		for _, mode := range []string{sandbox.ModeWorkspaceWrite, sandbox.ModeDangerFullAccess} {
			e, fs, answer := setupConfining(t, true)
			result := e.call(e.escalationAgent(mode), "write", map[string]any{"file_path": "a.txt", "content": "x", "sandbox_permissions": mode, "justification": "use the current permissions"})
			if result.IsError || answer.asked != 0 || !reflect.DeepEqual(stampedModes(fs), []string{mode + "@/session-project"}) {
				t.Fatal(text(result), stampedModes(fs))
			}
		}
		e, fs, answer := setupConfining(t, true)
		result := e.call(e.escalationAgent(sandbox.ModeDangerFullAccess), "write", map[string]any{"file_path": "a.txt", "content": "x", "sandbox_permissions": "workspace-write", "justification": "use fewer permissions"})
		if result.IsError || answer.asked != 0 || !reflect.DeepEqual(stampedModes(fs), []string{"danger-full-access@/session-project"}) {
			t.Fatal(text(result), stampedModes(fs))
		}
	})

	t.Run("absent or blank unused reasons", func(t *testing.T) {
		for _, mode := range []string{sandbox.ModeWorkspaceWrite, sandbox.ModeDangerFullAccess} {
			e, fs, answer := setupConfining(t, true)
			agent := e.escalationAgent(mode)
			reasons := []*string{strp(""), nil, strp(" \t\n")}
			for index, justification := range reasons {
				for _, repeatMode := range []bool{true, false} {
					path := "unused-" + string(rune('0'+index)) + map[bool]string{true: "-r", false: "-n"}[repeatMode] + ".txt"
					args := map[string]any{"file_path": path}
					if repeatMode {
						args["sandbox_permissions"] = mode
					}
					if justification != nil {
						args["justification"] = *justification
					}
					writeArgs := map[string]any{"content": "before"}
					editArgs := map[string]any{"old_string": "before", "new_string": "after"}
					for k, v := range args {
						writeArgs[k], editArgs[k] = v, v
					}
					if written := e.call(agent, "write", writeArgs); written.IsError {
						t.Fatal(text(written))
					}
					if edited := e.call(agent, "edit", editArgs); edited.IsError {
						t.Fatal(text(edited))
					}
					if content, _ := fs.get(path); content != "after" {
						t.Fatal(content)
					}
				}
			}
			if len(fs.stamped) != 12 || answer.asked != 0 {
				t.Fatal(stampedModes(fs))
			}
			for _, stamp := range stampedModes(fs) {
				if stamp != mode+"@/session-project" {
					t.Fatal(stamp)
				}
			}
		}
	})

	t.Run("missing or blank widening reasons", func(t *testing.T) {
		for _, tool := range []string{"write", "edit"} {
			e, fs, answer := setupConfining(t, true)
			for _, justification := range []*string{nil, strp(""), strp(" \t\n")} {
				args := map[string]any{"file_path": "denied.txt", "content": "x", "old_string": "x", "new_string": "y", "sandbox_permissions": "workspace-write"}
				if justification != nil {
					args["justification"] = *justification
				}
				result := e.call(e.escalationAgent(sandbox.ModeReadOnly), tool, args)
				want := "expected a non-empty sentence"
				if justification == nil {
					want = "requires a justification"
				}
				if !result.IsError || !strings.Contains(text(result), want) {
					t.Fatal(text(result))
				}
			}
			if len(fs.stamped) != 0 || answer.asked != 0 {
				t.Fatal("nothing mutates or asks")
			}
		}
	})

	t.Run("rejection and missing approval paths", func(t *testing.T) {
		e, fs, answer := setupConfining(t, true)
		answer.outcome = userapproval.OutcomeRejected
		result := e.call(e.escalationAgent(""), "edit", map[string]any{"file_path": "a.txt", "old_string": "x", "new_string": "y", "sandbox_permissions": "danger-full-access", "justification": "the test needs it"})
		if !strings.Contains(text(result), `the user rejected escalating this operation to "danger-full-access"`) || len(fs.stamped) != 0 {
			t.Fatal(text(result))
		}
		noAgent := e.call(nil, "write", map[string]any{"file_path": "a.txt", "content": "x", "sandbox_permissions": "danger-full-access", "justification": "why"})
		if !strings.Contains(text(noAgent), "no agent to route it through") {
			t.Fatal(text(noAgent))
		}
		bare, _, _ := setupConfining(t, false)
		noService := bare.call(bare.escalationAgent(""), "write", map[string]any{"file_path": "a.txt", "content": "x", "sandbox_permissions": "danger-full-access", "justification": "why"})
		if !strings.Contains(text(noService), "no approval service is composed") {
			t.Fatal(text(noService))
		}
		missing := bare.call(bare.escalationAgent(""), "write", map[string]any{"file_path": "a.txt", "content": "x", "sandbox_permissions": "danger-full-access"})
		if !strings.Contains(text(missing), "sandbox_permissions requires a justification") {
			t.Fatal(text(missing))
		}
		orphan := bare.call(bare.escalationAgent(""), "write", map[string]any{"file_path": "a.txt", "content": "x", "justification": "why"})
		if !strings.Contains(text(orphan), "justification is only valid together with sandbox_permissions") {
			t.Fatal(text(orphan))
		}
	})

	t.Run("unadvertised fields are argument errors under a non-confining backend", func(t *testing.T) {
		e, _ := setupFake(t, nil)
		for _, fields := range []map[string]any{
			{"sandbox_permissions": "workspace-write", "justification": "why"},
			{"sandbox_permissions": "workspace-write"},
			{"justification": "why"},
		} {
			args := map[string]any{"file_path": "a.txt", "content": "x"}
			for k, v := range fields {
				args[k] = v
			}
			result := e.call(e.agent(workDir), "write", args)
			if !result.IsError || !strings.Contains(text(result), "invalid arguments: sandbox_permissions and justification are not available in this composition") ||
				info(result) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
				t.Fatalf("%v: %s %+v", fields, text(result), info(result))
			}
		}
	})
}

var originalGuidance = map[string]string{
	"read":  "Use the read tool — not shell commands like cat, sed, head, or tail — to inspect text files. Use offset and limit to read a line range or continue a large file.",
	"write": "Read an existing file before overwriting it with write and prefer edit for targeted changes.",
	"edit":  "Read a file before editing it unless you just created or edited it in this session.",
}

func TestGuidanceRendersExactlyTheRegisteredTools(t *testing.T) {
	names := []string{"read", "write", "edit"}
	for mask := range 8 {
		enabled := []string{}
		config := map[string]any{"applyPatch": false}
		for index, name := range names {
			on := mask&(1<<index) != 0
			config[name] = on
			if on {
				enabled = append(enabled, name)
			}
		}
		fs := newFakeFs()
		e := base(t, map[string]any{}).withFs(fs, workDir).policy().toolfs(config)
		assembly, err := e.prompt.Assemble(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		toolNames := []string{}
		for _, tool := range assembly.Tools {
			toolNames = append(toolNames, tool.Name)
		}
		sorted := slices.Clone(enabled)
		slices.Sort(sorted)
		if !reflect.DeepEqual(toolNames, sorted) {
			t.Fatalf("mask %d: %v", mask, toolNames)
		}
		sections := []string{"You are an AI agent powered by DeepSeek Harness."}
		for _, name := range enabled {
			guidance := originalGuidance[name]
			if name == "write" && !slices.Contains(enabled, "edit") {
				guidance = strings.Replace(guidance, " and prefer edit for targeted changes", "", 1)
			}
			sections = append(sections, guidance)
		}
		rendered, err := systemprompt.RenderPrompt(assembly)
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Join(sections, "\n\n"); rendered != want {
			t.Fatalf("mask %d:\n got %q\nwant %q", mask, rendered, want)
		}
	}
}
