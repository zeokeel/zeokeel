// Port of DSH packages/fs/tool-str-replace-editor/src/index.ts.
//
// Model-facing `str_replace_editor` over the Harness filesystem seam.

package toolstrreplaceeditor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const truncatedMessage = "<response clipped><NOTE>To save on context only part of this file has been shown to you. You should retry this tool after you have searched inside the file with `grep -n` in order to find the line numbers of what you are looking for.</NOTE>"

// DefaultDescription is the default model-facing tool description.
const DefaultDescription = "Custom editing tool for viewing, creating and editing files\n" +
	"* State is persistent across command calls and discussions with the user\n" +
	"* If `path` is a file, `view` displays the result of applying `cat -n`. If `path` is a directory, `view` lists non-hidden files and directories up to 2 levels deep\n" +
	"* The `create` command cannot be used if the specified `path` already exists as a file\n" +
	"* If a `command` generates a long output, it will be truncated and marked with `<response clipped>`\n" +
	"* A null placeholder for a parameter unused by the selected command is treated as omitted. Required parameters still need values; omit `str_replace.new_str` rather than setting it to null when deleting a match\n" +
	"\n" +
	"Notes for using the `str_replace` command:\n" +
	"* The `old_str` parameter should match EXACTLY one or more consecutive lines from the original file. Be mindful of whitespaces!\n" +
	"* If the `old_str` parameter is not unique in the file, the replacement will not be performed. Make sure to include enough context in `old_str` to make it unique\n" +
	"* The `new_str` parameter should contain the edited lines that should replace the `old_str`"

