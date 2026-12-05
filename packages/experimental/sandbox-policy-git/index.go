// Port of DSH packages/experimental/sandbox-policy-git/src/index.ts.
//
// Grants each Session that works in a linked Git worktree write access to the
// Git directory the worktree shares with its repository, through
// `sandboxPolicy.RegisterWritableRoot`. The grant follows the Session's
// directory and is never stored.

package sandboxpolicygit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"weak"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// Name is the Cordis plugin name.
const Name = "sandbox-policy-git"

// platform is `process.platform`; a test variable so the Windows refusal is
// exercised on every host.
var platform = runtime.GOOS

// Test seams (DSH's `vi.spyOn`): the registration call, and a hook that runs
// after a read settled and before its result is compared and committed.
var (
	registerWritableRoot = (*sandboxpolicy.SandboxPolicyService).RegisterWritableRoot
	beforeCommit         func()
)

// Plugin is the `@deepseek-ai/dsh-sandbox-policy-git` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['fs', 'sandboxPolicy', 'workingDirectory']`: the
// services that read the Git layout, hold the grant, and report the
// Session's directory.
func (*Plugin) Inject() []string {
	return []string{dshfs.ServiceName, sandboxpolicy.ServiceName, workingdirectory.ServiceName}
}

// grant is one Session's registered Git directory, with the Session
// directory it was read for.
type grant struct {
	root      string
	directory string
	dispose   *cordis.Disposer
}

// state is the plugin's per-activation bookkeeping (DSH closure variables).
type state struct {
	ctx         cordis.Context
	fs          dshfs.FileSystem
	policy      *sandboxpolicy.SandboxPolicyService
	directories *workingdirectory.WorkingDirectoryService
	lifetime    context.Context
	stop        context.CancelCauseFunc

	mu       sync.Mutex
	grants   map[*session.Session]*grant
	warned   map[weak.Pointer[session.Session]]string
	disposed map[any]struct{}

	readsMu sync.Mutex
	reads   int
	idle    *sync.Cond
}

// Activate keeps one grant per live Session in step with the directory it
// works in. Windows process confinement ignores additional writable
// directories, so the plugin registers nothing there.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if platform == "windows" {
		return nil
	}
	fs, err := ctx.Require(dshfs.Key)
	if err != nil {
		return err
	}
	policy, err := ctx.Require(sandboxpolicy.Key)
	if err != nil {
		return err
	}
	directories, err := ctx.Require(workingdirectory.Key)
	if err != nil {
		return err
	}
	lifetime, stop := context.WithCancelCause(context.Background())
	s := &state{
		ctx: ctx, fs: fs, policy: policy, directories: directories, lifetime: lifetime, stop: stop,
		grants: map[*session.Session]*grant{}, warned: map[weak.Pointer[session.Session]]string{}, disposed: map[any]struct{}{},
	}
	s.idle = sync.NewCond(&s.readsMu)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			stop(errors.New("sandbox-policy-git disposed"))
			s.readsMu.Lock()
			for s.reads > 0 {
				s.idle.Wait()
			}
			s.readsMu.Unlock()
		}}
	}); err != nil {
		return err
	}

	if _, err := coreagent.OnCreated(ctx, func(c context.Context, payload coreagent.CreatedPayload) error {
		s.sync(payload.Agent, directories.Get(payload.Agent.Session()), c)
		return nil
	}); err != nil {
		return err
	}
	// Every Host move and the validation before each model request pass through this waterfall.
	if _, err := workingdirectory.OnAccess(ctx, func(c context.Context, request workingdirectory.AccessRequest, next func() (string, error)) (string, error) {
		directory, err := next()
		if err != nil {
			return "", err
		}
		signal := request.Signal
		if signal == nil {
			signal = c
		}
		s.sync(request.Agent, directory, signal)
		return directory, nil
	}); err != nil {
		return err
	}
	// A grant ends in the step that commits the Session's move, before another observer of the move resolves a policy.
	if _, err := scope.OnWithOptions(ctx, session.EventSessionEvent, cordis.EventOptions{Prepend: true}, func(args []cordis.Value) cordis.EventResult {
		if len(args) < 2 {
			return cordis.Continue()
		}
		sess, ok := args[0].(*session.Session)
		event, isEvent := args[1].(session.SessionEvent)
		if !ok || sess == nil || !isEvent || event.Type != workingdirectory.EventWorkspaceRootChange {
			return cordis.Continue()
		}
		cwd := ""
		if data, err := session.DecodeData[workingdirectory.WorkspaceRootChangeData](event); err == nil {
			cwd = data.Cwd
		}
		s.mu.Lock()
		if g := s.grants[sess]; g == nil || g.root != cwd {
			s.releaseLocked(sess)
		}
		s.mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		s.mu.Lock()
		s.disposed[identity(payload.Agent)] = struct{}{}
		s.pruneLocked()
		s.releaseLocked(payload.Agent.Session())
		s.mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	return nil
}

// identity is the key of DSH's `WeakSet<Agent>`: a weak pointer to a
// pointer-shaped Agent, so a disposed Agent is not kept alive; any other
// Agent is its own key.
func identity(agent coreagent.Agent) any {
	value := reflect.ValueOf(agent)
	if value.Kind() == reflect.Pointer && !value.IsNil() {
		return weak.Make((*byte)(value.UnsafePointer()))
	}
	return agent
}

// pruneLocked drops the disposed marks of Agents that were collected.
func (s *state) pruneLocked() {
	for key := range s.disposed {
		if pointer, ok := key.(weak.Pointer[byte]); ok && pointer.Value() == nil {
			delete(s.disposed, key)
		}
	}
	for key := range s.warned {
		if key.Value() == nil {
			delete(s.warned, key)
		}
	}
}

func (s *state) releaseLocked(sess *session.Session) {
	if g := s.grants[sess]; g != nil {
		g.dispose.Dispose()
	}
	delete(s.grants, sess)
}

// sync starts one read that the plugin's unload waits for.
func (s *state) sync(agent coreagent.Agent, root string, caller context.Context) {
	s.readsMu.Lock()
	s.reads++
	s.readsMu.Unlock()
	defer func() {
		s.readsMu.Lock()
		s.reads--
		if s.reads == 0 {
			s.idle.Broadcast()
		}
		s.readsMu.Unlock()
	}()
	s.read(agent, root, caller)
}

// signalOf is `AbortSignal.any([lifetime, caller])`.
func (s *state) signalOf(caller context.Context) (context.Context, func()) {
	// Derived from the caller so its cancellation is visible at once; the
	// lifetime joins through AfterFunc.
	if caller == nil {
		caller = context.Background()
	}
	signal, cancel := context.WithCancelCause(caller)
	stop := context.AfterFunc(s.lifetime, func() { cancel(context.Cause(s.lifetime)) })
	if s.lifetime.Err() != nil {
		cancel(context.Cause(s.lifetime))
	}
	return signal, func() { stop(); cancel(nil) }
}

// forgeable reports whether the Session can already write the pointer files
// that name found.Common, through a directory another party granted it. Such
// files prove nothing about a directory the Session does not hold yet. The
// layout itself excludes an administration directory inside the Session's
// workspace root.
func (s *state) forgeable(c context.Context, sess *session.Session, found *LinkedWorktree) (bool, error) {
	s.mu.Lock()
	held := s.grants[sess]
	s.mu.Unlock()
	if held != nil && held.directory == found.Common {
		return false, nil
	}
	policy, err := s.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess})
	if err != nil {
		return false, err
	}
	for _, granted := range policy.AdditionalWritableRoots {
		directory, ok, err := DirectoryAt(c, s.fs, granted, granted)
		if err != nil {
			return false, err
		}
		if ok && Within(directory, found.Administration) {
			return true, nil
		}
	}
	return false, nil
}

