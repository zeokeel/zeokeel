// Ports DSH packages/shell/tool-bash/tests/tools.spec.ts: the `bash` tool's
// rendering, validation, schema, presentation, sandbox-escalation and
// session-cwd behavior over the real ToolsService.

package toolbash

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// foregroundOnly sets up the foreground-only harness (no job runtime).
func foregroundOnly(t *testing.T) *env {
	t.Helper()
	return base(t).withFs(realTempDir(t)).withSubprocess().withBash(nil).toolBash(nil)
}

func TestReturnsStdoutForASuccessfulCommand(t *testing.T) {
	e := foregroundOnly(t)
	result := e.call(nil, "bash", map[string]any{"command": "echo hello", "description": "test command"})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if got, want := text(result), "hello\n"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	var value ForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.Kind != KindForeground || value.ExitCode == nil || *value.ExitCode != 0 || value.Signal == nil ||
		value.TimedOut || value.Aborted || value.Stdout.Text != "hello\n" || value.Stdout.Truncated ||
		value.Stderr.Text != "" || value.Stderr.Truncated {
		t.Fatalf("%+v", value)
	}
}

func TestReportsNoOutputForSilentCommands(t *testing.T) {
	e := foregroundOnly(t)
	if got := text(e.call(nil, "bash", map[string]any{"command": "true", "description": "test command"})); got != "(no output)" {
		t.Fatalf("text = %q", got)
	}
}

func TestMarksStderrSections(t *testing.T) {
	e := foregroundOnly(t)
	result := e.call(nil, "bash", map[string]any{"command": "echo out; echo err >&2", "description": "test command"})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if got, want := text(result), "out\n[stderr]\nerr\n"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

func TestReportsNonZeroExitsWithoutIsError(t *testing.T) {
	e := foregroundOnly(t)
	result := e.call(nil, "bash", map[string]any{"command": "echo failing; exit 3", "description": "test command"})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if got, want := text(result), "failing\n[exit code: 3]"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

func TestReportsTimeoutKillsWithBothMarkersTimeoutFirst(t *testing.T) {
	e := foregroundOnly(t)
	result := e.call(nil, "bash", map[string]any{"command": "sleep 60", "description": "test command", "timeoutMs": 100})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if got, want := text(result), "(no output)\n[timed out after 100ms]\n[killed by signal: SIGTERM]"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

func TestReportsATimeoutEvenWhenTheCommandTrapsTheSignalAndExitsZero(t *testing.T) {
	// The signal-independent timeout marker: a trapped SIGTERM that exits 0
	// after our timer fired must NOT look like a clean success. (bash may print
	// "Terminated" to stderr for the killed sleep — environment dependent — so
	// assert the marker, not the exact body.)
	e := foregroundOnly(t)
	result := e.call(nil, "bash", map[string]any{"command": `trap "exit 0" TERM; sleep 60`, "description": "test command", "timeoutMs": 100})
	saw := text(result)
	if result.IsError {
		t.Fatalf("%s", saw)
	}
	if !strings.Contains(saw, "[timed out after 100ms]") {
		t.Fatalf("text = %q", saw)
	}
	if strings.Contains(saw, "[exit code:") {
		t.Fatalf("text = %q", saw)
	}
}

func TestReportsTruncationWithTheSpillPath(t *testing.T) {
	e := base(t).withFs(realTempDir(t)).withSubprocess().withBash(map[string]any{"maxOutputBytes": 100}).toolBash(nil)
	result := e.call(nil, "bash", map[string]any{
		"command":     `for i in $(seq 1 100); do printf "line-%04d\n" $i; done`,
		"description": "test command",
	})
	saw := text(result)
	if !strings.Contains(saw, "[output truncated; full output: ") {
		t.Fatalf("text = %q", saw)
	}
	if !strings.Contains(saw, "line-0100") {
		t.Fatalf("text = %q", saw)
	}
}

func TestHonorsWorkdir(t *testing.T) {
	e := foregroundOnly(t)
	directory := realTempDir(t)
	result := e.call(nil, "bash", map[string]any{"command": "pwd", "description": "test command", "workdir": directory})
	if got := strings.TrimSpace(text(result)); got != directory {
		t.Fatalf("pwd = %q, want %q", got, directory)
	}
}

func TestSurfacesSpawnFailuresAsIsError(t *testing.T) {
	e := foregroundOnly(t)
	result := e.call(nil, "bash", map[string]any{"command": "true", "description": "test command", "workdir": "/nonexistent-dsh"})
	if !result.IsError {
		t.Fatalf("%s", text(result))
	}
	if !strings.Contains(text(result), "ENOENT") && !strings.Contains(text(result), "no such file") {
		t.Fatalf("text = %q", text(result))
	}
}

func TestSurfacesForegroundAbortsAsTheStructuredAbort(t *testing.T) {
	e := foregroundOnly(t)
	signal, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	result := e.callSignal(signal, nil, "bash", map[string]any{"command": "sleep 60", "description": "test command"})
	if !result.IsError {
		t.Fatalf("%s", text(result))
	}
	if got := info(result); got.Name != "AbortError" || got.Code != tools.ToolAborted {
		t.Fatalf("%+v", got)
	}
	if got := text(result); got != "Error: tool call aborted" {
		t.Fatalf("text = %q", got)
	}
}

func TestRejectsSchemaInvalidArgs(t *testing.T) {
	e := foregroundOnly(t)
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, `missing required property "command"`},
		{map[string]any{"command": 42, "description": "d"}, `"command" must be a string`},
		{map[string]any{"command": "x"}, `missing required property "description"`},
		{map[string]any{"command": "x", "description": 7}, `"description" must be a string`},
		{map[string]any{"command": "x", "description": "d", "timeoutMs": "soon"}, `"timeoutMs" must be a number`},
		{map[string]any{"command": "x", "description": "d", "workdir": 7}, `"workdir" must be a string`},
	}
	for _, test := range cases {
		result := e.call(nil, "bash", test.args)
		if !result.IsError || !strings.Contains(text(result), test.want) {
			t.Fatalf("%v: %s", test.args, text(result))
		}
	}
}

func TestRejectsANonBooleanRunInBackgroundWhereTheParameterIsAdvertised(t *testing.T) {
	e := base(t).withFs(realTempDir(t)).withSubprocess().withJobs().withBash(nil).toolBash(nil)
	result := e.call(nil, "bash", map[string]any{"command": "x", "description": "d", "run_in_background": "yes"})
	if !result.IsError || !strings.Contains(text(result), `"run_in_background" must be a boolean`) {
		t.Fatalf("%s", text(result))
	}
}

func TestRejectsValueInvalidArgs(t *testing.T) {
	e := foregroundOnly(t)
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"command": "  ", "description": "d"}, "invalid command"},
		{map[string]any{"command": "x", "description": "   "}, "invalid description"},
		{map[string]any{"command": "x", "description": "d", "timeoutMs": -1}, "invalid timeoutMs"},
	}
	for _, test := range cases {
		result := e.call(nil, "bash", test.args)
		if !result.IsError || info(result).Name != "ToolArgsError" || info(result).Code != "INVALID_ARGS" {
			t.Fatalf("%v: %+v", test.args, info(result))
		}
		if !strings.Contains(text(result), test.want) {
			t.Fatalf("%v: %s", test.args, text(result))
		}
	}
}

