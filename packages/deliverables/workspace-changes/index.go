// Port of DSH packages/deliverables/workspace-changes/src/index.ts:
// summarizes the files each top-level turn changed from git working-tree
// snapshots taken at turn start and turn end, plus whole-file captures taken
// around each file-tool edit for paths git does not cover, and serves each
// listed file's before-and-after comparison on demand. Each summary is
// announced by a `workspace/changes` Session event that carries only the turn
// number; summaries and comparisons are served through the `workspaceChanges`
// service until the Session is disposed. Outside a git repository, or without
// git, the summary lists file-tool edits only.

package workspacechanges

import (
	"context"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the stable Loader identity.
const Name = "workspace-changes"

// Config is the snapshot, capture, and comparison bounds. Invalid values
// fail plugin load.
type Config struct {
	// TimeoutMs is the milliseconds one git command may run before the
	// turn's record is abandoned.
	TimeoutMs float64 `json:"timeoutMs"`
	// OutputMaxBytes is the bytes of git output retained per command; a
	// larger diff listing abandons the record.
	OutputMaxBytes float64 `json:"outputMaxBytes"`
	// MaxFiles is the maximum files carried by one summary; `total` still
	// reports the complete count.
	MaxFiles float64 `json:"maxFiles"`
	// MaxFileBytes is the bytes a file may hold to be captured around a
	// file-tool edit or read from a snapshot for its comparison.
	MaxFileBytes float64 `json:"maxFileBytes"`
	// DiffTimeoutMs is the milliseconds a line comparison may run before it
	// degrades to whole-file replacement.
	DiffTimeoutMs float64 `json:"diffTimeoutMs"`
}

// ConfigSchema is the DSH `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("timeoutMs", schemastery.Number().Default(3_000)),
	schemastery.Field("outputMaxBytes", schemastery.Number().Default(8*1024*1024)),
	schemastery.Field("maxFiles", schemastery.Number().Default(500)),
	schemastery.Field("maxFileBytes", schemastery.Number().Default(2*1024*1024)),
	schemastery.Field("diffTimeoutMs", schemastery.Number().Default(100)),
)

// Plugin is the `@deepseek-ai/dsh-workspace-changes` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['subprocess', 'fs']`.
func (*Plugin) Inject() []string { return []string{subprocess.ServiceName, dshfs.ServiceName} }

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

// eligible returns the original directory of a summarized Session: a
// top-level Session with a recorded directory ("" = not summarized).
func eligible(s *session.Session) string {
	header := s.Header()
	if header.Origin == session.OriginSubagent || (header.DelegationDepth != nil && *header.DelegationDepth > 0) {
		return ""
	}
	return header.Cwd
}

// platform is `process.platform` (a test seam).
var platform = runtime.GOOS

// resolveGit resolves the git executable once. On macOS the Xcode stub at
// `/usr/bin/git` opens an installer dialog instead of running, so it counts
// as absent until developer tools are selected. "" = git is unavailable.
func resolveGit(runtime subprocess.Runtime, signal context.Context) string {
	executable, err := runtime.ResolveExecutable(signal, "git", nil)
	if err != nil {
		return ""
	}
	if platform != "darwin" || executable != "/usr/bin/git" {
		return executable
	}
	home, _ := os.UserHomeDir()
	probe, err := runtime.Spawn(subprocess.SpawnSpec{
		Argv: []string{"/usr/bin/xcode-select", "-p"}, Cwd: home,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}),
		},
		GraceMs: 1_000, Signal: signal,
	})
	if err != nil {
		return ""
	}
	outcome, err := probe.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		return ""
	}
	return executable
}

func isSafeInteger(value float64) bool {
	return !math.IsInf(value, 0) && !math.IsNaN(value) && value == math.Trunc(value) && math.Abs(value) <= 1<<53-1
}

// service is the `workspaceChanges` implementation.
type service struct {
	mu   sync.Mutex
	byID map[session.SessionID]*TurnRecorder
}

func (s *service) recorder(id session.SessionID) *TurnRecorder {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byID[id]
}

// Summary implements WorkspaceChanges.
func (s *service) Summary(id session.SessionID, seq session.SessionSeq) *WorkspaceChangesSummary {
	if recorder := s.recorder(id); recorder != nil {
		return recorder.Summary(seq)
	}
	return nil
}

