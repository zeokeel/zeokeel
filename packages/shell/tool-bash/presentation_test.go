// Ports DSH packages/shell/tool-bash/tests/tools.spec.ts (`tool-owned UI
// presentation` and `session-cwd routing`) and the request-shape cases from
// `the model-facing bash tool builds its request from named args only`.

package toolbash

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

func TestPresentCallAForegroundRunIsATerminalCard(t *testing.T) {
	e := foregroundOnly(t)
	definition := e.definition("bash")
	// No explicit workdir → a terminal card with no cwd.
	sameView(t, definition.PresentCall(mustArgs(t, map[string]any{"command": "ls -la src", "description": "List files in src"})),
		`{"card":"terminal","title":"ls -la src","description":"List files in src"}`)
	// An ABSOLUTE workdir is surfaced verbatim as the terminal cwd header.
	sameView(t, definition.PresentCall(mustArgs(t, map[string]any{"command": "pwd", "description": "Print dir", "workdir": "/tmp/x"})),
		`{"card":"terminal","title":"pwd","description":"Print dir","cwd":"/tmp/x"}`)
	// A RELATIVE workdir is passed through AS-IS (the bridge resolves it).
	sameView(t, definition.PresentCall(mustArgs(t, map[string]any{"command": "pwd", "description": "Print dir", "workdir": "sub"})),
		`{"card":"terminal","title":"pwd","description":"Print dir","cwd":"sub"}`)
}

func TestPresentCallValidatesSoftlySoMalformedArgsReturnNil(t *testing.T) {
	e := foregroundOnly(t)
	if view := e.definition("bash").PresentCall(mustArgs(t, map[string]any{"command": "ls"})); view != nil {
		t.Fatalf("%s", toJSON(t, view))
	}
}

func TestPresentResultATerminalResultCarriesRawOutputAndParsedExitCode(t *testing.T) {
	e := foregroundOnly(t)
	view := e.definition("bash").PresentResult(
		mustArgs(t, map[string]any{"command": `printf "hi\n\n"`, "description": "echo"}),
		tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("hi\n\n")}},
	)
	sameView(t, view, `{"card":"terminal","output":"hi\n\n","exitCode":0}`)
}

func TestPresentResultANonZeroExitAndASignalKillParseIntoTheirPill(t *testing.T) {
	e := foregroundOnly(t)
	definition := e.definition("bash")
	args := mustArgs(t, map[string]any{"command": "x", "description": "x"})
	sameView(t, definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("oops\n[exit code: 3]")}}),
		`{"card":"terminal","output":"oops","exitCode":3}`)
	sameView(t, definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("gone\n[killed by signal: SIGKILL]")}}),
		`{"card":"terminal","output":"gone","signal":"SIGKILL"}`)
}

func TestPresentResultKeepsMarkersAPillCannotShowInTheOutput(t *testing.T) {
	e := foregroundOnly(t)
	args := mustArgs(t, map[string]any{"command": "x", "description": "x"})
	view := e.definition("bash").PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("slow\n[timed out after 100ms]\n[exit code: 143]")}})
	sameView(t, view, `{"card":"terminal","output":"slow\n[timed out after 100ms]","exitCode":143}`)
}

func TestPresentResultExitParseIsTheInverseOfRenderResultMarkers(t *testing.T) {
	e := foregroundOnly(t)
	definition := e.definition("bash")
	args := mustArgs(t, map[string]any{"command": "x", "description": "x"})
	cases := []struct {
		result RenderableResult
		want   string
	}{
		{RenderableResult{ExitCode: intPointer(0), TimeoutMs: 1000, Stdout: outStream()}, `{"exitCode":0}`},
		{RenderableResult{ExitCode: intPointer(7), TimeoutMs: 1000, Stdout: outStream()}, `{"exitCode":7}`},
		{RenderableResult{Signal: "SIGTERM", TimeoutMs: 1000, Stdout: outStream()}, `{"signal":"SIGTERM"}`},
		// A trapped-timeout run that exits 0 has no marker → reads as exit 0.
		{RenderableResult{ExitCode: intPointer(0), TimedOut: true, TimeoutMs: 1000, Stdout: outStream()}, `{"exitCode":0}`},
	}
	for _, test := range cases {
		rendered := RenderResult(test.result, nil)
		view := definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock(rendered)}})
		terminal, ok := view.(tools.TerminalResultView)
		if !ok {
			t.Fatalf("view = %T", view)
		}
		got := ""
		if terminal.ExitCode != nil {
			got = toJSON(t, map[string]any{"exitCode": *terminal.ExitCode})
		} else if terminal.Signal != "" {
			got = toJSON(t, map[string]any{"signal": terminal.Signal})
		}
		if got != test.want {
			t.Fatalf("%q: exit = %s, want %s", rendered, got, test.want)
		}
		if strings.Contains(terminal.Output, "[exit code: ") || strings.Contains(terminal.Output, "[killed by signal: ") {
			t.Fatalf("output = %q", terminal.Output)
		}
	}
}