// read reads the layout of root and replaces the Session's grant with its
// result; it never fails.
func (s *state) read(agent coreagent.Agent, root string, caller context.Context) {
	sess := agent.Session()
	// A grant read for another directory ends before this directory is read.
	s.mu.Lock()
	if g := s.grants[sess]; g == nil || g.root != root {
		s.releaseLocked(sess)
	}
	s.mu.Unlock()
	signal, done := s.signalOf(caller)
	defer done()
	directory := ""
	err := func() error {
		found, err := FindLinkedWorktree(signal, s.fs, root)
		if err != nil || found == nil {
			return err
		}
		forged, err := s.forgeable(signal, sess, found)
		if err != nil {
			return err
		}
		if !forged {
			directory = found.Common
		}
		return nil
	}()
	if err != nil {
		directory = ""
		// A cancelled read decides nothing: the grant the Session holds for this directory stays.
		if signal.Err() != nil {
			return
		}
		key := weak.Make(sess)
		s.mu.Lock()
		first := s.warned[key] != root
		if first {
			s.warned[key] = root
		}
		s.mu.Unlock()
		if first {
			s.ctx.Logger().Warn(fmt.Sprintf("sandbox-policy-git: could not read the Git layout of %s; its Git directory is not writable: %s",
				jsonString(root), errorString(err)), nil)
		}
	}
	// A directory change during the read has its own read after it.
	if signal.Err() != nil {
		return
	}
	if beforeCommit != nil {
		beforeCommit()
	}
	s.mu.Lock()
	_, gone := s.disposed[identity(agent)]
	s.mu.Unlock()
	if gone || s.directories.Get(sess) != root {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := ""
	if g := s.grants[sess]; g != nil {
		current = g.directory
	}
	if current == directory {
		return
	}
	s.releaseLocked(sess)
	if directory == "" {
		return
	}
	dispose, err := registerWritableRoot(s.policy, s.ctx, sess, directory)
	if err != nil {
		// The plugin's fiber refuses new effects from the start of its unload, before `lifetime` aborts.
		s.ctx.Logger().Debug(fmt.Sprintf("sandbox-policy-git: could not register %s: %s", jsonString(directory), errorString(err)), nil)
		return
	}
	s.grants[sess] = &grant{root: root, directory: directory, dispose: dispose}
}

// jsonString is `JSON.stringify(value)` for a string.
func jsonString(value string) string {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(out.String(), "\n")
}

// errorString is JavaScript `String(error)`: `<name>: <message>`.
func errorString(err error) string {
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}
