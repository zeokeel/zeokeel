// Configuration schema, baseline identity, and an end-to-end case through
// the real tool-fs `read` tool, working-directory service, and tool
// pipeline (DSH mountFileToolsAndAgentInstructions + executeToolFixture).

package agentinstructions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	toolfs "github.com/zeokeel/zeokeel/packages/fs/tool-fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// schemaNode resolves a Schemastery toJSON document into a uid-free tree.
func schemaNode(t *testing.T, raw []byte) any {
	t.Helper()
	var doc struct {
		UID  json.Number                `json:"uid"`
		Refs map[string]json.RawMessage `json:"refs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var resolve func(uid string) any
	resolve = func(uid string) any {
		var node map[string]any
		if err := json.Unmarshal(doc.Refs[uid], &node); err != nil {
			t.Fatal(err)
		}
		if inner, ok := node["inner"].(float64); ok {
			node["inner"] = resolve(jsonNumber(inner))
		}
		if dict, ok := node["dict"].(map[string]any); ok {
			for key, value := range dict {
				dict[key] = resolve(jsonNumber(value.(float64)))
			}
		}
		return node
	}
	return resolve(doc.UID.String())
}

// TestConfigSchemaMatchesDSH pins the DSH `Config` schema shape:
// z.object({projectRootMarkers: array(string).default(['.git']), maxBytes:
// number().required(), maxSourceBytes: number().step(1).min(1).default(1048576),
// instructionFileCandidates, localInstructionFileCandidates}).
func TestConfigSchemaMatchesDSH(t *testing.T) {
	str := map[string]any{"type": "string", "meta": map[string]any{}}
	array := func(defaults ...any) map[string]any {
		return map[string]any{"type": "array", "meta": map[string]any{"default": defaults}, "inner": str}
	}
	want := map[string]any{"type": "object", "meta": map[string]any{"default": map[string]any{}}, "dict": map[string]any{
		"projectRootMarkers":             array(".git"),
		"maxBytes":                       map[string]any{"type": "number", "meta": map[string]any{"required": true}},
		"maxSourceBytes":                 map[string]any{"type": "number", "meta": map[string]any{"step": 1.0, "min": 1.0, "default": 1048576.0}},
		"instructionFileCandidates":      array("AGENTS.md", "CLAUDE.md"),
		"localInstructionFileCandidates": array("AGENTS.local.md", "CLAUDE.local.md"),
	}}
	expectEqual(t, schemaNode(t, Config.ToJSON()), any(want))
	if !strings.Contains(string(Config.ToJSON()), `"dict":{"projectRootMarkers":`) {
		t.Fatal("dict key order")
	}
}

func TestWorkspaceBaselineIdentity(t *testing.T) {
	isolateHomes(t)
	resolved := ResolveConfig(PluginConfig{MaxBytes: 65536})
	root := string(filepath.Separator) + "repo"
	expectText(t, WorkspaceBaselineIdentity(resolved, root, root),
		`{"projectRoot":"","projectRootMarkers":[".git"],"maxBytes":65536,"maxSourceBytes":1048576,"instructionFileCandidates":["AGENTS.md","CLAUDE.md"],"localInstructionFileCandidates":["AGENTS.local.md","CLAUDE.local.md"]}`)
	if got := WorkspaceBaselineIdentity(resolved, filepath.Join(root, "pkg"), root); !strings.HasPrefix(got, `{"projectRoot":"..",`) {
		t.Fatal(got)
	}
	empty := ResolveConfig(PluginConfig{MaxBytes: 1, LocalInstructionFileCandidates: []string{}, InstructionFileCandidates: []string{"", "a/b", "X.md"}})
	expectEqual(t, empty.LocalInstructionFileCandidates, []string{})
	expectEqual(t, empty.InstructionFileCandidates, []string{"X.md"})
}

func TestEndToEndThroughToolFsRead(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "old root rule")
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")

	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, map[string]any{"cwd": root}},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": root}},
		{&toolfs.Plugin{}, nil},
	} {
		if _, err := mountPlugin(ctx, step.plugin, step.config); err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	agents, err := agenttest.Mount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mountPlugin(ctx, &Plugin{}, config(65536)); err != nil {
		t.Fatal(err)
	}
	sessions, _ := cordis.Get(ctx, session.Key)
	s, err := sessions.Create(ctx, "agent-instructions-e2e", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: root}})
	if err != nil {
		t.Fatal(err)
	}
	agent := &testAgent{Stub: agenttest.WithSession(ctx, s), inbox: &memInbox{}}
	dispose, err := agents.Register(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dispose)
	b := &bench{t: t, root: ctx, sessions: sessions, agents: agents}
	b.composeBaselinePrefix(agent)
	if text := b.derivedText(agent); !strings.Contains(text, "old root rule") {
		t.Fatal(text)
	}

	write(t, filepath.Join(root, "AGENTS.md"), "new root rule with more detail")
	svc, _ := cordis.Get(ctx, tools.Key)
	args, _ := json.Marshal(map[string]string{"file_path": filepath.Join("pkg", "deep", "file.txt")})
	batch, err := svc.Execute(tools.ToolBatchInput{
		Signal: context.Background(), Agent: agent,
		Calls: []llm.ContentBlock{{Type: "tool-call", ID: "read-nested", Name: "read", Arguments: string(args)}},
	})
	if err != nil || batch.Results[0].Result.IsError {
		t.Fatal(err, batch.Results[0].Result)
	}
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if !hasChange(changes, ActionReplace, sk(".", "AGENTS.md"), "AGENTS.md") || !hasChange(changes, ActionSet, sk("pkg", "AGENTS.md"), filepath.Join("pkg", "AGENTS.md")) {
		t.Fatal(changes)
	}
	text := blocksText(pending.Content)
	for _, want := range []string{"Updated instructions from: AGENTS.md", "new root rule with more detail", "Additional instructions from: " + filepath.Join("pkg", "AGENTS.md"), "nested package rule"} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
}
