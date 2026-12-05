// Port of DSH packages/session/working-directory/src/index.ts.
//
// Session working directories, durable changes, and model context.

package workingdirectory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH Context property (`ctx.workingDirectory`).
const ServiceName = "workingDirectory"

// Key resolves `ctx.workingDirectory`.
var Key = cordis.NewServiceKey[*WorkingDirectoryService](ServiceName)

// ProjectionKey is the `workingDirectory` Session projection key: the
// recorded directory of the Session for observations, or null when none is
// recorded.
const ProjectionKey = "workingDirectory"

// ContextName is the required runtime-context contribution.
const ContextName = "working-directory:current"

// SourceWorkingDirectory is the message source kind of committed
// working-directory transition notices.
const SourceWorkingDirectory = "working-directory"

// Session event types.
const (
	// EventChange is the deprecated `working-directory/change` (no writer
	// records it; readers ignore it).
	EventChange = "working-directory/change"
	// EventWorkspaceRootChange is a Host move of the Session's directory; the
	// immutable Session header retains the original project.
	EventWorkspaceRootChange = "workspace-root/change"
)

// WorkspaceRootChangeData is the `workspace-root/change` (and deprecated
// `working-directory/change`) payload.
type WorkspaceRootChangeData struct {
	// Cwd is the absolute directory the Session works in from this event on.
	Cwd string `json:"cwd"`
}

// EventAccess is the `working-directory/access` waterfall: it coordinates
// directory validation and publication with a resource operation on the
// directory, such as a checkout being removed. A listener that must wait
// awaits that operation, then calls next(); every other listener calls
// next() at once. An error fails this access and leaves the recorded
// directory unchanged; it is not a fallback.
const EventAccess = "working-directory/access"

// AccessRequest is the `working-directory/access` payload: owner, requested
// path (nil validates the current directory), and the access's
// cancellation.
type AccessRequest struct {
	Agent  coreagent.Agent
	Path   *string
	Signal context.Context
}

type accessResult struct {
	directory string
	err       error
}

// OnAccess registers a `working-directory/access` waterfall listener.
func OnAccess(ctx cordis.Context, listener func(c context.Context, request AccessRequest, next func() (string, error)) (string, error)) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsync(EventAccess, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		if len(args) == 0 {
			return next.Next()
		}
		request, ok := args[0].(AccessRequest)
		if !ok {
			return next.Next()
		}
		var out accessResult
		func() {
			defer func() {
				if r := recover(); r != nil {
					if e, ok := r.(error); ok {
						out.err = e
					} else {
						out.err = fmt.Errorf("%v", r)
					}
				}
			}()
			out.directory, out.err = listener(c, request, func() (string, error) {
				result, ok := next.Next().(accessResult)
				if !ok {
					return "", errors.New("working-directory/access: waterfall chain returned an unexpected value")
				}
				return result.directory, result.err
			})
		}()
		return out
	})
}

// Config is the deployment default for Sessions without an original project
// directory.
type Config struct {
	// DefaultDirectory is the absolute execution-world fallback directory;
	// "" uses the launch directory.
	DefaultDirectory string `json:"defaultDirectory"`
}

// ConfigSchema is DSH `WorkingDirectoryService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("defaultDirectory", schemastery.String()),
)

// stringify is JSON.stringify of a string.
func stringify(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}

// WorkingDirectoryService is one owner for each Session's directory and its
// model-visible changes.
//
// A Session works in one directory. Relative paths resolve from it, and it
// is the workspace root that the write boundary, file views, and discovery
// follow. Only Host operations move it, through Set or the recovery of
// Ensure. The `working-directory/change` events of a log written while the
// model could move the directory do not move it.
type WorkingDirectoryService struct {
	// DefaultDirectory is the absolute deployment fallback for Sessions with
	// no recorded original directory.
	DefaultDirectory string

	ctx       cordis.Context
	fs        dshfs.FileSystem
	handle    *sessionprojection.ProjectionHandle[*string]
	lifecycle context.Context
	abort     context.CancelCauseFunc

	mu         sync.Mutex
	pending    map[*session.Session]chan struct{}
	operations sync.WaitGroup
}

