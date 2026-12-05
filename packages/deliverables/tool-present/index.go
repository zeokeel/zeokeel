// Port of DSH packages/deliverables/tool-present/src/index.ts: scoped tool
// that declares filesystem deliveries in their owning Session.

package toolpresent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the stable Loader identity.
const Name = "tool-present"

// Config is the per-call delivery limit.
type Config struct {
	// MaxFiles is the maximum number of files in one call.
	MaxFiles float64 `json:"maxFiles"`
}

// ConfigSchema is the DSH `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxFiles", schemastery.Number().Default(8)),
)

// Plugin is the `@deepseek-ai/dsh-tool-present` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'fs', 'agents', 'workingDirectory']`.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, dshfs.ServiceName, agent.ServiceName, workingdirectory.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// presentArgs are the decoded call arguments.
type presentArgs struct {
	Files []PresentedFile `json:"files"`
}

// presentValue is the canonical output value.
type presentValue struct {
	Turn  int             `json:"turn"`
	Files []PresentedFile `json:"files"`
}

type delivery struct {
	session *session.Session
	turn    int
	files   []PresentedFile
}

const description = "Declare existing files as final deliverables for the user. " +
	"Hosts may show presented files only after your turn ends, so call it once the files are final. " +
	"If the user needs to review files earlier, such as before a tool call that waits for their answer, link them in your message instead. " +
	"Use it when the user needs a separate file, especially Office documents, spreadsheets, and slide decks; " +
	"prefer your final response when that suffices. The user opens the current files; their contents are not copied."

func isSafeInteger(value float64) bool {
	return !math.IsInf(value, 0) && !math.IsNaN(value) && value == math.Trunc(value) && math.Abs(value) <= 1<<53-1
}

// Apply registers present with durable file references in its tool result
// (DSH `apply`).
func Apply(ctx cordis.Context, config Config) error {
	if !isSafeInteger(config.MaxFiles) || config.MaxFiles < 1 {
		return errors.New("present requires a positive integer maxFiles")
	}
	maxFiles := int(config.MaxFiles)
	svc, err := cordis.Require(ctx, tools.Key)
	if err != nil {
		return err
	}
	fs, err := cordis.Require(ctx, dshfs.Key)
	if err != nil {
		return err
	}
	agents, err := cordis.Require(ctx, agent.Key)
	if err != nil {
		return err
	}
	directories, err := cordis.Require(ctx, workingdirectory.Key)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	pending := map[*tools.ToolExecution]delivery{}
	fileItem := tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("description", tools.ValueSchemaSpec{Type: "string"}),
		},
	}
	definition, err := tools.DefineTool(tools.DefineToolOptions[presentArgs, presentValue]{
		Name:        "present",
		Description: description,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("files", tools.ValueSchemaSpec{
				Type: "array", Required: true,
				// 4 is the recommended per-call count; `maxFiles` is the enforced ceiling above it.
				Description: "Usually the 1-2 most important deliverables; at most 4 per call.",
				Items: &tools.ValueSchemaSpec{
					Type: "object", AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Path of an existing regular file. Relative paths use the Session working directory."}),
						tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Description: "Brief description for the user."}),
					},
				},
			}),
		},
		Output: tools.DefineToolOutput[presentArgs, presentValue]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("turn", tools.ValueSchemaSpec{Type: "integer", Required: true}),
					tools.Prop("files", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &fileItem}),
				},
			},
			Render: func(_ presentArgs, value presentValue) []llm.ContentBlock {
				lines := make([]string, len(value.Files))
				for i, file := range value.Files {
					lines[i] = "Presented " + file.Path
				}
				return []llm.ContentBlock{llm.TextBlock(strings.Join(lines, "\n"))}
			},
		},
		Execute: func(args presentArgs, exec *tools.ToolExecution) (presentValue, error) {
			if exec.Agent == nil {
				return presentValue{}, tools.NewToolContextUnavailableError("present requires an agent Session", nil)
			}
			owner := exec.Agent.Session()
			boundary := agents.TurnBoundaryOf(owner)
			if boundary == nil || boundary.OpenTurnStartSeq == nil {
				return presentValue{}, tools.NewToolContextUnavailableError("present requires an open turn", nil)
			}
			if len(args.Files) == 0 || len(args.Files) > maxFiles {
				return presentValue{}, tools.NewToolArgsError([]string{fmt.Sprintf("present accepts 1 to %d files", maxFiles)})
			}
			signal := exec.Signal
			cwd, err := directories.Ensure(signal, exec.Agent)
			if err != nil {
				return presentValue{}, err
			}
			options := dshfs.ResolveOptions{Cwd: cwd}
			files := make([]PresentedFile, 0, len(args.Files))
			for _, file := range args.Files {
				if strings.TrimSpace(file.Path) == "" {
					return presentValue{}, tools.NewToolArgsError([]string{"present requires a non-empty file path"})
				}
				entry, err := fs.Lstat(signal, file.Path, options)
				if err != nil {
					return presentValue{}, err
				}
				if entry != nil && entry.Type != "file" {
					return presentValue{}, dshfs.NewFsError(fmt.Sprintf("Cannot present %s: not a regular file", file.Path), "FS_NOT_REGULAR_FILE", nil)
				}
				target, err := fs.Resolve(signal, file.Path, options)
				if err != nil {
					return presentValue{}, err
				}
				info, err := fs.Stat(signal, target)
				if err != nil {
					return presentValue{}, err
				}
				if info == nil {
					return presentValue{}, dshfs.NewFsError(fmt.Sprintf("Cannot present %s: file not found. Check the path, create the file if needed, and retry.", file.Path), "FS_NOT_FOUND", nil)
				}
				if info.Type != "file" {
					return presentValue{}, dshfs.NewFsError(fmt.Sprintf("Cannot present %s: not a regular file", file.Path), "FS_NOT_REGULAR_FILE", nil)
				}
				files = append(files, PresentedFile{Path: fs.ProcessPath(target), Description: file.Description})
			}
			if signal != nil && signal.Err() != nil {
				return presentValue{}, context.Cause(signal)
			}
			mu.Lock()
			pending[exec] = delivery{session: owner, turn: boundary.LastTurn, files: files}
			mu.Unlock()
			return presentValue{Turn: boundary.LastTurn, Files: files}, nil
		},
	})
	if err != nil {
		return err
	}
	if _, err := svc.Register(ctx, definition); err != nil {
		return err
	}
	_, err = tools.OnResult(ctx, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		mu.Lock()
		found, ok := pending[exec]
		delete(pending, exec)
		mu.Unlock()
		if !ok || result.IsError {
			return nil
		}
		_, err := found.session.Append(EventPresented, PresentedData{Turn: found.turn, CallID: exec.CallID, Files: found.files}, nil)
		return err
	})
	return err
}