func TestRequestsDescriptionBeforeCommandInTheSchema(t *testing.T) {
	for _, withJobs := range []bool{false, true} {
		e := base(t).withFs(realTempDir(t)).withSubprocess()
		if withJobs {
			e.withJobs()
		}
		e.withBash(nil).toolBash(nil)
		definition := e.definition("bash")
		if definition == nil {
			t.Fatal("bash is not registered")
		}
		var parameters struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := jsonUnmarshal(definition.Parameters, &parameters); err != nil {
			t.Fatal(err)
		}
		order := propertyOrder(t, definition.Parameters)
		if len(order) < 2 || order[0] != "description" || order[1] != "command" {
			t.Fatalf("property order = %v", order)
		}
		if len(parameters.Required) != 2 || parameters.Required[0] != "description" || parameters.Required[1] != "command" {
			t.Fatalf("required = %v", parameters.Required)
		}
		if !strings.Contains(definition.Description, "Provide `description` before `command` in the arguments.") {
			t.Fatalf("description = %q", definition.Description)
		}
	}
}

func TestRegistersTheBashSchemaWithRunInBackgroundWhileAJobRegistryIsComposed(t *testing.T) {
	e := base(t).withFs(realTempDir(t)).withSubprocess().withJobs().withBash(nil).toolBash(nil)
	names := e.toolNames()
	want := []string{"bash", "job_kill", "job_list", "job_output"}
	if len(names) != len(want) {
		t.Fatalf("tools = %v", names)
	}
	definition := e.definition("bash")
	parameters := string(definition.Parameters)
	if !strings.Contains(parameters, "run_in_background") || !strings.Contains(parameters, "job_output") ||
		!strings.Contains(parameters, "moves to the background as a job") {
		t.Fatalf("parameters = %s", parameters)
	}
}

func TestRegistersAForegroundOnlySchemaWithoutAJobRegistry(t *testing.T) {
	e := foregroundOnly(t)
	if names := e.toolNames(); len(names) != 1 || names[0] != "bash" {
		t.Fatalf("tools = %v", names)
	}
	definition := e.definition("bash")
	order := propertyOrder(t, definition.Parameters)
	want := []string{"description", "command", "timeoutMs", "workdir"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("property order = %v", order)
	}
	parameters := string(definition.Parameters)
	if strings.Contains(parameters, "job_output") || !strings.Contains(parameters, "kills the command on expiry") {
		t.Fatalf("parameters = %s", parameters)
	}
}