// Get reads the committed directory without filesystem I/O: where relative
// paths resolve, and the workspace root of everything that follows the
// Session's checkout. It is the directory of the last Host move, the
// original project before any, or the deployment default when none is
// recorded.
func (s *WorkingDirectoryService) Get(sess *session.Session) string {
	if state := s.handle.StateOf(sess); state != nil {
		return *state
	}
	return s.DefaultDirectory
}

// Ensure validates the current directory and restores the original project
// when it disappeared. It returns the existing directory; recovery is
// committed before it returns. A notice failure is warned without reverting
// the committed state. It fails with WorkingDirectoryError
// `WORKING_DIRECTORY_UNAVAILABLE` when the original project is also
// unavailable or the service is disposed, or with the error of a
// `working-directory/access` listener.
func (s *WorkingDirectoryService) Ensure(signal context.Context, agent coreagent.Agent) (string, error) {
	return s.serialize(agent, signal, func(control context.Context) (string, error) {
		return s.access(control, AccessRequest{Agent: agent, Signal: control}, func() (string, error) {
			current := s.Get(agent.Session())
			target, err := s.fs.Resolve(control, current, dshfs.ResolveOptions{})
			if err != nil {
				return "", err
			}
			info, err := s.fs.Stat(control, target)
			if err != nil {
				return "", err
			}
			if err := s.aborted(control); err != nil {
				return "", err
			}
			if err := agent.Ctx().Fiber().AssertActive(); err != nil {
				return "", err
			}
			if info != nil && info.Type == "directory" {
				if s.handle.StateOf(agent.Session()) == nil {
					if _, err := agent.Session().Append(EventWorkspaceRootChange, WorkspaceRootChangeData{Cwd: current}, nil); err != nil {
						return "", err
					}
				}
				return current, nil
			}
			original := agent.Session().Header().Cwd
			if original == "" {
				original = s.DefaultDirectory
			}
			restored, err := s.directory(control, original, original, func() error {
				return NewWorkingDirectoryError(fmt.Sprintf("working-directory: directory does not exist: %s; the current working directory %s is also unavailable",
					stringify(original), stringify(current)), CodeUnavailable, nil)
			})
			if err != nil {
				return "", err
			}
			if err := s.commit(control, agent, restored, true); err != nil {
				return "", err
			}
			return restored, nil
		})
	})
}

// Set moves one Session's directory to path (absolute, or relative to its
// current directory). Existing processes keep their directories. Callers are
// Host operations that chose the directory; a model-supplied path would move
// the workspace-write boundary with it. It returns the canonical absolute
// directory, committed before it returns; a notice failure is warned. It
// fails with WorkingDirectoryError `WORKING_DIRECTORY_INVALID` for an empty
// path and `WORKING_DIRECTORY_NOT_FOUND` when the path is not an existing
// directory, or with the error of a `working-directory/access` listener.
func (s *WorkingDirectoryService) Set(signal context.Context, agent coreagent.Agent, path string) (string, error) {
	return s.serialize(agent, signal, func(control context.Context) (string, error) {
		requested := path
		return s.access(control, AccessRequest{Agent: agent, Path: &requested, Signal: control}, func() (string, error) {
			if path == "" {
				return "", NewWorkingDirectoryError("working-directory: path must not be empty", CodeInvalid, nil)
			}
			directory, err := s.directory(control, path, s.Get(agent.Session()), nil)
			if err != nil {
				return "", err
			}
			if err := s.commit(control, agent, directory, false); err != nil {
				return "", err
			}
			return directory, nil
		})
	})
}

func (s *WorkingDirectoryService) access(control context.Context, request AccessRequest, terminal func() (string, error)) (string, error) {
	raw := s.ctx.WaterfallAsync(control, EventAccess, []cordis.Value{request}, func(context.Context, []cordis.Value) cordis.Value {
		directory, err := terminal()
		return accessResult{directory: directory, err: err}
	})
	result, ok := raw.(accessResult)
	if !ok {
		return "", fmt.Errorf("working-directory/access: listener returned %T", raw)
	}
	return result.directory, result.err
}

