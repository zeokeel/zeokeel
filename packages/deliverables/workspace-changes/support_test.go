// Port of DSH packages/deliverables/workspace-changes/tests/support.ts:
// temporary git repositories, logged turns, and event readers.

package workspacechanges

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var callNumber atomic.Int64

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

// git runs git synchronously inside a fixture repository.
func git(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	out, err := gitErr(cwd, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func gitErr(cwd string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	command.Dir = cwd
	out, err := command.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return string(out), fmt.Errorf("%w: %s", err, exit.Stderr)
		}
	}
	return string(out), err
}

// insideRepository reports whether dir sits inside a git working tree.
func insideRepository(dir string) bool {
	for head := dir; ; {
		if _, err := os.Stat(filepath.Join(head, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(head)
		if parent == head {
			return false
		}
		head = parent
	}
}

// temporaryRoot is a temporary root outside any git repository. DSH's
// `os.tmpdir()` is repo-free; when the harness TMPDIR sits inside a checkout
// (this repo's `.local/tmp`), a scratch directory there would be inside that
// repository and `git rev-parse` would walk up to it, so a repo-free system
// temporary area is used instead when one is writable.
func temporaryRoot(t *testing.T) string {
	t.Helper()
	if root := os.TempDir(); root != "" && !insideRepository(root) {
		return root
	}
	if info, err := os.Stat("/tmp"); err == nil && info.IsDir() && !insideRepository("/tmp") {
		if probe, err := os.MkdirTemp("/tmp", "dsh-probe-"); err == nil {
			_ = os.RemoveAll(probe)
			return "/tmp"
		}
	}
	return ""
}

// scratchDir is a temporary directory removed when the test ends.
func scratchDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp(temporaryRoot(t), prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func writeFile(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendEvent(t *testing.T, s *session.Session, kind string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(kind, data, surface)
	if err != nil {
		t.Fatalf("append %s: %v", kind, err)
	}
	return event
}

// startTurn opens a turn with its first step.
func startTurn(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	appendEvent(t, s, "turn/start", map[string]any{"turn": turn}, nil)
	appendEvent(t, s, "step/start", map[string]any{"turn": turn, "step": 1}, nil)
}

// toolCall logs one settled tool call.
func toolCall(t *testing.T, s *session.Session, turn int, name string, args any, isError bool) session.SessionEvent {
	t.Helper()
	callID := llm.ToolCallID(fmt.Sprintf("call-%d", callNumber.Add(1)))
	serialized, _ := json.Marshal(args)
	appendEvent(t, s, "assistant/message", map[string]any{
		"stream": []any{}, "turn": turn, "step": 1,
		"message": llm.CreateAssistantMessage([]llm.ContentBlock{{Type: "tool-call", ID: callID, Name: name, Arguments: string(serialized)}},
			llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: "deepseek-v4-flash"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	source := appendEvent(t, s, "tool/call", map[string]any{"turn": turn, "step": 1, "callId": callID, "name": name, "arguments": string(serialized)}, nil)
	return appendEvent(t, s, "tool/result", map[string]any{
		"turn": turn, "step": 1,
		"message": llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: callID, Content: []llm.ContentBlock{llm.TextBlock("ok")}, IsError: isError}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp, SourceEventSeqs: []session.SessionSeq{source.Seq}})
}

// fixture is one booted host.
type fixture struct {
	root     cordis.Context
	fiber    *cordis.Fiber
	sessions *session.SessionStore
	fs       dshfs.FileSystem
	svc      WorkspaceChanges
}

// execFor is a fixture tool execution for one Session (DSH `{ agent: { session } }`).
func execFor(s *session.Session) *tools.ToolExecution {
	return &tools.ToolExecution{Agent: agenttest.WithSession(cordis.Root(), s), Signal: context.Background()}
}

// mutate applies a fixture mutation with an explicit filesystem intent target.
func (f *fixture) mutate(t *testing.T, s *session.Session, turn int, name string, args any, path string, apply func(), isError bool) {
	t.Helper()
	actor := execFor(s)
	f.preExecute(t, actor)
	target, err := f.fs.Resolve(context.Background(), path, dshfs.ResolveOptions{Cwd: s.Header().Cwd})
	if err != nil {
		t.Fatal(err)
	}
	if name == "edit" {
		_, err = dshfs.EditIntent(context.Background(), f.root, target, actor)
	} else {
		_, err = dshfs.WriteIntent(context.Background(), f.root, target, actor)
	}
	if err != nil {
		t.Fatal(err)
	}
	if apply != nil {
		apply()
	}
	toolCall(t, s, turn, name, args, isError)
}

func (f *fixture) preExecute(t *testing.T, exec *tools.ToolExecution) {
	t.Helper()
	f.root.WaterfallAsync(context.Background(), tools.EventPreExecute, []cordis.Value{exec}, func(context.Context, []cordis.Value) cordis.Value { return nil })
}

// endTurn closes the step and the turn.
func endTurn(t *testing.T, s *session.Session, turn int, reason string) {
	t.Helper()
	if reason == "" {
		reason = "completed"
	}
	appendEvent(t, s, "step/end", map[string]any{"turn": turn, "step": 1}, nil)
	appendEvent(t, s, "turn/end", map[string]any{"turn": turn, "reason": map[string]any{"kind": reason}}, nil)
}

// settle waits for the plugin's queued git work through the same waterfall tool execution uses.
func (f *fixture) settle(t *testing.T, s *session.Session) {
	t.Helper()
	f.preExecute(t, execFor(s))
}

// changes are the summaries the Host still serves for one session's `workspace/changes` events, in log order.
func (f *fixture) changes(s *session.Session) []*WorkspaceChangesSummary {
	out := []*WorkspaceChangesSummary{}
	for _, event := range s.Events() {
		if event.Type != EventWorkspaceChanges {
			continue
		}
		if summary := f.svc.Summary(s.ID(), event.Seq); summary != nil {
			out = append(out, summary)
		}
	}
	return out
}

func (f *fixture) create(t *testing.T, id string, meta *session.SessionHeaderMeta) *session.Session {
	t.Helper()
	s, err := f.sessions.Create(f.root, session.SessionID(id), &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func realpathT(t *testing.T, path string) string {
	t.Helper()
	resolved, err := realpath(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func join(parts ...string) string { return filepath.Join(parts...) }