func TestContributesTheExitCodeHabitAsItsPromptSection(t *testing.T) {
	e := foregroundOnly(t)
	assembly, err := e.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, section := range assembly.Sections {
		if section.Name != "tool:bash" {
			continue
		}
		found = true
		if !strings.Contains(section.Text, "[exit code: N]") {
			t.Fatalf("section = %q", section.Text)
		}
	}
	if !found {
		t.Fatalf("no tool:bash section in %v", assembly.Sections)
	}
}

func TestUnregistersEverythingWhenThePluginFiberIsDisposed(t *testing.T) {
	e := base(t).withFs(realTempDir(t)).withSubprocess().withBash(nil)
	fiber := mount(t, e.root, &Plugin{}, nil)
	if len(e.toolNames()) != 1 {
		t.Fatalf("tools = %v", e.toolNames())
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if names := e.toolNames(); len(names) != 0 {
		t.Fatalf("tools after dispose = %v", names)
	}
	assembly, err := e.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range assembly.Sections {
		if section.Name == "tool:bash" && !section.Retire {
			t.Fatalf("tool:bash section survived disposal: %+v", section)
		}
	}
}

func TestToolsDependOnTheExecutor(t *testing.T) {
	e := base(t).withFs(realTempDir(t)).withSubprocess()
	// The plugin stays pending until ctx.shell exists.
	_, err := mountErr(e.root, &Plugin{}, nil)
	if err == nil {
		t.Fatal("expected the plugin to stay pending without ctx.shell")
	}
	if names := e.toolNames(); len(names) != 0 {
		t.Fatalf("tools = %v", names)
	}
	e.withBash(nil)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(e.toolNames()) == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tools after mounting ctx.shell = %v", e.toolNames())
}

func TestAppliesTheBuiltInBackgroundDefaultWhenReceivingABareConfig(t *testing.T) {
	// Bypasses the schemastery defaults on purpose: the activation must stand
	// on its own default when embedded programmatically without the schema.
	e := base(t).withFs(realTempDir(t)).withSubprocess().withJobs().withBash(nil)
	mount(t, e.root, &Plugin{}, map[string]any{})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if definition := e.definition("bash"); definition != nil {
			if !strings.Contains(string(definition.Parameters), "run_in_background") {
				t.Fatalf("parameters = %s", definition.Parameters)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("bash is not registered")
}

// jsonUnmarshal decodes raw JSON.
func jsonUnmarshal(raw []byte, value any) error {
	return json.Unmarshal(raw, value)
}

// unmarshalResult decodes a successful result's canonical value.
func unmarshalResult(t *testing.T, result tools.ToolExecutionResult, value any) error {
	t.Helper()
	if len(result.Value) == 0 {
		t.Fatal("the result carries no canonical value")
	}
	return json.Unmarshal(result.Value, value)
}

// propertyOrder lists a tool schema's property names in declaration order.
func propertyOrder(t *testing.T, parameters json.RawMessage) []string {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(parameters, &top); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(top["properties"])))
	depth := 0
	expectKey := map[int]bool{}
	var order []string
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch value := token.(type) {
		case json.Delim:
			if value == '{' || value == '[' {
				depth++
				if value == '{' {
					expectKey[depth] = true
				}
				continue
			}
			delete(expectKey, depth)
			depth--
			expectKey[depth] = true
		case string:
			if expectKey[depth] {
				if depth == 1 {
					order = append(order, value)
				}
				expectKey[depth] = false
			}
		default:
			expectKey[depth] = false
		}
	}
	return order
}

// TestDescriptionMatchesDSHByteForByte pins the model-facing description
// against the DSH source text (`src/index.ts` `bashDescription`).
func TestDescriptionMatchesDSHByteForByte(t *testing.T) {
	want := "Execute a bash command (`bash -c`) and return its stdout/stderr. " +
		"Each call runs in a fresh shell; pass `workdir` instead of using `cd`. " +
		"Managed `$DSH_*` variables expose current harness environment facts. " +
		"Long output is truncated to its tail; the full output is saved to a file whose path is reported when available. " +
		"Provide `description` before `command` in the arguments. " +
		"Before any delete or move, verify that the resolved absolute target path is the intended one; never run it against a computed path you have not checked. " +
		"An unset variable expands to an empty string, so guard variables in such paths with `${VAR:?}`. " +
		"Commands may run under a file sandbox; a blocked file operation is reported as `[sandbox: file access denied under <mode> mode]`, a policy denial: do not retry another way."
	if got := bashDescription(); got != want {
		t.Fatalf("description mismatch:\n got: %q\nwant: %q", got, want)
	}
}