func (s *WorkingDirectoryService) contextText(sess *session.Session) string {
	return "Current working directory: " + stringify(s.Get(sess)) + "."
}

func (s *WorkingDirectoryService) aborted(signal context.Context) error {
	if s.lifecycle.Err() != nil {
		return context.Cause(s.lifecycle)
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

func (s *WorkingDirectoryService) directory(signal context.Context, path, cwd string, missing func() error) (string, error) {
	if missing == nil {
		missing = func() error {
			return NewWorkingDirectoryError("working-directory: directory does not exist: "+stringify(path), CodeNotFound, nil)
		}
	}
	target, err := s.fs.Resolve(signal, path, dshfs.ResolveOptions{Cwd: cwd})
	if err != nil {
		return "", err
	}
	info, err := s.fs.Stat(signal, target)
	if err != nil {
		return "", err
	}
	if err := s.aborted(signal); err != nil {
		return "", err
	}
	if info == nil || info.Type != "directory" {
		return "", missing()
	}
	return s.fs.ProcessPath(target), nil
}

func (s *WorkingDirectoryService) commit(signal context.Context, agent coreagent.Agent, directory string, recovered bool) error {
	if err := s.aborted(signal); err != nil {
		return err
	}
	if err := agent.Ctx().Fiber().AssertActive(); err != nil {
		return err
	}
	previous := s.Get(agent.Session())
	if previous == directory {
		return nil
	}
	if _, err := agent.Session().Append(EventWorkspaceRootChange, WorkspaceRootChangeData{Cwd: directory}, nil); err != nil {
		return err
	}
	text := "The working directory changed from " + stringify(previous) + " to " + stringify(directory) + "."
	if recovered {
		text = "The working directory " + stringify(previous) + " is unavailable. The working directory is now " + stringify(directory) + "."
	}
	notice := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)},
		llm.MessageSource{Kind: SourceWorkingDirectory, Raw: json.RawMessage(`{"kind":"working-directory"}`)})
	if err := injectContained(agent, notice); err != nil {
		s.ctx.Logger().Warn("working-directory: committed "+stringify(directory)+", but could not queue its notice: Error: "+err.Error(), nil)
	}
	return nil
}

func injectContained(agent coreagent.Agent, message llm.Message) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	return agent.Inject(message)
}

// serialize runs one operation after the Session's previous one settles,
// cancelled by the service lifecycle and signal.
func (s *WorkingDirectoryService) serialize(agent coreagent.Agent, signal context.Context, action func(control context.Context) (string, error)) (string, error) {
	sess := agent.Session()
	// AbortSignal.any([lifecycle, signal]): derived from signal so its
	// cancellation is visible synchronously; the lifecycle is also checked
	// directly by aborted().
	if signal == nil {
		signal = context.Background()
	}
	control, cancel := context.WithCancelCause(signal)
	defer cancel(nil)
	stop := context.AfterFunc(s.lifecycle, func() { cancel(context.Cause(s.lifecycle)) })
	defer stop()
	done := make(chan struct{})
	s.mu.Lock()
	previous := s.pending[sess]
	s.pending[sess] = done
	s.operations.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.pending[sess] == done {
			delete(s.pending, sess)
		}
		s.mu.Unlock()
		close(done)
		s.operations.Done()
	}()
	if previous != nil {
		<-previous
	}
	if err := s.aborted(control); err != nil {
		return "", err
	}
	if err := agent.Ctx().Fiber().AssertActive(); err != nil {
		return "", err
	}
	return action(control)
}

func directoryState(raw json.RawMessage) (*string, error) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	var directory string
	if err := json.Unmarshal(raw, &directory); err != nil {
		return nil, err
	}
	if directory == "" || !filepath.IsAbs(directory) {
		return nil, errors.New("workingDirectory: directory must be a non-empty absolute path")
	}
	return &directory, nil
}