func TestPresentResultACleanExitWhoseOutputEndsInMarkerLikeTextIsNotAFailure(t *testing.T) {
	e := foregroundOnly(t)
	args := mustArgs(t, map[string]any{"command": `printf "[exit code: 5]"`, "description": "print"})
	definition := e.definition("bash")
	sameView(t, definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("[exit code: 5]")}}),
		`{"card":"terminal","output":"[exit code: 5]","exitCode":0}`)
	sameView(t, definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("[killed by signal: SIGKILL]")}}),
		`{"card":"terminal","output":"[killed by signal: SIGKILL]","exitCode":0}`)
}

func TestPresentResultABackgroundCallIsAGenericCardWithoutAnExitPill(t *testing.T) {
	e := foregroundOnly(t)
	definition := e.definition("bash")
	args := mustArgs(t, map[string]any{"command": "sleep 100", "description": "wait", "run_in_background": true})
	sameView(t, definition.PresentCall(args),
		`{"card":"generic","title":"sleep 100","kind":"execute","rawInput":"sleep 100","content":[{"type":"text","text":"wait"}]}`)
	sameView(t, definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("started background job bash-1")}}),
		"{\"card\":\"generic\",\"content\":[{\"type\":\"text\",\"text\":\"```console\\nstarted background job bash-1\\n```\"}]}")
}

func TestPresentResultAPromotedCallIsAGenericCard(t *testing.T) {
	e := foregroundOnly(t)
	definition := e.definition("bash")
	args := mustArgs(t, map[string]any{"command": "sleep 100", "description": "wait"})
	raw := "so far\n[still running after 100ms; moved to background job bash-1]"
	// The canonical kind decides the card (DSH reads result.value.kind); the
	// rendered text alone does not.
	sameView(t, definition.PresentResult(args, tools.ToolResult{
		Content: []llm.ContentBlock{llm.TextBlock(raw)},
		Meta:    json.RawMessage(`{"kind":"promoted"}`),
	}),
		"{\"card\":\"generic\",\"content\":[{\"type\":\"text\",\"text\":\"```console\\nso far\\n[still running after 100ms; moved to background job bash-1]\\n```\"}]}")
}

func TestPresentResultAnErrorIsAGenericCard(t *testing.T) {
	e := foregroundOnly(t)
	args := mustArgs(t, map[string]any{"command": "x", "description": "x"})
	view := e.definition("bash").PresentResult(args, tools.ToolResult{
		Content: []llm.ContentBlock{llm.TextBlock("tool call aborted")}, IsError: true,
	})
	sameView(t, view, "{\"card\":\"generic\",\"content\":[{\"type\":\"text\",\"text\":\"```console\\ntool call aborted\\n```\"}]}")
}

func TestPresentResultLeavesANonTextOrMultiBlockResultUntouched(t *testing.T) {
	e := foregroundOnly(t)
	definition := e.definition("bash")
	args := mustArgs(t, map[string]any{"command": "x", "description": "x"})
	if view := definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{{Type: llm.BlockReasoning, Text: "unexpected"}}}); view != nil {
		t.Fatalf("%s", toJSON(t, view))
	}
	if view := definition.PresentResult(args, tools.ToolResult{Content: nil}); view != nil {
		t.Fatalf("%s", toJSON(t, view))
	}
	if view := definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("a"), llm.TextBlock("b")}}); view != nil {
		t.Fatalf("%s", toJSON(t, view))
	}
}

func TestDefaultsBashToTheAgentsSessionCwd(t *testing.T) {
	e := foregroundOnly(t)
	directory := realTempDir(t)
	result := e.call(e.agent(directory), "bash", map[string]any{"command": "pwd", "description": "pwd"})
	if got := strings.TrimSpace(text(result)); got != directory {
		t.Fatalf("pwd = %q, want %q", got, directory)
	}
}