// utf16Len is the JS `string.length` (UTF-16 code units).
func utf16Len(text string) int {
	n := 0
	for _, r := range text {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func maybeTruncate(content string, maxOutputChars int) string {
	if utf16Len(content) <= maxOutputChars {
		return content
	}
	return outputretention.TruncateWithoutSplittingSurrogatePair(content, maxOutputChars) + truncatedMessage
}

// codepointCompare is the JS `<` string comparison (UTF-16 code-unit order).
func codepointCompare(left, right string) int {
	return slices.Compare(utf16.Encode([]rune(left)), utf16.Encode([]rune(right)))
}

func matchOffsets(content, search string) []int {
	var offsets []int
	offset := 0
	for {
		match := strings.Index(content[offset:], search)
		if match < 0 {
			return offsets
		}
		offsets = append(offsets, offset+match)
		offset += match + len(search)
	}
}

func lineNumbersAt(content string, offsets []int) []int {
	line := 1
	cursor := 0
	numbers := make([]int, 0, len(offsets))
	for _, offset := range offsets {
		for cursor < offset {
			if content[cursor] == '\n' {
				line++
			}
			cursor++
		}
		numbers = append(numbers, line)
	}
	return numbers
}

func joinInts(values []int) string {
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = strconv.Itoa(value)
	}
	return strings.Join(parts, ", ")
}

// isAbsolute is Node `path.isAbsolute` for the host platform (win32 also
// accepts a leading separator).
func isAbsolute(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	return runtime.GOOS == "windows" && (strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`))
}

type mutationPolicy struct {
	policy *sandboxpolicy.SandboxPolicyService
}

func newMutationPolicy(ctx cordis.Context, fs dshfs.FileSystem) (*mutationPolicy, error) {
	if fs.SandboxMode() == "" {
		return &mutationPolicy{}, nil
	}
	policy, ok := cordis.Get(ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return nil, errors.New("tool-str-replace-editor: the mounted filesystem confines but ctx.sandboxPolicy is missing")
	}
	return &mutationPolicy{policy: policy}, nil
}

func (m *mutationPolicy) resolve(exec *tools.ToolExecution) (*sandbox.SandboxExecutionPolicy, error) {
	if m.policy == nil {
		return nil, nil
	}
	request := sandboxpolicy.SandboxPolicyRequest{}
	if exec.Agent != nil {
		request.Session = exec.Agent.Session()
	}
	policy, err := m.policy.Resolve(request)
	if err != nil {
		return nil, err
	}
	return &policy, nil
}

func (m *mutationPolicy) mapError(err error, policy *sandbox.SandboxExecutionPolicy) error {
	var fsErr *dshfs.FsError
	if !errors.As(err, &fsErr) {
		return err
	}
	if code, _ := dsherror.CodeOf(fsErr); code != "FS_SANDBOX_DENIED" || policy == nil {
		return err
	}
	return dshfs.NewFsError(sandbox.SandboxDenialMarker(policy.Mode), "FS_SANDBOX_DENIED", err)
}

func isFsCode(err error, code string) bool {
	var fsErr *dshfs.FsError
	if !errors.As(err, &fsErr) {
		return false
	}
	got, _ := dsherror.CodeOf(fsErr)
	return got == code
}

type editor struct {
	ctx    cordis.Context
	fs     dshfs.FileSystem
	policy *mutationPolicy
	config resolvedConfig
}

func (e *editor) resolveTarget(path string, signal context.Context) (dshfs.FsTarget, error) {
	if strings.TrimSpace(path) == "" {
		return dshfs.FsTarget{}, tools.NewToolArgsError([]string{"path must be a non-empty string"})
	}
	if !isAbsolute(path) {
		return dshfs.FsTarget{}, tools.NewToolArgsError([]string{fmt.Sprintf("The path %s is not an absolute path, it should start with `/`. Maybe you meant /%s?", path, path)})
	}
	return e.fs.Resolve(signal, path, dshfs.ResolveOptions{})
}

func (e *editor) statExisting(target dshfs.FsTarget, command string, exec *tools.ToolExecution) (*dshfs.FsInfo, error) {
	info, err := e.fs.Stat(exec.Signal, target)
	if err != nil {
		return nil, err
	}
	if info == nil {
		dshfs.EmitObserved(e.ctx, target, dshfs.FsObservation{Kind: "absent"}, exec)
		return nil, dshfs.NewFsError(fmt.Sprintf("The path %s does not exist. Please provide a valid path.", target.DisplayPath), "FS_NOT_FOUND", nil)
	}
	if info.Type == "directory" && command != "view" {
		return nil, dshfs.NewFsError(fmt.Sprintf("The path %s is a directory and only the `view` command can be used on directories", target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
	}
	return info, nil
}

func requiredForCommand(value *string, parameter, command string, allowEmpty bool) (string, error) {
	if value == nil {
		return "", tools.NewToolArgsError([]string{fmt.Sprintf("Parameter `%s` is required for command: %s", parameter, command)})
	}
	if !allowEmpty && *value == "" {
		return "", tools.NewToolArgsError([]string{fmt.Sprintf("Parameter `%s` is empty for command: %s", parameter, command)})
	}
	return *value, nil
}

func formatFileView(path, content string, maxOutputChars int, viewRange []int) (string, error) {
	allLines := strings.Split(content, "\n")
	lines := allLines
	initialLine := 1
	prompt := fmt.Sprintf("Here's the content of %s with line numbers (which has a total of %d lines)", path, len(allLines))
	if viewRange != nil {
		if len(viewRange) != 2 {
			return "", tools.NewToolArgsError([]string{"Invalid `view_range`. It should be a list of two integers."})
		}
		initialLine = viewRange[0]
		finalLine := viewRange[1]
		if initialLine < 1 || initialLine > len(allLines) {
			return "", tools.NewToolArgsError([]string{fmt.Sprintf("Invalid `view_range`: [%s]. Its first element `%d` should be within the range of lines of the file: [1, %d]", joinInts(viewRange), initialLine, len(allLines))})
		}
		if finalLine > len(allLines) {
			return "", tools.NewToolArgsError([]string{fmt.Sprintf("Invalid `view_range`: [%s]. Its second element `%d` should be smaller than the number of lines in the file: `%d`", joinInts(viewRange), finalLine, len(allLines))})
		}
		if finalLine != -1 && finalLine < initialLine {
			return "", tools.NewToolArgsError([]string{fmt.Sprintf("Invalid `view_range`: [%s]. Its second element `%d` should be larger or equal than its first `%d`", joinInts(viewRange), finalLine, initialLine)})
		}
		if finalLine == -1 {
			lines = allLines[initialLine-1:]
		} else {
			lines = jsSlice(allLines, initialLine-1, finalLine)
		}
		prompt += fmt.Sprintf(" with view_range=[%d, %d]", initialLine, finalLine)
	}
	numbered := make([]string, len(lines))
	for index, line := range lines {
		numbered[index] = fmt.Sprintf("%6d  %s", initialLine+index, line)
	}
	return maybeTruncate(prompt+":\n"+strings.Join(numbered, "\n")+"\n", maxOutputChars), nil
}

// jsSlice is Array.prototype.slice(start, end) for non-negative start.
func jsSlice[T any](items []T, start, end int) []T {
	if end < 0 {
		end += len(items)
	}
	end = min(max(end, 0), len(items))
	start = min(start, len(items))
	if end < start {
		return nil
	}
	return items[start:end]
}

func (e *editor) listDirectory(target dshfs.FsTarget, exec *tools.ToolExecution) (string, error) {
	var visit func(dir dshfs.FsTarget, depth int) ([]string, error)
	visit = func(dir dshfs.FsTarget, depth int) ([]string, error) {
		entries, err := e.fs.ListDir(exec.Signal, dir)
		if err != nil {
			return nil, err
		}
		var rows []string
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name, ".") || entry.Name == "node_modules" || entry.Name == "__pycache__" {
				continue
			}
			kind := "?"
			switch entry.Type {
			case "directory":
				kind = "d"
			case "file":
				kind = "f"
			}
			rows = append(rows, kind+"\t"+entry.Target.DisplayPath)
			if entry.Type == "directory" && depth < 2 {
				nested, err := visit(entry.Target, depth+1)
				if err != nil {
					return nil, err
				}
				rows = append(rows, nested...)
			}
		}
		return rows, nil
	}
	nested, err := visit(target, 1)
	if err != nil {
		return "", err
	}
	rows := append([]string{"d\t" + target.DisplayPath}, nested...)
	slices.SortStableFunc(rows, func(left, right string) int {
		return codepointCompare(left[strings.Index(left, "\t")+1:], right[strings.Index(right, "\t")+1:])
	})
	listing := maybeTruncate(strings.Join(rows, "\n")+"\n", e.config.maxOutputChars)
	return fmt.Sprintf("Here're the files and directories up to 2 levels deep in %s, excluding hidden items, node_modules, and Python cache directories:\n%s\n", target.DisplayPath, listing), nil
}

func (e *editor) viewPath(path string, viewRange []int, exec *tools.ToolExecution) (string, error) {
	target, err := e.resolveTarget(path, exec.Signal)
	if err != nil {
		return "", err
	}
	info, err := e.statExisting(target, "view", exec)
	if err != nil {
		return "", err
	}
	if info.Type == "directory" {
		if viewRange != nil {
			return "", tools.NewToolArgsError([]string{"The `view_range` parameter is not allowed when `path` points to a directory."})
		}
		return e.listDirectory(target, exec)
	}
	if info.Type != "file" {
		return "", dshfs.NewFsError(fmt.Sprintf("cannot view %q: not a regular file or directory", target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
	}
	content, err := e.fs.ReadText(exec.Signal, target)
	if err != nil {
		return "", err
	}
	dshfs.EmitObserved(e.ctx, target, dshfs.FsObservation{Kind: "present", Version: info.Version}, exec)
	return formatFileView(target.DisplayPath, content, e.config.maxOutputChars, viewRange)
}

// writeIntent dispatches `fs/write-intent` with the `createIfAbsent` default.
func (e *editor) writeIntent(target dshfs.FsTarget, exec *tools.ToolExecution) (*dshfs.FsWriteIntent, error) {
	value := e.ctx.WaterfallAsync(exec.Signal, dshfs.EventWriteIntent, []cordis.Value{target, exec}, func(context.Context, []cordis.Value) cordis.Value {
		return dshfs.WriteIntentResult{Intent: &dshfs.FsWriteIntent{Kind: "createIfAbsent"}}
	})
	result, _ := value.(dshfs.WriteIntentResult)
	return result.Intent, result.Err
}

func (e *editor) createFile(path string, fileText *string, exec *tools.ToolExecution) (string, error) {
	content, err := requiredForCommand(fileText, "file_text", "create", true)
	if err != nil {
		return "", err
	}
	sandboxPolicy, err := e.policy.resolve(exec)
	if err != nil {
		return "", err
	}
	target, err := e.resolveTarget(path, exec.Signal)
	if err != nil {
		return "", err
	}
	alreadyExists := func(cause error) error {
		return dshfs.NewFsError(fmt.Sprintf("File already exists at: %s. Cannot overwrite files using command `create`.", target.DisplayPath), "FS_ALREADY_EXISTS", cause)
	}
	info, err := e.fs.Stat(exec.Signal, target)
	if err != nil {
		return "", err
	}
	if info != nil {
		return "", alreadyExists(nil)
	}
	intent, err := e.writeIntent(target, exec)
	if err != nil {
		return "", err
	}
	outcome, err := e.fs.WriteText(exec.Signal, target, content, intent, sandboxPolicy)
	if err != nil {
		// A file created after the absence check makes guarded creation report it as unread.
		if isFsCode(err, "FS_NOT_OBSERVED") {
			return "", alreadyExists(err)
		}
		return "", e.policy.mapError(err, sandboxPolicy)
	}
	dshfs.EmitObserved(e.ctx, target, dshfs.FsObservation{Kind: "present", Version: outcome.Version}, exec)
	return "New file created successfully at: " + target.DisplayPath, nil
}

func replaceIntent(intent *dshfs.FsVersion, info *dshfs.FsInfo) *dshfs.FsWriteIntent {
	if intent == nil {
		return &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: info.Version}
	}
	return &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: *intent}
}

func (e *editor) replaceInFile(path string, oldStr *string, newStr optionalString, exec *tools.ToolExecution) (string, error) {
	if newStr.Null {
		return "", tools.NewToolArgsError([]string{"Parameter `new_str` must be omitted or contain a string for command: str_replace"})
	}
	sandboxPolicy, err := e.policy.resolve(exec)
	if err != nil {
		return "", err
	}
	target, err := e.resolveTarget(path, exec.Signal)
	if err != nil {
		return "", err
	}
	intent, err := dshfs.EditIntent(exec.Signal, e.ctx, target, exec)
	if err != nil {
		return "", err
	}
	oldValue, err := requiredForCommand(oldStr, "old_str", "str_replace", false)
	if err != nil {
		return "", err
	}
	newValue := newStr.Value
	info, err := e.statExisting(target, "str_replace", exec)
	if err != nil {
		return "", err
	}
	if info.Type != "file" {
		return "", dshfs.NewFsError(fmt.Sprintf("cannot edit %q: not a regular file", target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
	}
	before, err := e.fs.ReadText(exec.Signal, target)
	if err != nil {
		return "", err
	}
	offsets := matchOffsets(before, oldValue)
	if len(offsets) == 0 {
		return "", dshfs.NewFsError(fmt.Sprintf("No replacement was performed, old_str `%s` did not appear verbatim in %s.", oldValue, target.DisplayPath), "FS_EDIT_NOT_FOUND", nil)
	}
	if len(offsets) > 1 {
		return "", dshfs.NewFsError(fmt.Sprintf("No replacement was performed. Multiple occurrences of old_str `%s` in lines [%s]. Please ensure it is unique", oldValue, joinInts(lineNumbersAt(before, offsets))), "FS_AMBIGUOUS_EDIT", nil)
	}
	offset := offsets[0]
	outcome, err := e.fs.WriteText(exec.Signal, target, before[:offset]+newValue+before[offset+len(oldValue):], replaceIntent(intent, info), sandboxPolicy)
	if err != nil {
		return "", e.policy.mapError(err, sandboxPolicy)
	}
	dshfs.EmitObserved(e.ctx, target, dshfs.FsObservation{Kind: "present", Version: outcome.Version}, exec)
	return fmt.Sprintf("The file %s has been edited successfully.", target.DisplayPath), nil
}

func (e *editor) insertInFile(path string, insertLine *int, newStr *string, exec *tools.ToolExecution) (string, error) {
	if insertLine == nil {
		return "", tools.NewToolArgsError([]string{"Parameter `insert_line` is required for command: insert"})
	}
	value, err := requiredForCommand(newStr, "new_str", "insert", true)
	if err != nil {
		return "", err
	}
	sandboxPolicy, err := e.policy.resolve(exec)
	if err != nil {
		return "", err
	}
	target, err := e.resolveTarget(path, exec.Signal)
	if err != nil {
		return "", err
	}
	intent, err := dshfs.EditIntent(exec.Signal, e.ctx, target, exec)
	if err != nil {
		return "", err
	}
	info, err := e.statExisting(target, "insert", exec)
	if err != nil {
		return "", err
	}
	if info.Type != "file" {
		return "", dshfs.NewFsError(fmt.Sprintf("cannot insert into %q: not a regular file", target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
	}
	before, err := e.fs.ReadText(exec.Signal, target)
	if err != nil {
		return "", err
	}
	lines := strings.Split(before, "\n")
	line := *insertLine
	if line < 0 || line > len(lines) {
		return "", tools.NewToolArgsError([]string{fmt.Sprintf("Invalid `insert_line` parameter: %d. It should be within the range of lines of the file: [0, %d]", line, len(lines))})
	}
	after := make([]string, 0, len(lines)+1)
	after = append(after, lines[:line]...)
	after = append(after, strings.Split(value, "\n")...)
	after = append(after, lines[line:]...)
	outcome, err := e.fs.WriteText(exec.Signal, target, strings.Join(after, "\n"), replaceIntent(intent, info), sandboxPolicy)
	if err != nil {
		return "", e.policy.mapError(err, sandboxPolicy)
	}
	dshfs.EmitObserved(e.ctx, target, dshfs.FsObservation{Kind: "present", Version: outcome.Version}, exec)
	return fmt.Sprintf("The file %s has been edited successfully.", target.DisplayPath), nil
}

type resolvedConfig struct {
	maxOutputChars int
	description    string
}

// optionalString distinguishes an omitted, null, and string-valued property
// (DSH `string | null | undefined`).
type optionalString struct {
	Set   bool
	Null  bool
	Value string
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *optionalString) UnmarshalJSON(data []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

func (o optionalString) ptr() *string {
	if !o.Set || o.Null {
		return nil
	}
	value := o.Value
	return &value
}

// EditorArgs are the `str_replace_editor` arguments.
type EditorArgs struct {
	Command    string         `json:"command"`
	Path       string         `json:"path"`
	FileText   *string        `json:"file_text"`
	InsertLine *int           `json:"insert_line"`
	NewStr     optionalString `json:"new_str"`
	OldStr     *string        `json:"old_str"`
	ViewRange  []int          `json:"view_range"`
}

func presentEditorCall(args EditorArgs) tools.ToolCallView {
	locations := []tools.FileLocation{{Path: args.Path}}
	switch args.Command {
	case "view":
		return tools.GenericCallView{Title: "view " + args.Path, Kind: tools.KindRead, Locations: locations}
	case "create":
		text := ""
		if args.FileText != nil {
			text = *args.FileText
		}
		return tools.DiffCallView{Title: "create " + args.Path, Diffs: []tools.FileDiff{{Path: args.Path, NewText: text}}, Locations: locations}
	case "str_replace":
		return tools.DiffCallView{
			Title:     "str_replace " + args.Path,
			Diffs:     []tools.FileDiff{{Path: args.Path, OldText: args.OldStr, NewText: args.NewStr.Value}},
			Locations: locations,
		}
	case "insert":
		if args.InsertLine != nil {
			locations[0].Line = max(1, *args.InsertLine+1)
		}
		return tools.GenericCallView{Title: "insert " + args.Path, Kind: tools.KindEdit, Locations: locations}
	}
	return nil
}

func nullable(schema tools.ValueSchemaSpec, description string) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{schema, {Type: "null"}}, Description: description}
}

// DefineStrReplaceEditor builds the `str_replace_editor` definition.
func (e *editor) define() (*tools.ToolDefinition, error) {
	return tools.DefineTool(tools.DefineToolOptions[EditorArgs, string]{
		Name:        "str_replace_editor",
		Description: e.config.description,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("command", tools.ValueSchemaSpec{
				Type:        "string",
				Required:    true,
				Enum:        []any{"view", "create", "str_replace", "insert"},
				Description: "The commands to run. Allowed options are: `view`, `create`, `str_replace`, `insert`.",
			}),
			tools.Prop("path", tools.ValueSchemaSpec{
				Type:        "string",
				Required:    true,
				Description: "Absolute path to file or directory, e.g. `/repo/file.py` or `/repo`.",
			}),
			tools.Prop("file_text", nullable(tools.ValueSchemaSpec{Type: "string"}, "Required string parameter of `create` command, with the content of the file to be created. A null placeholder is treated as omitted by commands that do not use this parameter.")),
			tools.Prop("insert_line", nullable(tools.ValueSchemaSpec{Type: "integer"}, "Required integer parameter of `insert` command. The `new_str` will be inserted AFTER the line `insert_line` of `path`. A null placeholder is treated as omitted by commands that do not use this parameter.")),
			tools.Prop("new_str", nullable(tools.ValueSchemaSpec{Type: "string"}, "Optional string parameter of `str_replace` command containing the new string (if omitted, no string will be added). Required string parameter of `insert` command containing the string to insert. A null placeholder is accepted only by commands that do not use this parameter.")),
			tools.Prop("old_str", nullable(tools.ValueSchemaSpec{Type: "string"}, "Required string parameter of `str_replace` command containing the string in `path` to replace. A null placeholder is treated as omitted by commands that do not use this parameter.")),
			tools.Prop("view_range", nullable(tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "integer"}}, "Optional parameter of `view` command when `path` points to a file. If omitted or null, the full file is shown. If provided, the file will be shown in the indicated line number range, e.g. [11, 12] will show lines 11 and 12. Indexing at 1 to start. Setting `[start_line, -1]` shows all lines from `start_line` to the end of the file.")),
		},
		Output: tools.DefineToolOutput[EditorArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ EditorArgs, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(args EditorArgs, exec *tools.ToolExecution) (string, error) {
			switch args.Command {
			case "view":
				return e.viewPath(args.Path, args.ViewRange, exec)
			case "create":
				return e.createFile(args.Path, args.FileText, exec)
			case "str_replace":
				return e.replaceInFile(args.Path, args.OldStr, args.NewStr, exec)
			case "insert":
				return e.insertInFile(args.Path, args.InsertLine, args.NewStr.ptr(), exec)
			}
			return "", tools.NewToolArgsError([]string{fmt.Sprintf("unknown command %q", args.Command)})
		},
		PresentCall: presentEditorCall,
	})
}

// Name is the Cordis plugin name.
const Name = "tool-str-replace-editor"

// Config is the configuration for the string-replacement editor tool.
type Config struct {
	// MaxOutputChars is the maximum returned view characters before clipping (default 16000).
	MaxOutputChars float64 `json:"maxOutputChars"`
	// Description is the model-facing tool description.
	Description string `json:"description"`
}

// ConfigSchema is the runtime configuration schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxOutputChars", schemastery.Number().Default(16_000)),
	schemastery.Field("description", schemastery.String().Default(DefaultDescription)),
)

// Plugin is the Loader row `@deepseek-ai/dsh-tool-str-replace-editor`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (*Plugin) Inject() []string { return []string{tools.ServiceName, dshfs.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers one `str_replace_editor` tool over `ctx.fs`.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	if config.MaxOutputChars != math.Trunc(config.MaxOutputChars) || config.MaxOutputChars <= 0 || config.MaxOutputChars > 1<<53-1 {
		return errors.New("tool-str-replace-editor: maxOutputChars must be a positive safe integer")
	}
	if strings.TrimSpace(config.Description) == "" {
		return errors.New("tool-str-replace-editor: description must be non-empty")
	}
	fs, err := ctx.Require(dshfs.Key)
	if err != nil {
		return err
	}
	service, err := ctx.Require(tools.Key)
	if err != nil {
		return err
	}
	policy, err := newMutationPolicy(ctx, fs)
	if err != nil {
		return err
	}
	e := &editor{ctx: ctx, fs: fs, policy: policy, config: resolvedConfig{maxOutputChars: int(config.MaxOutputChars), description: config.Description}}
	definition, err := e.define()
	if err != nil {
		return err
	}
	_, err = service.Register(ctx, definition)
	return err
}