// Diff implements WorkspaceChanges.
func (s *service) Diff(signal context.Context, id session.SessionID, seq session.SessionSeq, index int) (*WorkspaceFileDiff, error) {
	if recorder := s.recorder(id); recorder != nil {
		return recorder.Diff(signal, seq, index)
	}
	return nil, nil
}

type turnData struct {
	Turn int `json:"turn"`
}

// Apply observes top-level turns of every Session with a working directory,
// captures file-tool edits, announces change summaries, and serves them with
// their comparisons as `workspaceChanges` (DSH `apply`).
func Apply(ctx cordis.Context, config Config) error {
	for _, field := range []struct {
		name  string
		value float64
	}{
		{"timeoutMs", config.TimeoutMs}, {"outputMaxBytes", config.OutputMaxBytes}, {"maxFiles", config.MaxFiles},
		{"maxFileBytes", config.MaxFileBytes}, {"diffTimeoutMs", config.DiffTimeoutMs},
	} {
		if !isSafeInteger(field.value) || field.value < 1 {
			return fmt.Errorf("workspace-changes requires a positive integer %s", field.name)
		}
	}
	runtime, err := cordis.Require(ctx, subprocess.Key)
	if err != nil {
		return err
	}
	fs, err := cordis.Require(ctx, dshfs.Key)
	if err != nil {
		return err
	}
	lifetime, abort := context.WithCancel(context.Background())
	svc := &service{byID: map[session.SessionID]*TurnRecorder{}}
	var mu sync.Mutex
	recorders := map[*session.Session]*TurnRecorder{}
	mutations := map[*tools.ToolExecution]*TurnRecorder{}
	lookup := func(s *session.Session) *TurnRecorder {
		mu.Lock()
		defer mu.Unlock()
		return recorders[s]
	}
	// detach forgets a Session's recorder synchronously (DSH: the maps are
	// updated before the dispose promise is returned).
	detach := func(s *session.Session) *TurnRecorder {
		mu.Lock()
		recorder := recorders[s]
		delete(recorders, s)
		for exec, owner := range mutations {
			if owner == recorder {
				delete(mutations, exec)
			}
		}
		mu.Unlock()
		svc.mu.Lock()
		if recorder != nil && svc.byID[s.ID()] == recorder {
			delete(svc.byID, s.ID())
		}
		svc.mu.Unlock()
		return recorder
	}
	forget := func(s *session.Session) {
		if recorder := detach(s); recorder != nil {
			recorder.Dispose()
		}
	}
	if _, err := ctx.EffectAsync(func() cordis.AsyncEffect {
		return cordis.AsyncEffect{cordis.AsyncCleanupOf(func(context.Context) error {
			abort()
			mu.Lock()
			sessions := make([]*session.Session, 0, len(recorders))
			for s := range recorders {
				sessions = append(sessions, s)
			}
			mu.Unlock()
			var group sync.WaitGroup
			for _, s := range sessions {
				group.Add(1)
				go func() {
					defer group.Done()
					forget(s)
				}()
			}
			group.Wait()
			return nil
		})}
	}); err != nil {
		abort()
		return err
	}
	if _, err := ctx.Provide(Key, WorkspaceChanges(svc)); err != nil {
		return err
	}
	var gitOnce sync.Once
	var git *GitRunner
	gitRunner := func() *GitRunner {
		gitOnce.Do(func() {
			executable := resolveGit(runtime, lifetime)
			if executable == "" {
				ctx.Logger().Info("workspace-changes: git is unavailable; only file-tool edits are summarized", nil)
				return
			}
			git = NewGitRunner(runtime, executable, GitLimits{TimeoutMs: int(config.TimeoutMs), OutputMaxBytes: int64(config.OutputMaxBytes)})
		})
		return git
	}
	recorderFor := func(s *session.Session, original string) *TurnRecorder {
		mu.Lock()
		defer mu.Unlock()
		recorder := recorders[s]
		if recorder == nil {
			// The Session's directory now; `workspace-root/change` events report later moves.
			cwd := original
			if directories, ok := cordis.Get(ctx, workingdirectory.Key); ok && directories != nil {
				if current := directories.Get(s); current != "" {
					cwd = current
				}
			}
			recorder = NewTurnRecorder(s, cwd, RecorderEnvironment{
				Git: gitRunner, TempRoot: tmpdir(), MaxFiles: int(config.MaxFiles),
				MaxFileBytes: int64(config.MaxFileBytes), DiffTimeoutMs: int(config.DiffTimeoutMs),
				Warn: func(message string) { ctx.Logger().Warn(message, nil) },
			})
			recorders[s] = recorder
			svc.mu.Lock()
			svc.byID[s.ID()] = recorder
			svc.mu.Unlock()
		}
		return recorder
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		switch event.Type {
		case "turn/start":
			if original := eligible(s); original != "" {
				if data, err := session.DecodeData[turnData](event); err == nil {
					recorderFor(s, original).Start(data.Turn)
				}
			}
		case workingdirectory.EventWorkspaceRootChange:
			if recorder := lookup(s); recorder != nil {
				if data, err := session.DecodeData[workingdirectory.WorkspaceRootChangeData](event); err == nil {
					recorder.MoveTo(data.Cwd)
				}
			}
		case "tool/result":
			if recorder := lookup(s); recorder != nil {
				if data, err := session.DecodeData[turnData](event); err == nil {
					recorder.Observe(data.Turn, event.Seq)
				}
			}
		case "turn/end":
			if recorder := lookup(s); recorder != nil {
				if data, err := session.DecodeData[turnData](event); err == nil {
					recorder.End(data.Turn)
				}
			}
		}
	}); err != nil {
		return err
	}
	if _, err := session.OnDisposed(ctx, func(s *session.Session) {
		if recorder := detach(s); recorder != nil {
			recorder.beginDispose()
			go recorder.Dispose()
		}
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnTurnStopping(ctx, func(c context.Context, payload coreagent.TurnStoppingPayload) error {
		if payload.Agent == nil {
			return nil
		}
		if recorder := lookup(payload.Agent.Session()); recorder != nil {
			return recorder.Stopping(c, payload.Turn)
		}
		return nil
	}); err != nil {
		return err
	}
	capture := func(c context.Context, target dshfs.FsTarget, actor any) error {
		exec, _ := actor.(*tools.ToolExecution)
		if exec == nil {
			return nil
		}
		mu.Lock()
		recorder := mutations[exec]
		mu.Unlock()
		if recorder == nil {
			return nil
		}
		recorder.Capture(fs.ProcessPath(target))
		return wait(c, recorder.Settled())
	}
	if _, err := ctx.OnWaterfallAsyncWithOptions(dshfs.EventWriteIntent, cordis.EventOptions{Prepend: true}, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		result, _ := next.Next().(dshfs.WriteIntentResult)
		if result.Err != nil {
			return result
		}
		target, actor := intentArgs(args)
		if err := capture(c, target, actor); err != nil {
			return dshfs.WriteIntentResult{Err: err}
		}
		return result
	}); err != nil {
		return err
	}
	for _, event := range []string{dshfs.EventEditIntent, dshfs.EventDeleteIntent} {
		if _, err := ctx.OnWaterfallAsyncWithOptions(event, cordis.EventOptions{Prepend: true}, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
			result, _ := next.Next().(dshfs.VersionIntentResult)
			if result.Err != nil {
				return result
			}
			target, actor := intentArgs(args)
			if err := capture(c, target, actor); err != nil {
				return dshfs.VersionIntentResult{Err: err}
			}
			return result
		}); err != nil {
			return err
		}
	}
	if _, err := tools.OnPreExecute(ctx, func(c context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec != nil && exec.Agent != nil {
			if recorder := lookup(exec.Agent.Session()); recorder != nil {
				mu.Lock()
				mutations[exec] = recorder
				mu.Unlock()
				if err := wait(c, recorder.Settled()); err != nil {
					return tools.PreToolDecision{}, err
				}
			}
		}
		return next()
	}); err != nil {
		return err
	}
	// Go-only: DSH keys `mutations` by execution in a WeakMap; the entry is
	// dropped once the execution's final result is published.
	_, err = tools.OnResult(ctx, func(exec *tools.ToolExecution, _ tools.ToolExecutionResult) error {
		mu.Lock()
		delete(mutations, exec)
		mu.Unlock()
		return nil
	})
	return err
}

// intentArgs reads (target, actor) from an `fs/*-intent` dispatch.
func intentArgs(args []cordis.Value) (dshfs.FsTarget, any) {
	var target dshfs.FsTarget
	var actor any
	if len(args) > 0 {
		target, _ = args[0].(dshfs.FsTarget)
	}
	if len(args) > 1 {
		actor = args[1]
	}
	return target, actor
}