// ProjectionDefinition is the `workingDirectory` Session projection unit.
func ProjectionDefinition() sessionprojection.ProjectionDefinition[*string] {
	return sessionprojection.ProjectionDefinition[*string]{
		Key:          ProjectionKey,
		StateVersion: 3,
		StateSchema:  directoryState,
		Init: func(header session.SessionHeader, _ session.SessionLogOffset) *string {
			if header.Cwd == "" {
				return nil
			}
			cwd := header.Cwd
			return &cwd
		},
		Apply: func(state *string, event session.SessionEvent) *string {
			if event.Type != EventWorkspaceRootChange {
				return state
			}
			data, err := session.DecodeData[WorkspaceRootChangeData](event)
			if err != nil {
				return state
			}
			return &data.Cwd
		},
		Wire: &sessionprojection.Wire[*string]{
			ViewSchema: func(view any) error {
				encoded, err := json.Marshal(view)
				if err != nil {
					return err
				}
				_, err = directoryState(encoded)
				return err
			},
			View: func(state *string) any { return state },
		},
	}
}

// Plugin is the `@deepseek-ai/dsh-working-directory` Loader row: it
// provides `ctx.workingDirectory`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "working-directory" }

// Inject is DSH `static inject = ['fs', 'sessionProjections', 'systemPrompt']`.
func (*Plugin) Inject() []string {
	return []string{dshfs.ServiceName, sessionprojection.ServiceName, systemprompt.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	directory := config.DefaultDirectory
	if directory == "" {
		if directory, err = os.Getwd(); err != nil {
			return err
		}
	}
	if !filepath.IsAbs(directory) {
		return errors.New("working-directory: defaultDirectory must be absolute")
	}
	fs, err := ctx.Require(dshfs.Key)
	if err != nil {
		return err
	}
	prompt, err := ctx.Require(systemprompt.Key)
	if err != nil {
		return err
	}
	lifecycle, abort := context.WithCancelCause(context.Background())
	service := &WorkingDirectoryService{
		DefaultDirectory: directory, ctx: ctx, fs: fs, lifecycle: lifecycle, abort: abort,
		pending: map[*session.Session]chan struct{}{},
	}
	handle, err := sessionprojection.Register(ctx, ProjectionDefinition())
	if err != nil {
		return err
	}
	service.handle = handle
	interpolate := false
	if _, err := prompt.Context(ctx, systemprompt.PromptContext{
		Name:        ContextName,
		Order:       prompt.GetContextOrder("WORKING_DIRECTORY"),
		Required:    true,
		Interpolate: &interpolate,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			agent, ok := coreagent.AssemblyAgent(actx)
			if !ok {
				return ""
			}
			return service.contextText(agent.Session())
		},
	}); err != nil {
		return err
	}
	// DSH registers this listener with `{ prepend: true }`.
	if _, err := systemprompt.OnAssembleWithOptions(ctx, cordis.EventOptions{Prepend: true}, func(c context.Context, _ *systemprompt.PromptPresentation, actx *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		agent, ok := coreagent.AssemblyAgent(actx)
		if !ok {
			return next()
		}
		if _, err := service.Ensure(c, agent); err != nil {
			return nil, err
		}
		assembly, err := next()
		if err != nil {
			return nil, err
		}
		if err := service.aborted(context.Background()); err != nil {
			return nil, err
		}
		text := service.contextText(agent.Session())
		literal := false
		out := *assembly
		out.Contexts = append([]systemprompt.AssembledContext{}, assembly.Contexts...)
		found := false
		for i := range out.Contexts {
			if out.Contexts[i].Name == ContextName {
				out.Contexts[i].Text = text
				out.Contexts[i].Interpolate = &literal
				found = true
				break
			}
		}
		if !found {
			out.Contexts = append([]systemprompt.AssembledContext{{Name: ContextName, Text: text, Interpolate: &literal}}, out.Contexts...)
		}
		return &out, nil
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("working-directory: lifecycle", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			service.abort(NewWorkingDirectoryError("working-directory service disposed", CodeUnavailable, nil))
			service.operations.Wait()
		})}
	}); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}
