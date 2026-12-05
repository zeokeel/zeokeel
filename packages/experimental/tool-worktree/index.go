// Port of DSH packages/experimental/tool-worktree/src/index.ts.
//
// Model tools for entering a Git worktree, which is created when no worktree
// has the requested name, and for returning to the source checkout, through
// the shared runtime.

package toolworktree

import (
	"context"
	"encoding/json"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/worktree"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Name is the Cordis plugin name.
const Name = "tool-worktree"

// Inject is DSH `inject = ['tools', 'worktrees']`: the services required to
// register and execute the worktree tools.
var Inject = []string{tools.ServiceName, worktree.ServiceName}

// Tool names.
const (
	EnterToolName = "enter_worktree"
	ExitToolName  = "exit_worktree"
)

// Runtime is the part of `ctx.worktrees` the tools call.
type Runtime interface {
	Create(agent coreagent.Agent, request worktree.CreateWorktreeRequest, signal context.Context, onPhase func(worktree.CreateWorktreePhase)) (worktree.CreatedWorktree, error)
	Enter(agent coreagent.Agent, request worktree.EnterWorktreeRequest, signal context.Context) (worktree.EnteredWorktree, error)
	Exit(agent coreagent.Agent, signal context.Context) (worktree.ExitedWorktree, error)
}

// EnterArgs are the `enter_worktree` arguments. The parameter object is open;
// only the declared fields reach the runtime, and the raw arguments are kept
// for the call presentation.
type EnterArgs struct {
	Name *string `json:"name,omitempty"`
	From *string `json:"from,omitempty"`
	raw  json.RawMessage
}

// UnmarshalJSON decodes the declared fields and keeps the raw object.
func (a *EnterArgs) UnmarshalJSON(data []byte) error {
	type plain EnterArgs
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*a = EnterArgs(decoded)
	a.raw = append(json.RawMessage(nil), data...)
	return nil
}

// ExitArgs are the (empty) `exit_worktree` arguments, kept raw for the call
// presentation.
type ExitArgs struct {
	raw json.RawMessage
}

// UnmarshalJSON keeps the raw object.
func (a *ExitArgs) UnmarshalJSON(data []byte) error {
	a.raw = append(json.RawMessage(nil), data...)
	return nil
}

func rawInput(raw json.RawMessage, fallback any) any {
	if raw != nil {
		return raw
	}
	return fallback
}

// EnteredValue is the `enter_worktree` result: the worktree a Session entered;
// a created one adds `baseCommit`, and `branch` is absent on a detached HEAD.
type EnteredValue struct {
	Path           string  `json:"path"`
	Branch         *string `json:"branch,omitempty"`
	BaseCommit     *string `json:"baseCommit,omitempty"`
	RepositoryRoot string  `json:"repositoryRoot"`
	Created        bool    `json:"created"`
}

// enteredSchema is DSH `ENTERED_SCHEMA`.
var enteredSchema = tools.ValueSchemaSpec{
	Type: "object", AdditionalProperties: tools.Closed,
	Properties: tools.ParameterSchemaSpec{
		tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("branch", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("baseCommit", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("repositoryRoot", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("created", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
	},
}

// exitedSchema is DSH `EXITED_SCHEMA`: those of the worktree's creation, or of its entry.
var exitedSchema = tools.ValueSchemaSpec{
	Type: "object", AdditionalProperties: tools.Closed,
	Properties: tools.ParameterSchemaSpec{
		tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("branch", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("baseCommit", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("repositoryRoot", tools.ValueSchemaSpec{Type: "string", Required: true}),
	},
}

// renderJSON is `[{ type: 'text', text: JSON.stringify(value) }]`.
func renderJSON[A, V any](_ A, value V) []llm.ContentBlock {
	encoded, err := json.Marshal(value)
	if err != nil {
		encoded = []byte("{}")
	}
	return []llm.ContentBlock{llm.TextBlock(string(encoded))}
}

// Plugin is the `@deepseek-ai/dsh-experimental-tool-worktree` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return Inject }

// Activate registers enter_worktree and exit_worktree for model and PTC callers.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, err := ctx.Require(worktree.Key)
	if err != nil {
		return err
	}
	return Apply(ctx, service)
}

// Apply registers the tools over runtime, owned by ctx.
func Apply(ctx cordis.Context, runtime Runtime) error {
	registry, ok := cordis.Get(ctx, tools.Key)
	if !ok || registry == nil {
		return errors.New("tool-worktree: tools service is unavailable")
	}
	enter, err := tools.DefineTool(tools.DefineToolOptions[EnterArgs, EnteredValue]{
		Name:        EnterToolName,
		Description: "Change this session's working directory to a Git worktree of the checkout it is in. An existing worktree named name is entered as it is. Otherwise a new branch and worktree are created from a local commit, branch, or tag, and uncommitted files stay in the source checkout. exit_worktree returns to the source checkout.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("name", tools.ValueSchemaSpec{Type: "string", Description: "Worktree to enter, also the branch name and checkout directory of a new one: a few lowercase words joined by hyphens that describe the task, such as fix-login-retry. Omit to create a worktree with a generated name."}),
			tools.Prop("from", tools.ValueSchemaSpec{Type: "string", Description: "Local commit, branch, or tag a new worktree starts from. Defaults to HEAD; no fetch is performed. Fails when the worktree already exists."}),
		},
		Output: tools.DefineToolOutput[EnterArgs, EnteredValue]{
			Schema: enteredSchema,
			Render: renderJSON[EnterArgs, EnteredValue],
		},
		Execute: func(args EnterArgs, exec *tools.ToolExecution) (EnteredValue, error) {
			if exec.Agent == nil {
				return EnteredValue{}, tools.NewToolContextUnavailableError("enter_worktree requires a calling agent", nil)
			}
			// A start revision asks for a new worktree, as does a call without a name.
			if args.Name != nil && args.From == nil {
				entered, err := runtime.Enter(exec.Agent, worktree.EnterWorktreeRequest{Name: *args.Name}, exec.Signal)
				if err == nil {
					return EnteredValue{Path: entered.Path, Branch: entered.Branch, RepositoryRoot: entered.RepositoryRoot, Created: false}, nil
				}
				if !worktree.IsWorktreeError(err, worktree.WORKTREE_NOT_FOUND) {
					return EnteredValue{}, err
				}
			}
			// Only the declared fields reach the runtime; it never fetches for this tool.
			created, err := runtime.Create(exec.Agent, worktree.CreateWorktreeRequest{Name: args.Name, From: args.From}, exec.Signal, nil)
			if err != nil {
				return EnteredValue{}, err
			}
			return EnteredValue{Path: created.Path, Branch: &created.Branch, BaseCommit: &created.BaseCommit, RepositoryRoot: created.RepositoryRoot, Created: true}, nil
		},
		PresentCall: func(args EnterArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: EnterToolName, RawInput: rawInput(args.raw, args)}
		},
	})
	if err != nil {
		return err
	}
	if _, err := registry.Register(ctx, enter); err != nil {
		return err
	}
	exit, err := tools.DefineTool(tools.DefineToolOptions[ExitArgs, worktree.ExitedWorktree]{
		Name:        ExitToolName,
		Description: "Change this session's working directory from the worktree it is in back to the checkout it entered that worktree from, and report the worktree left. The worktree and its branch remain.",
		Parameters:  tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[ExitArgs, worktree.ExitedWorktree]{
			Schema: exitedSchema,
			Render: renderJSON[ExitArgs, worktree.ExitedWorktree],
		},
		Execute: func(_ ExitArgs, exec *tools.ToolExecution) (worktree.ExitedWorktree, error) {
			if exec.Agent == nil {
				return worktree.ExitedWorktree{}, tools.NewToolContextUnavailableError("exit_worktree requires a calling agent", nil)
			}
			return runtime.Exit(exec.Agent, exec.Signal)
		},
		PresentCall: func(args ExitArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: ExitToolName, RawInput: rawInput(args.raw, map[string]any{})}
		},
	})
	if err != nil {
		return err
	}
	_, err = registry.Register(ctx, exit)
	return err
}