func TestAnExplicitAbsoluteWorkdirOverridesTheSessionCwd(t *testing.T) {
	e := foregroundOnly(t)
	target := realTempDir(t)
	result := e.call(e.agent(realTempDir(t)), "bash", map[string]any{"command": "pwd", "description": "pwd", "workdir": target})
	if got := strings.TrimSpace(text(result)); got != target {
		t.Fatalf("pwd = %q, want %q", got, target)
	}
}

func TestARelativeWorkdirIsResolvedAgainstTheSessionCwd(t *testing.T) {
	e := foregroundOnly(t)
	session := realTempDir(t)
	if err := mkdir(t, session+"/sub"); err != nil {
		t.Fatal(err)
	}
	result := e.call(e.agent(session), "bash", map[string]any{"command": "pwd", "description": "pwd", "workdir": "sub"})
	if got, want := strings.TrimSpace(text(result)), session+"/sub"; got != want {
		t.Fatalf("pwd = %q, want %q", got, want)
	}
}

func TestTwoSessionsWithDifferentCwdsEachRunBashInTheirOwnDirectory(t *testing.T) {
	e := foregroundOnly(t)
	first, second := realTempDir(t), realTempDir(t)
	if got := strings.TrimSpace(text(e.call(e.agent(first), "bash", map[string]any{"command": "pwd", "description": "pwd"}))); got != first {
		t.Fatalf("pwd = %q, want %q", got, first)
	}
	if got := strings.TrimSpace(text(e.call(e.agent(second), "bash", map[string]any{"command": "pwd", "description": "pwd"}))); got != second {
		t.Fatalf("pwd = %q, want %q", got, second)
	}
}

func TestFallsBackToTheExecutorDefaultWhenTheAgentHasNoSessionCwd(t *testing.T) {
	e := foregroundOnly(t)
	// No exec.agent at all → the executor uses its configured default.
	result := e.call(nil, "bash", map[string]any{"command": "pwd", "description": "pwd"})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if strings.TrimSpace(text(result)) == "" {
		t.Fatal("no working directory was reported")
	}
}

// sameView compares a view's wire JSON with an expectation literal
// semantically (key order ignored).
func sameView(t *testing.T, view any, want string) {
	t.Helper()
	sameJSON(t, toJSON(t, view), want)
}

// mustArgs encodes one argument object for the presentation seams.
func mustArgs(t *testing.T, args map[string]any) json.RawMessage {
	t.Helper()
	return json.RawMessage(toJSON(t, args))
}

// outStream is the `out` stdout the render round-trip cases use.
func outStream() shell.CollectedOutput { return shell.CollectedOutput{Text: "out"} }

// mkdir creates one directory for the relative-workdir case.
func mkdir(t *testing.T, path string) error {
	t.Helper()
	return os.MkdirAll(path, 0o755)
}

// DSH reads the canonical value's `kind`, not the rendered text
// (dsh-tool-bash/src/index.ts:166 — `result.value?.kind === 'promoted'`). A
// regex over the output misfires whenever a command's own stdout happens to
// end with the promoted marker, turning a real terminal card into a generic
// one. The kind travels in the presentation meta instead.
func TestPresentResultReadsPromotedFromTheCanonicalKind(t *testing.T) {
	e := foregroundOnly(t)
	definition := e.definition("bash")
	args := mustArgs(t, map[string]any{"command": "x", "description": "x"})

	// A foreground run whose output merely ends with the marker text is a
	// terminal card: its canonical kind is not `promoted`.
	echoed := "done\n[still running after 100ms; moved to background job job-1]"
	view := definition.PresentResult(args, tools.ToolResult{
		Content: []llm.ContentBlock{llm.TextBlock(echoed)},
		Meta:    json.RawMessage(`{"kind":"foreground"}`),
	})
	if _, ok := view.(tools.TerminalResultView); !ok {
		t.Fatalf("view = %T; a foreground result echoing the marker must stay a terminal card", view)
	}

	// A promoted result is generic even though its text is present.
	promoted := definition.PresentResult(args, tools.ToolResult{
		Content: []llm.ContentBlock{llm.TextBlock("started\n[still running after 100ms; moved to background job job-1]")},
		Meta:    json.RawMessage(`{"kind":"promoted"}`),
	})
	if _, ok := promoted.(tools.GenericResultView); !ok {
		t.Fatalf("view = %T; a promoted result must be the generic card", promoted)
	}
}
