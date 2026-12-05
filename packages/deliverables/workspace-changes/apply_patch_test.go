// Port of the review-record half of DSH
// packages/deliverables/workspace-changes/tests/apply-patch.spec.ts: the REAL
// tool-fs `apply_patch` tool, executed through the real tool registry, keeps
// Review baselines per touched path and records nothing when the patch is
// refused. The DSH spec's per-hunk diff reconstruction is covered by
// CompareText (line_diff_golden_test.go) and the capture tests in units_test.go.

package workspacechanges

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	fsobservationpolicy "github.com/zeokeel/zeokeel/packages/fs/fs-observation-policy"
	toolfs "github.com/zeokeel/zeokeel/packages/fs/tool-fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type patchHost struct {
	*fixture
	tools *tools.ToolsService
	cwd   string
	n     int
}

// bootPatch composes session, projections, prompt, the tool registry, the real
// local filesystem, the observation policy, tool-fs and this plugin.
func bootPatch(t *testing.T, cwd string) *patchHost {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountT(t, root, session.Plugin{}, nil)
	mountT(t, root, sessionprojection.Plugin{}, nil)
	mountT(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mountT(t, root, &tools.Plugin{}, nil)
	mountT(t, root, toolregistrynative.Plugin{}, nil)
	mountT(t, root, runtimePlugin{&hookedRuntime{}}, nil)
	mountT(t, root, fslocal.Plugin{}, map[string]any{"cwd": cwd})
	mountT(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": cwd})
	mountT(t, root, &fsobservationpolicy.Plugin{}, nil)
	mountT(t, root, &toolfs.Plugin{}, map[string]any{"applyPatch": true})
	fiber := mountT(t, root, &Plugin{}, nil)
	sessions, _ := cordis.Get(root, session.Key)
	fs, _ := cordis.Get(root, dshfs.Key)
	svc, _ := cordis.Get(root, Key)
	toolsService, _ := cordis.Get(root, tools.Key)
	return &patchHost{fixture: &fixture{root: root, fiber: fiber, sessions: sessions, fs: fs, svc: svc}, tools: toolsService, cwd: cwd}
}

// execute runs one tool call through the real registry and logs it the way the
// agent loop does, so the recorder observes the tool/result event.
func (h *patchHost) execute(t *testing.T, s *session.Session, turn int, name string, args map[string]any) tools.ToolExecutionResult {
	t.Helper()
	h.n++
	callID := llm.ToolCallID("patch-review-" + itoa(h.n))
	serialized, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	appendEvent(t, s, "assistant/message", map[string]any{
		"stream": []any{}, "turn": turn, "step": 1,
		"message": llm.CreateAssistantMessage([]llm.ContentBlock{{Type: "tool-call", ID: callID, Name: name, Arguments: string(serialized)}},
			llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: "deepseek-v4-flash"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	agent := agenttest.WithSession(h.root, s)
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: callID, Name: name, Arguments: string(serialized)}},
		Signal: context.Background(),
		Agent:  agent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Results) != 1 {
		t.Fatalf("results %+v", batch.Results)
	}
	result := batch.Results[0].Result
	source := appendEvent(t, s, "tool/call", map[string]any{"turn": turn, "step": 1, "callId": callID, "name": name, "arguments": string(serialized)}, nil)
	appendEvent(t, s, "tool/result", map[string]any{
		"turn": turn, "step": 1,
		"message": llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: callID, Content: result.Content, IsError: result.IsError}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp, SourceEventSeqs: []session.SessionSeq{source.Seq}})
	return result
}

func (h *patchHost) read(t *testing.T, s *session.Session, turn int, path string) {
	t.Helper()
	if result := h.execute(t, s, turn, "read", map[string]any{"file_path": path}); result.IsError {
		t.Fatalf("read %s failed", path)
	}
}

func patchText(operations ...string) string {
	text := "*** Begin Patch\n"
	for _, operation := range operations {
		text += operation + "\n"
	}
	return text + "*** End Patch"
}

func TestApplyPatchCapturesAddUpdateDeleteAndMove(t *testing.T) {
	// DSH runs this in "non-git" and "git-unavailable" environments, where the
	// summary comes only from whole-file captures. A plain directory is the
	// non-git environment here (the local runtime resolves a real git, so the
	// git-unavailable branch has no analogue).
	cwd := realpathT(t, scratchDir(t, "dsh-patch-review-"))
	h := bootPatch(t, cwd)
	writeFile(t, join(cwd, "source"), "old\n")
	writeFile(t, join(cwd, "gone"), "gone\n")
	s := h.create(t, "patch-review", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	h.read(t, s, 1, "source")
	h.read(t, s, 1, "gone")
	patch := patchText(
		"*** Add File: new\n+created",
		"*** Update File: source\n@@\n-old\n+new",
		"*** Delete File: gone",
		"*** Update File: source\n*** Move to: nested/target\n@@\n-new\n+moved",
	)
	result := h.execute(t, s, 1, "apply_patch", map[string]any{"input": patch})
	if result.IsError {
		t.Fatalf("apply_patch failed: %v", result.Content)
	}
	endTurn(t, s, 1, "")
	h.settle(t, s)
	summaries := h.changes(s)
	if len(summaries) != 1 {
		t.Fatalf("%d summaries", len(summaries))
	}
	summary := summaries[0]
	if summary.Total != 4 || summary.Added != 2 || summary.Deleted != 2 || summary.Snapshot != nil {
		t.Fatalf("%+v", summary)
	}
	expectEqual(t, summary.Files, []WorkspaceChangedFile{
		{Path: "gone", Display: "gone", Added: 0, Deleted: 1},
		{Path: "nested/target", Display: "nested/target", Added: 1, Deleted: 0},
		{Path: "new", Display: "new", Added: 1, Deleted: 0},
		{Path: "source", Display: "source", Added: 0, Deleted: 1},
	})
	// Every listed path serves its comparison from the captured baselines.
	if _, err := os.Stat(join(cwd, "source")); !os.IsNotExist(err) {
		t.Fatalf("source must be moved away: %v", err)
	}
	if _, err := os.Stat(join(cwd, "gone")); !os.IsNotExist(err) {
		t.Fatalf("gone must be deleted: %v", err)
	}
	for path, content := range map[string]string{"new": "created\n", "nested/target": "moved\n"} {
		if data, err := os.ReadFile(join(cwd, path)); err != nil || string(data) != content {
			t.Fatalf("%s: %q %v", path, data, err)
		}
	}
}

func TestApplyPatchRefusalRecordsNothing(t *testing.T) {
	requireGit(t)
	cwd := repositoryFixture(t)
	h := bootPatch(t, cwd)
	s := h.create(t, "patch-refused", &session.SessionHeaderMeta{Cwd: cwd})
	startTurn(t, s, 1)
	// a.txt is never read: the observation policy refuses the update in preflight.
	result := h.execute(t, s, 1, "apply_patch", map[string]any{"input": patchText("*** Update File: a.txt\n@@\n-l1\n+L1")})
	if !result.IsError {
		t.Fatal("an unread update must be refused")
	}
	endTurn(t, s, 1, "")
	h.settle(t, s)
	if summaries := h.changes(s); len(summaries) != 0 {
		t.Fatalf("refused patches record nothing: %v", files(summaries[0]))
	}
	if data, err := os.ReadFile(join(cwd, "a.txt")); err != nil || string(data) != "l1\nl2\nl3\n" {
		t.Fatalf("%q %v", data, err)
	}
}

var _ coreagent.Agent = (*agenttest.Stub)(nil)
var _ = subprocess.ServiceName
